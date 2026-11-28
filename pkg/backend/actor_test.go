package backend

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/charmbracelet/soft-serve/pkg/access"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/webhook"
)

// deliveredSenders returns the sender of every delivery recorded for a
// webhook, oldest first.
func (e whEnv) deliveredSenders(t *testing.T, hookID int64) []webhook.User {
	t.Helper()
	list, err := e.be.ListWebhookDeliveries(e.ctx, e.repo, hookID)
	if err != nil {
		t.Fatal(err)
	}
	var out []webhook.User
	for _, d := range list {
		full, err := e.be.WebhookDelivery(e.ctx, e.repo, hookID, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		var p struct {
			Sender webhook.User `json:"sender"`
		}
		if err := json.Unmarshal([]byte(full.RequestBody), &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p.Sender)
	}
	return out
}

// Rename, visibility and collaborator changes send their events as the
// actor they are given, whoever the context carries.
func TestChangesSendTheEventAsTheActor(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t) // the context carries the admin
	bob, err := e.be.CreateUser(e.ctx, "bob", proto.UserOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.be.CreateUser(e.ctx, "carol", proto.UserOptions{}); err != nil {
		t.Fatal(err)
	}
	id := e.seedHook(t, webhook.EventRepository, webhook.EventRepositoryVisibilityChange, webhook.EventCollaborator)

	if err := e.be.SetPrivate(e.ctx, bob, "repo", true); err != nil {
		t.Fatal(err)
	}
	if err := e.be.AddCollaborator(e.ctx, bob, "repo", "carol", access.ReadOnlyAccess); err != nil {
		t.Fatal(err)
	}
	if err := e.be.RemoveCollaborator(e.ctx, bob, "repo", "carol"); err != nil {
		t.Fatal(err)
	}
	if err := e.be.RenameRepository(e.ctx, bob, "repo", "renamed"); err != nil {
		t.Fatal(err)
	}
	e.drainDeliveries(t)

	senders := e.deliveredSenders(t, id)
	if len(senders) != 4 {
		t.Fatalf("got %d deliveries, want 4", len(senders))
	}
	for i, s := range senders {
		if s.ID != bob.ID() || s.Username != "bob" {
			t.Errorf("delivery %d: sender %+v, want bob", i, s)
		}
	}
}

// A repository is deleted as the actor: its delete event names the actor,
// not the user of the context.
func TestDeleteEventNamesTheActor(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	bob, err := e.be.CreateUser(e.ctx, "bob", proto.UserOptions{})
	if err != nil {
		t.Fatal(err)
	}
	e.seedHook(t, webhook.EventRepository)

	ev, _, err := e.be.deleteEvent(e.ctx, bob, "repo")
	if err != nil {
		t.Fatal(err)
	}
	if ev == nil {
		t.Fatal("no delete event")
	}
	if got := ev.event.Sender.ID; got != bob.ID() {
		t.Errorf("delete event sender ID = %d, want %d", got, bob.ID())
	}
	if err := e.be.DeleteRepository(e.ctx, bob, "repo"); err != nil {
		t.Fatal(err)
	}
}

// A rename is authorized as the actor, not as the user of the context: a
// context with the admin does not let an anonymous actor claim a name, and
// a context without a user does not stop an admin actor.
func TestRenameIsAuthorizedAsTheActor(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t) // the context carries the admin

	if err := e.be.RenameRepository(e.ctx, nil, "repo", "renamed"); !errors.Is(err, proto.ErrUnauthorized) {
		t.Fatalf("rename by an anonymous actor under an admin's context: %v, want ErrUnauthorized", err)
	}
	if err := e.be.RenameRepository(backendTestContext(e.be, e.cfg), e.admin, "repo", "renamed"); err != nil {
		t.Fatalf("rename by the admin actor under a context without a user: %v", err)
	}
}
