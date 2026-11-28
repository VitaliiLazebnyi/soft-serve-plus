package backend

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/charmbracelet/soft-serve/pkg/access"
	"github.com/charmbracelet/soft-serve/pkg/db"
	"github.com/charmbracelet/soft-serve/pkg/db/models"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/store"
	"golang.org/x/crypto/ssh"
)

// stuckStore blocks the lookups that decide access until their context ends,
// as a held row lock does on Postgres.
type stuckStore struct{ store.Store }

func (stuckStore) GetRepoWithCollabByName(ctx context.Context, _ db.Handler, _ string, _ int64) (models.Repo, access.Level, bool, error) {
	<-ctx.Done()
	return models.Repo{}, access.NoAccess, false, ctx.Err()
}

func (stuckStore) GetAllowKeylessAccess(ctx context.Context, _ db.Handler) (bool, error) {
	<-ctx.Done()
	return false, ctx.Err()
}

func (stuckStore) FindUserByPublicKey(ctx context.Context, _ db.Handler, _ ssh.PublicKey) (models.User, error) {
	<-ctx.Done()
	return models.User{}, ctx.Err()
}

func (stuckStore) GetAccessTokenByToken(ctx context.Context, _ db.Handler, _ string) (models.AccessToken, error) {
	<-ctx.Done()
	return models.AccessToken{}, ctx.Err()
}

func (stuckStore) FindUserByUsername(ctx context.Context, _ db.Handler, _ string) (models.User, error) {
	<-ctx.Done()
	return models.User{}, ctx.Err()
}

func (stuckStore) GetAnonAccess(ctx context.Context, _ db.Handler) (access.Level, error) {
	<-ctx.Done()
	return access.NoAccess, ctx.Err()
}

func (stuckStore) GetAllRepos(ctx context.Context, _ db.Handler) ([]models.Repo, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// stuckCollabs blocks only the collaborator listing of a repository list.
type stuckCollabs struct{ store.Store }

func (stuckCollabs) ListCollabsByUserID(ctx context.Context, _ db.Handler, _ int64) ([]models.Collab, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// Every lookup the transports make before they serve a request ends at the
// access timeout when the database does not answer, with an error that names
// the timeout, instead of waiting for the caller's context. A caller whose
// own context ends first gets its own error.
func TestAccessLookupsTimeOut(t *testing.T) {
	t.Parallel()
	be, _ := newTestBackend(t)
	be.store = stuckStore{be.store}
	be.accessTimeout = 20 * time.Millisecond
	be.cfg.AllowKeyless = nil
	be.cfg.AnonAccess = nil

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}

	// The collaborator listing of a repository list is stuck on its own.
	collabBE, _ := newTestBackend(t)
	alice, err := collabBE.CreateUser(t.Context(), "alice", proto.UserOptions{})
	if err != nil {
		t.Fatal(err)
	}
	collabBE.store = stuckCollabs{collabBE.store}
	collabBE.accessTimeout = 20 * time.Millisecond
	collabBE.cfg.AnonAccess = nil

	lookups := map[string]func(context.Context) error{
		"User": func(ctx context.Context) error {
			_, err := be.User(ctx, "alice")
			return err
		},
		"BaseAccessLevelForUser": func(ctx context.Context) error {
			_, err := be.BaseAccessLevelForUser(ctx, nil)
			return err
		},
		"AnonAccessSetting": func(ctx context.Context) error {
			_, err := be.AnonAccessSetting(ctx)
			return err
		},
		"ReadableRepositories": func(ctx context.Context) error {
			_, err := be.ReadableRepositories(ctx, nil)
			return err
		},
		"ReadableRepositoriesForUser": func(ctx context.Context) error {
			_, err := be.ReadableRepositoriesForUser(ctx, nil)
			return err
		},
		"ReadableRepositories collaborations": func(ctx context.Context) error {
			_, err := collabBE.ReadableRepositories(ctx, alice)
			return err
		},
		"Readable": func(ctx context.Context) error {
			_, _, err := be.Readable(ctx, "repo", nil)
			return err
		},
		"ReadableForUser": func(ctx context.Context) error {
			_, _, err := be.ReadableForUser(ctx, "repo", nil)
			return err
		},
		"AllowKeylessSetting": func(ctx context.Context) error {
			_, err := be.AllowKeylessSetting(ctx)
			return err
		},
		"UserByPublicKey": func(ctx context.Context) error {
			_, err := be.UserByPublicKey(ctx, pk)
			return err
		},
		"UserByAccessToken": func(ctx context.Context) error {
			_, err := be.UserByAccessToken(ctx, "ss_token")
			return err
		},
	}
	for name, lookup := range lookups {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The parent context has no deadline: only the limit ends the
			// lookup. The guard keeps a missing limit from hanging the test.
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			if err := lookup(ctx); !errors.Is(err, ErrAccessTimeout) {
				t.Fatalf("err = %v, want ErrAccessTimeout", err)
			} else if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("err = %v does not wrap the deadline error", err)
			}

			// A caller that goes away first is not a timeout.
			gone, cancelGone := context.WithCancel(t.Context())
			cancelGone()
			if err := lookup(gone); errors.Is(err, ErrAccessTimeout) {
				t.Fatalf("a canceled caller got %v", err)
			}
		})
	}
}
