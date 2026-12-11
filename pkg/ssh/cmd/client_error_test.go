package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	"charm.land/log/v2"
	"github.com/charmbracelet/soft-serve/pkg/access"
	"github.com/charmbracelet/soft-serve/pkg/backend"
	"github.com/charmbracelet/soft-serve/pkg/db"
	"github.com/charmbracelet/soft-serve/pkg/db/models"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/store"
)

// failingTokenStore fails the access token queries with a driver-like error
// and delegates everything else.
type failingTokenStore struct {
	store.Store
}

func (failingTokenStore) GetAccessTokensByUserID(context.Context, db.Handler, int64) ([]models.AccessToken, error) {
	return nil, errors.New("pq: SELECT access_tokens: relation is broken")
}

// A rename onto a name that is taken is the caller's mistake: it gets a
// plain "already exists", not the database's duplicate key error and not
// the generic server fault, and nothing is logged at error level.
func TestSetUsernameTakenIsClientError(t *testing.T) {
	t.Parallel()
	ctx, be := newAuthTestContext(t)
	ctx = withUser(t, ctx, be, "alice", false)
	if _, err := be.CreateUser(ctx, "bob", proto.UserOptions{}); err != nil {
		t.Fatal(err)
	}

	c := cmdsOf(ctx).SetUsernameCommand()
	c.SilenceUsage = true
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&bytes.Buffer{})
	c.SetArgs([]string{"bob"})
	err := c.ExecuteContext(ctx)
	if !errors.Is(err, errAlreadyExists) {
		t.Fatalf("err = %v, want errAlreadyExists", err)
	}
	if strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("err = %q names the database failure", err)
	}

	adminCtx := withUser(t, ctx, be, "root", true)
	err = runUser(t, adminCtx, "set-username", "alice", "bob")
	if !errors.Is(err, errAlreadyExists) {
		t.Fatalf("user set-username: err = %v, want errAlreadyExists", err)
	}
	err = runUser(t, adminCtx, "create", "bob")
	if !errors.Is(err, errAlreadyExists) {
		t.Fatalf("user create: err = %v, want errAlreadyExists", err)
	}
}

// A refusal the client may be told still reaches it as it is.
func TestUserCommandsKeepRefusals(t *testing.T) {
	t.Parallel()
	ctx, be := newAuthTestContext(t)
	ctx = withUser(t, ctx, be, "root", true)

	if err := runUser(t, ctx, "delete", "nobody"); !errors.Is(err, proto.ErrUserNotFound) {
		t.Fatalf("delete missing user: err = %v, want proto.ErrUserNotFound", err)
	}
	if err := runUser(t, ctx, "set-username", "root", "bad name"); !errors.Is(err, proto.ErrInvalidUsername) {
		t.Fatalf("set-username to an invalid name: err = %v, want proto.ErrInvalidUsername", err)
	}
}

func TestTokenListHidesStoreFailure(t *testing.T) {
	t.Parallel()
	ctx, be := newAuthTestContext(t)
	ctx = withUser(t, ctx, be, "alice", false)
	c := *cmdsOf(ctx)
	failStore := failingTokenStore{Store: c.store}
	c.be = backendWithStore(&c, failStore)
	ctx = withCommands(ctx, &c)

	tc := c.TokenCommand()
	tc.SilenceUsage = true
	tc.SetOut(&bytes.Buffer{})
	tc.SetErr(&bytes.Buffer{})
	tc.SetArgs([]string{"list"})
	err := tc.ExecuteContext(ctx)
	if !errors.Is(err, proto.ErrServerFault) || strings.Contains(err.Error(), "relation") {
		t.Fatalf("err = %v, want proto.ErrServerFault without the driver's message", err)
	}
}

func backendWithStore(c *Commands, st store.Store) *backend.Backend {
	return backend.New(c.cfg, c.db, st, c.logger)
}

// A duplicate key is not logged: it is not a fault of the server, and a
// client must not be able to fill the error log with it.
func TestClientErrorDuplicateKeyIsNotLogged(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	cmds := &Commands{logger: log.NewWithOptions(&logs, log.Options{Level: log.DebugLevel})}
	err := cmds.clientError(context.Background(), "create user", fmt.Errorf("insert: %w", db.ErrDuplicateKey))
	if !errors.Is(err, errAlreadyExists) {
		t.Fatalf("err = %v, want errAlreadyExists", err)
	}
	if logs.Len() != 0 {
		t.Fatalf("logged %q, want nothing", logs.String())
	}
}

// failingWrites fails, once armed, the store writes that the collab, delete,
// repository property and settings commands make, with a driver-like error,
// and delegates everything else.
type failingWrites struct {
	store.Store
	armed *atomic.Bool
}

const driverText = "pq: UPDATE repos: relation is broken"

func (f failingWrites) fail() error {
	if f.armed.Load() {
		return errors.New(driverText)
	}
	return nil
}

func (f failingWrites) AddCollabByUsernameAndRepo(ctx context.Context, h db.Handler, username, repo string, level access.Level) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Store.AddCollabByUsernameAndRepo(ctx, h, username, repo, level)
}

func (f failingWrites) RemoveCollabByUsernameAndRepo(ctx context.Context, h db.Handler, username, repo string) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Store.RemoveCollabByUsernameAndRepo(ctx, h, username, repo)
}

func (f failingWrites) ListCollabsByRepoIDAsUsers(ctx context.Context, h db.Handler, id int64) ([]models.User, error) {
	if err := f.fail(); err != nil {
		return nil, err
	}
	return f.Store.ListCollabsByRepoIDAsUsers(ctx, h, id)
}

func (f failingWrites) DeleteRepoByName(ctx context.Context, h db.Handler, name string) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Store.DeleteRepoByName(ctx, h, name)
}

func (f failingWrites) SetRepoDescriptionByName(ctx context.Context, h db.Handler, name, v string) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Store.SetRepoDescriptionByName(ctx, h, name, v)
}

func (f failingWrites) SetRepoProjectNameByName(ctx context.Context, h db.Handler, name, v string) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Store.SetRepoProjectNameByName(ctx, h, name, v)
}

func (f failingWrites) SetRepoIsPrivateByName(ctx context.Context, h db.Handler, name string, v bool) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Store.SetRepoIsPrivateByName(ctx, h, name, v)
}

func (f failingWrites) SetRepoIsHiddenByName(ctx context.Context, h db.Handler, name string, v bool) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Store.SetRepoIsHiddenByName(ctx, h, name, v)
}

func (f failingWrites) SetAnonAccess(ctx context.Context, h db.Handler, level access.Level) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Store.SetAnonAccess(ctx, h, level)
}

func (f failingWrites) SetAllowKeylessAccess(ctx context.Context, h db.Handler, allow bool) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Store.SetAllowKeylessAccess(ctx, h, allow)
}

// A database failure in the collab, delete, property and settings commands
// reaches the client as proto.ErrServerFault, not as the driver's text, and
// is logged with its cause.
func TestRepoAndSettingsCommandsHideStoreFailure(t *testing.T) {
	t.Parallel()
	var armed atomic.Bool
	var logs bytes.Buffer
	logger := log.NewWithOptions(&logs, log.Options{Level: log.DebugLevel})
	ctx, be := newTestCommands(t, nil, func(s store.Store) store.Store {
		return failingWrites{Store: s, armed: &armed}
	}, logger)
	ctx = withUser(t, ctx, be, "root", true)
	if _, err := be.CreateUser(ctx, "peer", proto.UserOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := be.CreateRepository(ctx, "repo", proto.UserFromContext(ctx), proto.RepositoryOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := be.AddCollaborator(ctx, proto.UserFromContext(ctx), "repo", "peer", access.ReadOnlyAccess); err != nil {
		t.Fatal(err)
	}
	armed.Store(true)

	for _, args := range [][]string{
		{"collab", "add", "repo", "peer"},
		{"collab", "remove", "repo", "peer"},
		{"collab", "list", "repo"},
		{"description", "repo", "text"},
		{"project-name", "repo", "text"},
		{"private", "repo", "true"},
		{"hidden", "repo", "true"},
		{"delete", "repo"},
	} {
		err := runRepo(t, ctx, args...)
		if !errors.Is(err, proto.ErrServerFault) || strings.Contains(err.Error(), "relation") {
			t.Errorf("repo %v: err = %v, want proto.ErrServerFault without the driver's message", args, err)
		}
	}
	for _, args := range [][]string{
		{"anon-access", "read-only"},
		{"allow-keyless", "true"},
	} {
		_, _, err := runSettings(t, ctx, args...)
		if !errors.Is(err, proto.ErrServerFault) || strings.Contains(err.Error(), "relation") {
			t.Errorf("settings %v: err = %v, want proto.ErrServerFault without the driver's message", args, err)
		}
	}
	if !strings.Contains(logs.String(), driverText) {
		t.Errorf("the cause is not in the server log: %q", logs.String())
	}
}

// The refusals of these commands keep their messages.
func TestRepoCommandsKeepRefusals(t *testing.T) {
	t.Parallel()
	ctx, be := newAuthTestContext(t)
	ctx = withUser(t, ctx, be, "root", true)
	if _, err := be.CreateRepository(ctx, "repo", proto.UserFromContext(ctx), proto.RepositoryOptions{}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		args []string
		want error
	}{
		{[]string{"collab", "add", "repo", "nobody"}, proto.ErrUserNotFound},
		{[]string{"collab", "add", "repo", "bad name"}, proto.ErrInvalidUsername},
		{[]string{"collab", "remove", "repo", "nobody"}, proto.ErrCollaboratorNotFound},
		{[]string{"mirror", "repo", "true"}, nil},
	} {
		err := runRepo(t, ctx, tc.args...)
		switch {
		case tc.want != nil && !errors.Is(err, tc.want):
			t.Errorf("repo %v: err = %v, want %v", tc.args, err, tc.want)
		case tc.want == nil && (err == nil || errors.Is(err, proto.ErrServerFault)):
			t.Errorf("repo %v: err = %v, want the mirror refusal", tc.args, err)
		}
	}
}

func TestClientErrorLookupFailed(t *testing.T) {
	t.Parallel()
	cmds := &Commands{logger: log.New(io.Discard)}
	err := cmds.clientError(context.Background(), "x", fmt.Errorf("%w: boom", proto.ErrLookupFailed))
	if !errors.Is(err, errLookupFailed) {
		t.Fatalf("err = %v, want errLookupFailed", err)
	}
}
