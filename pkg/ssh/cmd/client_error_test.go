package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"charm.land/log/v2"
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
