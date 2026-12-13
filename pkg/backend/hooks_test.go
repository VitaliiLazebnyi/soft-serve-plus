package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/soft-serve/pkg/db"
	"github.com/charmbracelet/soft-serve/pkg/db/models"
	"github.com/charmbracelet/soft-serve/pkg/hooks"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/store"
	"github.com/charmbracelet/soft-serve/pkg/webhook"
)

// afterPush runs the server's work after a push to e.repo by user that
// updated refs, and waits until the deliveries it queued have run.
func (e whEnv) afterPush(t *testing.T, user proto.User, refs []hooks.HookArg) {
	t.Helper()
	e.be.AfterPush(e.ctx, e.repo, user, refs)
	e.drainDeliveries(t)
}

// drainTimeout bounds a wait for the webhook queues to empty. A push of a
// hundred events takes over a minute on the Windows CI runners, where each
// recorded delivery is a slow SQLite commit, so the bound is generous: it
// only keeps a stuck queue from hanging the test run.
const drainTimeout = 5 * time.Minute

// drainDeliveries waits until no delivery is queued or running.
func (e whEnv) drainDeliveries(t *testing.T) {
	t.Helper()
	_, idle := e.be.deliveries.pending()
	select {
	case <-idle:
	case <-time.After(drainTimeout):
		t.Fatal("timed out waiting for the webhook deliveries")
	}
}

// drainRecordings waits until no dropped event is waiting to be recorded.
func (e whEnv) drainRecordings(t *testing.T) {
	t.Helper()
	_, idle := e.be.recorder.pending()
	select {
	case <-idle:
	case <-time.After(drainTimeout):
		t.Fatal("timed out waiting for the dropped events to be recorded")
	}
}

// pushPayload is the part of a push event payload the tests read.
type pushPayload struct {
	Sender webhook.User `json:"sender"`
	Pusher webhook.User `json:"pusher"`
	Ref    string       `json:"ref"`
}

// deliveredPushes returns the payloads of the push deliveries recorded for
// a webhook, oldest first.
func (e whEnv) deliveredPushes(t *testing.T, hookID int64) []pushPayload {
	t.Helper()
	list, err := e.be.ListWebhookDeliveries(e.ctx, e.repo, hookID)
	if err != nil {
		t.Fatal(err)
	}
	var out []pushPayload
	for _, d := range list {
		if d.Event != webhook.EventPush {
			continue
		}
		// The list leaves the bodies out.
		full, err := e.be.WebhookDelivery(e.ctx, e.repo, hookID, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		var p pushPayload
		if err := json.Unmarshal([]byte(full.RequestBody), &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// The events of a push name the account the transport authenticated, by
// its ID, even when that account was renamed and another took its name
// before the events were built: the pusher is not looked up by the name in
// SOFT_SERVE_USERNAME, which would name the other account.
func TestAfterPushSenderIsThePushingAccount(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	alice, err := e.be.CreateUser(e.ctx, "alice", proto.UserOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.be.SetUsername(e.ctx, "alice", "alice-old"); err != nil {
		t.Fatal(err)
	}
	other, err := e.be.CreateUser(e.ctx, "alice", proto.UserOptions{})
	if err != nil {
		t.Fatal(err)
	}
	id := e.seedHook(t, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	e.afterPush(t, alice, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})

	got := e.deliveredPushes(t, id)
	if got := len(got); got != 1 {
		t.Fatalf("len(got) = %v, want %v", got, 1)
	}
	if got, want := got[0].Sender.ID, alice.ID(); got != want {
		t.Fatalf("got[0].Sender.ID = %v, want %v", got, want)
	}
	if got, want := got[0].Pusher.ID, alice.ID(); got != want {
		t.Fatalf("got[0].Pusher.ID = %v, want %v", got, want)
	}
	if got[0].Sender.ID == other.ID() {
		t.Fatal("not true: got[0].Sender.ID != other.ID()")
	}
}

// A push with no account, such as an anonymous one or a key with no user
// row, sends its events with an empty sender.
func TestAfterPushWithoutAccountHasEmptySender(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	e.afterPush(t, nil, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})

	got := e.deliveredPushes(t, id)
	if got := len(got); got != 1 {
		t.Fatalf("len(got) = %v, want %v", got, 1)
	}
	if got, want := got[0].Sender, (webhook.User{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("got[0].Sender = %v, want %v", got, want)
	}
	if got, want := got[0].Pusher, (webhook.User{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("got[0].Pusher = %v, want %v", got, want)
	}
}

// The push's events go through the delivery queue, behind the repository's
// earlier events, so AfterPush does not wait on receivers: with the
// repository's one sender busy, AfterPush returns before any of them is
// sent, and they are sent once the sender is free.
func TestAfterPushQueuesEventsBehindTheRepositorysOthers(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagCreate, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	release := make(chan struct{})
	if got := e.be.deliveries.enqueue(0, e.repo.ID(), func() { <-release }); got != enqueued {
		t.Fatalf("e.be.deliveries.enqueue(0, e.repo.ID(), func() { <-release }) = %v, want %v", got, enqueued)
	}

	e.be.AfterPush(e.ctx, e.repo, e.admin, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})
	// The blocking job holds the repository's only sender, so the push's
	// job cannot have run yet.
	if got := len(e.deliveredEvents(t, id)); got != 0 {
		t.Fatalf("len(e.deliveredEvents(t, id)) = %v, want %v", got, 0)
	}
	pending, _ := e.be.deliveries.pending()
	if got := pending; got != 2 {
		t.Fatalf("pending = %v, want %v", got, 2)
	}

	close(release)
	e.drainDeliveries(t)
	if got, want := e.deliveredEvents(t, id), ([]webhook.Event{webhook.EventBranchTagCreate, webhook.EventPush}); !reflect.DeepEqual(got, want) {
		t.Fatalf("e.deliveredEvents(t, id) = %v, want %v", got, want)
	}
}

// A push queued before shutdown starts is still sent: WaitForDeliveries runs
// the queued jobs to the end of its wait, and a push job is one of them: it
// does not stop when the queue is closed, which would lose every event of
// the push, recorded nowhere.
func TestAfterPushQueuedBeforeShutdownIsSent(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagCreate, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	release := make(chan struct{})
	if got := e.be.deliveries.enqueue(0, e.repo.ID(), func() { <-release }); got != enqueued {
		t.Fatalf("e.be.deliveries.enqueue(0, e.repo.ID(), func() { <-release }) = %v, want %v", got, enqueued)
	}
	e.be.AfterPush(e.ctx, e.repo, e.admin, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})

	// Shutdown starts while the push job waits behind the blocker.
	waited := make(chan struct{})
	go func() {
		defer close(waited)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		e.be.WaitForDeliveries(ctx)
	}()
	waitFor(t, "the queue to close", e.be.deliveries.closedForTest)
	close(release)
	select {
	case <-waited:
	case <-time.After(time.Minute):
		t.Fatal("timed out waiting for shutdown")
	}

	if got, want := e.deliveredEvents(t, id), ([]webhook.Event{webhook.EventBranchTagCreate, webhook.EventPush}); !reflect.DeepEqual(got, want) {
		t.Fatalf("e.deliveredEvents(t, id) = %v, want %v", got, want)
	}
}

// A push whose job does not fit in the repository's share of the queue
// records each of its events as undelivered, with the reason, so they can
// be redelivered.
func TestAfterPushQueueFullRecordsUndelivered(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagCreate, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	release := make(chan struct{})
	for range maxRepoDeliveries {
		if got := e.be.deliveries.enqueue(0, e.repo.ID(), func() { <-release }); got != enqueued {
			t.Fatalf("e.be.deliveries.enqueue(0, e.repo.ID(), func() { <-release }) = %v, want %v", got, enqueued)
		}
	}
	if got := e.be.deliveries.enqueue(0, e.repo.ID(), func() {}); got != enqueueRepoFull {
		t.Fatalf("e.be.deliveries.enqueue(0, e.repo.ID(), func() {}) = %v, want %v", got, enqueueRepoFull)
	}

	e.be.AfterPush(e.ctx, e.repo, e.admin, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})
	// The blockers still hold the queue.
	e.drainRecordings(t)
	list, err := e.be.ListWebhookDeliveries(e.ctx, e.repo, id)
	if err != nil {
		t.Fatal(err)
	}
	var got []webhook.Event
	for _, d := range list {
		full, err := e.be.WebhookDelivery(e.ctx, e.repo, id, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := full.RequestError.String, errRepoDeliveriesFull.Error(); got != want {
			t.Fatalf("full.RequestError.String = %v, want %v", got, want)
		}
		if got := full.ResponseStatus; got != 0 {
			t.Fatalf("full.ResponseStatus = %v, want %v", got, 0)
		}
		got = append(got, d.Event)
	}
	if got, want := got, ([]webhook.Event{webhook.EventBranchTagCreate, webhook.EventPush}); !reflect.DeepEqual(got, want) {
		t.Fatalf("got = %v, want %v", got, want)
	}

	close(release)
	e.drainDeliveries(t)
}

// A push whose events are dropped does not wait for them to be recorded: the
// recorder may be busy, and the push returns anyway. Once it is free, they
// are recorded.
func TestAfterPushQueueFullDoesNotWaitForRecording(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagCreate, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))
	unblock := blockDeliveries(t, e, 0)
	defer unblock()

	release := make(chan struct{})
	started := make(chan struct{})
	if !e.be.recorder.submit(func() { close(started); <-release }) {
		t.Fatal("e.be.recorder.submit() = false, want true")
	}
	<-started

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		e.be.AfterPush(e.ctx, e.repo, e.admin, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})
	}()
	select {
	case <-returned:
	case <-time.After(30 * time.Second):
		t.Fatal("AfterPush waited for the recorder")
	}
	list, err := e.be.ListWebhookDeliveries(e.ctx, e.repo, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(list); got != 0 {
		t.Fatalf("len(list) = %v, want %v before the recorder is free", got, 0)
	}

	close(release)
	e.drainRecordings(t)
	list, err = e.be.ListWebhookDeliveries(e.ctx, e.repo, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(list); got != 2 {
		t.Fatalf("len(list) = %v, want %v", got, 2)
	}
}

// When the recorder is backed up too, a dropped push is logged and not
// recorded, rather than queued without bound.
func TestAfterPushQueueFullAndRecorderFullIsLogged(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))
	unblock := blockDeliveries(t, e, 0)
	defer unblock()

	e.be.recorder = newRecorder(1, e.be.logger)
	release := make(chan struct{})
	started := make(chan struct{})
	e.be.recorder.submit(func() { close(started); <-release })
	<-started

	e.be.AfterPush(e.ctx, e.repo, e.admin, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})
	if !strings.Contains(e.logs.String(), "dropped and not recorded: too many recordings pending") {
		t.Fatal("not true: strings.Contains(e.logs.String(), \"dropped and not recorded: too many recordings pending\")")
	}
	close(release)
	e.drainRecordings(t)
	list, err := e.be.ListWebhookDeliveries(e.ctx, e.repo, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(list); got != 0 {
		t.Fatalf("len(list) = %v, want %v", got, 0)
	}
}

// forEachPushEvent stops at the first ref once its context is done and says
// how far it got, so the queue-full path can log what it left unrecorded.
func TestForEachPushEventStopsWhenContextDone(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	commit := makeCommit(t, e.be.repoPath("repo"))
	subs := pushSubscribers{webhook.EventPush: {{ID: 1}}}
	refs := []hooks.HookArg{
		{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"},
		{OldSha: zeroSha, NewSha: commit, RefName: "refs/tags/v1"},
	}
	ctx := e.ctx

	calls := 0
	if got := e.be.forEachPushEvent(ctx, e.repo, e.admin, refs, subs, func([]models.Webhook, webhook.EventPayload) bool {
		calls++
		return true
	}); got != 2 {
		t.Fatalf("forEachPushEvent with a callback that always continues = %v, want %v", got, 2)
	}
	if got := calls; got != 2 {
		t.Fatalf("calls = %v, want %v", got, 2)
	}

	cctx, cancel := context.WithCancel(ctx)
	calls = 0
	if got := e.be.forEachPushEvent(cctx, e.repo, e.admin, refs, subs, func([]models.Webhook, webhook.EventPayload) bool {
		calls++
		cancel()
		return true
	}); got != 1 {
		t.Fatalf("forEachPushEvent with a callback that cancels the context = %v, want %v", got, 1)
	}
	if got := calls; got != 1 {
		t.Fatalf("calls = %v, want %v", got, 1)
	}
	if strings.Contains(e.logs.String(), "error creating push webhook") {
		t.Fatal("not true: !strings.Contains(e.logs.String(), \"error creating push webhook\")")
	}
}

// A push to a repository without webhooks for its events builds no payload
// and queues nothing: the owner row is broken here, so building one
// would log an error.
func TestAfterPushWithoutSubscribersBuildsNothing(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	e.seedHook(t, webhook.EventRepository)
	commit := makeCommit(t, e.be.repoPath("repo"))
	corruptOwner(t, e)

	e.be.AfterPush(e.ctx, e.repo, e.admin, []hooks.HookArg{
		{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"},
		{OldSha: zeroSha, NewSha: commit, RefName: "refs/tags/v1"},
	})

	pending, _ := e.be.deliveries.pending()
	if got := pending; got != 0 {
		t.Fatalf("pending = %v, want %v", got, 0)
	}
	if strings.Contains(e.logs.String(), "webhook") {
		t.Fatal("not true: !strings.Contains(e.logs.String(), \"webhook\")")
	}
}

// A payload that cannot be built is logged and skipped; the push's other
// events are still sent.
func TestAfterPushSkipsAnEventItCannotBuild(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	e.afterPush(t, e.admin, []hooks.HookArg{
		// No such commit, so its log cannot be read.
		{OldSha: someSha, NewSha: strings.Repeat("2", 40), RefName: "refs/heads/broken"},
		{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"},
	})

	if !strings.Contains(e.logs.String(), "error creating push webhook") {
		t.Fatal("not true: strings.Contains(e.logs.String(), \"error creating push webhook\")")
	}
	got := e.deliveredPushes(t, id)
	if got := len(got); got != 1 {
		t.Fatalf("len(got) = %v, want %v", got, 1)
	}
	if got := got[0].Ref; got != "refs/heads/main" {
		t.Fatalf("got[0].Ref = %v, want %v", got, "refs/heads/main")
	}
}

// When the subscribers cannot be read, the failure is logged and nothing is
// sent; the push itself has already happened.
func TestAfterPushSurvivesSubscriberLookupFailure(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	e.seedHook(t, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))
	// Postgres refuses to drop a table other tables' foreign keys name
	// unless they go too.
	execAll(t, e.ctx, e.be.db, byDriver(e.be.db, []string{"DROP TABLE webhooks"}, []string{"DROP TABLE webhooks CASCADE"}))

	e.afterPush(t, e.admin, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})

	if !strings.Contains(e.logs.String(), "push webhook events not sent: reading the subscribers failed") {
		t.Fatal("not true: strings.Contains(e.logs.String(), \"push webhook events not sent: reading the subscribers failed\")")
	}
}

// A repository deleted before its push's events are sent sends none.
func TestAfterPushRepositoryGoneSendsNothing(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	e.seedHook(t, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	release := make(chan struct{})
	if got := e.be.deliveries.enqueue(0, e.repo.ID(), func() { <-release }); got != enqueued {
		t.Fatalf("e.be.deliveries.enqueue(0, e.repo.ID(), func() { <-release }) = %v, want %v", got, enqueued)
	}
	e.be.AfterPush(e.ctx, e.repo, e.admin, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})
	_, err := e.be.db.ExecContext(e.ctx, e.be.db.Rebind("DELETE FROM repos WHERE id = ?"), e.repo.ID())
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	e.drainDeliveries(t)

	if strings.Contains(e.logs.String(), "webhook event not delivered") {
		t.Fatal("not true: !strings.Contains(e.logs.String(), \"webhook event not delivered\")")
	}
}

// The post-update work: a push that updated refs writes info/last-modified;
// one that updated none leaves it alone.
func TestAfterPushWritesLastModified(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	commit := makeCommit(t, e.be.repoPath("repo"))
	lm := filepath.Join(e.be.repoPath("repo"), "info", "last-modified")

	e.afterPush(t, e.admin, nil)
	_, err := os.Stat(lm)
	if !os.IsNotExist(err) {
		t.Fatal("not true: os.IsNotExist(err)")
	}

	e.afterPush(t, e.admin, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})
	b, err := os.ReadFile(lm)
	if err != nil {
		t.Fatal(err)
	}
	_, err = time.Parse(time.RFC3339, string(b))
	if err != nil {
		t.Fatal(err)
	}
}

// A branch or tag creation sends branch_tag_create.
func TestAfterPushSendsBranchTagCreate(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagCreate)

	e.afterPush(t, e.admin, []hooks.HookArg{{
		OldSha: zeroSha, NewSha: someSha, RefName: "refs/heads/feature",
	}})

	if got, want := e.deliveredEvents(t, id), ([]webhook.Event{webhook.EventBranchTagCreate}); !reflect.DeepEqual(got, want) {
		t.Fatalf("e.deliveredEvents(t, id) = %v, want %v", got, want)
	}
}

// A branch or tag deletion sends branch_tag_delete.
func TestAfterPushSendsBranchTagDelete(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagDelete)

	e.afterPush(t, e.admin, []hooks.HookArg{{
		OldSha: someSha, NewSha: zeroSha, RefName: "refs/heads/feature",
	}})

	if got, want := e.deliveredEvents(t, id), ([]webhook.Event{webhook.EventBranchTagDelete}); !reflect.DeepEqual(got, want) {
		t.Fatalf("e.deliveredEvents(t, id) = %v, want %v", got, want)
	}
}

// A plain ref update sends no branch_tag event.
func TestAfterPushPlainUpdateSendsNoBranchTag(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagCreate, webhook.EventBranchTagDelete)

	e.afterPush(t, e.admin, []hooks.HookArg{{
		OldSha: someSha, NewSha: someSha, RefName: "refs/heads/feature",
	}})

	if got := len(e.deliveredEvents(t, id)); got != 0 {
		t.Fatalf("len(e.deliveredEvents(t, id)) = %v, want %v", got, 0)
	}
}

// A push that moves a branch sends a push event describing its commits.
func TestAfterPushSendsPushEvent(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	e.afterPush(t, e.admin, []hooks.HookArg{{
		OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main",
	}})

	if got, want := e.deliveredEvents(t, id), ([]webhook.Event{webhook.EventPush}); !reflect.DeepEqual(got, want) {
		t.Fatalf("e.deliveredEvents(t, id) = %v, want %v", got, want)
	}
}

// A new branch on a repository with commits sends both branch_tag_create and
// push, in that order.
func TestAfterPushSendsBranchTagThenPush(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagCreate, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	e.afterPush(t, e.admin, []hooks.HookArg{{
		OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main",
	}})

	if got, want := e.deliveredEvents(t, id), ([]webhook.Event{webhook.EventBranchTagCreate, webhook.EventPush}); !reflect.DeepEqual(got, want) {
		t.Fatalf("e.deliveredEvents(t, id) = %v, want %v", got, want)
	}
}

// A push that updates several refs sends the events of each ref, in the
// order git lists them.
func TestAfterPushSendsEventsForEachRef(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagCreate, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	e.afterPush(t, e.admin, []hooks.HookArg{
		{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"},
		{OldSha: zeroSha, NewSha: commit, RefName: "refs/tags/v1"},
	})

	if got, want := e.deliveredEvents(t, id), ([]webhook.Event{
		webhook.EventBranchTagCreate, webhook.EventPush,
		webhook.EventBranchTagCreate, webhook.EventPush,
	}); !reflect.DeepEqual(got, want) {
		t.Fatalf("e.deliveredEvents(t, id) = %v, want %v", got, want)
	}
}

// A push that deletes a branch sends branch_tag_delete and then a push event
// with no commits, without logging an error.
func TestAfterPushDeleteSendsBranchTagThenPush(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagDelete, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	e.afterPush(t, e.admin, []hooks.HookArg{{
		OldSha: commit, NewSha: zeroSha, RefName: "refs/heads/main",
	}})

	if got, want := e.deliveredEvents(t, id), ([]webhook.Event{webhook.EventBranchTagDelete, webhook.EventPush}); !reflect.DeepEqual(got, want) {
		t.Fatalf("e.deliveredEvents(t, id) = %v, want %v", got, want)
	}
	if strings.Contains(e.logs.String(), "error creating push webhook") {
		t.Fatal("not true: !strings.Contains(e.logs.String(), \"error creating push webhook\")")
	}
}

// A push with neither a public key nor a username, such as an anonymous HTTP
// or keyless SSH push with anon-access read-write, still sends its events:
// the server authorized the push.
func TestAfterPushAnonymousPush(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagCreate, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	e.afterPush(t, nil, []hooks.HookArg{{
		OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main",
	}})

	if got, want := e.deliveredEvents(t, id), ([]webhook.Event{webhook.EventBranchTagCreate, webhook.EventPush}); !reflect.DeepEqual(got, want) {
		t.Fatalf("e.deliveredEvents(t, id) = %v, want %v", got, want)
	}
}

// With both SHAs zero the event is classified as a creation, because the old
// SHA is checked first. This documents that classification.
func TestAfterPushBothShasZeroIsCreate(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagCreate, webhook.EventBranchTagDelete)

	e.afterPush(t, e.admin, []hooks.HookArg{{
		OldSha: zeroSha, NewSha: zeroSha, RefName: "refs/heads/feature",
	}})

	if got, want := e.deliveredEvents(t, id), ([]webhook.Event{webhook.EventBranchTagCreate}); !reflect.DeepEqual(got, want) {
		t.Fatalf("e.deliveredEvents(t, id) = %v, want %v", got, want)
	}
}

// A push whose post-push work is still running when shutdown starts has its
// webhook events queued, and then sent, before shutdown ends: the wait for the
// post-push work comes before the one for the deliveries, which close the
// queue. Without it the events find the queue closed and are lost.
func TestShutdownWaitsForAfterPushInFlight(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventBranchTagCreate, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	started, release := make(chan struct{}), make(chan struct{})
	e.be.afterPushStarted = func() {
		close(started)
		<-release
	}
	pushed := make(chan struct{})
	go func() {
		defer close(pushed)
		e.be.AfterPush(e.ctx, e.repo, e.admin, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})
	}()
	<-started

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		e.be.WaitForAfterPush(ctx)
		e.be.WaitForDeliveries(ctx)
	}()
	select {
	case <-stopped:
		t.Fatal("shutdown ended while the post-push work was running")
	case <-time.After(50 * time.Millisecond):
	}
	if e.be.deliveries.closedForTest() {
		t.Fatal("the delivery queue closed while the post-push work was running")
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(time.Minute):
		t.Fatal("timed out waiting for shutdown")
	}
	<-pushed

	if got, want := e.deliveredEvents(t, id), ([]webhook.Event{webhook.EventBranchTagCreate, webhook.EventPush}); !reflect.DeepEqual(got, want) {
		t.Fatalf("e.deliveredEvents(t, id) = %v, want %v", got, want)
	}
}

// Once the wait for the post-push work is over, a push's work does nothing
// but log, and does not block shutdown; a wait that runs out of time gives up
// and closes the gate all the same.
func TestAfterPushAfterShutdownIsRefused(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	// A call that never ends, and a wait that is already out of time.
	if !e.be.afterPushes.begin() {
		t.Fatal("the gate was closed at the start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.be.WaitForAfterPush(ctx)
	if !strings.Contains(e.logs.String(), "shutting down with push work still running") {
		t.Errorf("no warning about the work left in the log:\n%s", e.logs.String())
	}
	e.be.afterPushes.end()

	e.be.AfterPush(e.ctx, e.repo, e.admin, []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}})
	e.be.WaitForDeliveries(e.ctx)
	if got := e.deliveredEvents(t, id); len(got) != 0 {
		t.Errorf("a push after shutdown sent %v", got)
	}
	if !strings.Contains(e.logs.String(), "push work skipped: server is shutting down") {
		t.Errorf("no line about the skipped push work in the log:\n%s", e.logs.String())
	}
}

// One push does not keep a sender for every event of every ref: past
// maxPushJobEvents the rest are recorded as failed deliveries instead of
// sent, so a user's pushes cannot hold the senders for hours.
func TestAfterPushRecordsEventsOverTheJobBudget(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))

	var refs []hooks.HookArg
	for i := 0; i < maxPushJobEvents+3; i++ {
		refs = append(refs, hooks.HookArg{OldSha: commit, NewSha: commit, RefName: fmt.Sprintf("refs/heads/b%d", i)})
	}
	e.be.AfterPush(e.ctx, e.repo, e.admin, refs)
	e.drainDeliveries(t)

	list, err := e.be.ListWebhookDeliveries(e.ctx, e.repo, id)
	if err != nil {
		t.Fatal(err)
	}
	// Only the newest 100 deliveries of a webhook are kept, and the ones
	// over the budget are the newest.
	if got, want := len(list), 100; got != want {
		t.Fatalf("len(list) = %v, want %v", got, want)
	}
	over := 0
	for _, d := range list {
		full, err := e.be.WebhookDelivery(e.ctx, e.repo, id, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if full.RequestError.String == errPushJobBudget.Error() {
			over++
		}
	}
	if got := over; got != 3 {
		t.Fatalf("events over the budget = %v, want %v", got, 3)
	}
}

// Only branches and tags make branch/tag events; a created or deleted
// refs/notes/* ref makes just a push event.
func TestForEachPushEventBranchTagNamespace(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	commit := makeCommit(t, e.be.repoPath("repo"))
	subs := pushSubscribers{
		webhook.EventBranchTagCreate: {{ID: 1}},
		webhook.EventBranchTagDelete: {{ID: 1}},
		webhook.EventPush:            {{ID: 2}},
	}
	refs := []hooks.HookArg{
		{OldSha: zeroSha, NewSha: commit, RefName: "refs/notes/commits"},
		{OldSha: commit, NewSha: zeroSha, RefName: "refs/notes/commits"},
		{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/dev"},
		{OldSha: commit, NewSha: zeroSha, RefName: "refs/tags/v1"},
	}
	var got []webhook.Event
	e.be.forEachPushEvent(e.ctx, e.repo, e.admin, refs, subs, func(_ []models.Webhook, ev webhook.EventPayload) bool {
		got = append(got, ev.Event())
		return true
	})
	want := []webhook.Event{
		webhook.EventPush, webhook.EventPush,
		webhook.EventBranchTagCreate, webhook.EventPush,
		webhook.EventBranchTagDelete, webhook.EventPush,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

// getRepoStore records the deadline of GetRepoByID's context.
type getRepoStore struct {
	store.Store
	hasDeadline atomic.Bool
}

func (s *getRepoStore) GetRepoByID(ctx context.Context, h db.Handler, id int64) (models.Repo, error) {
	_, ok := ctx.Deadline()
	s.hasDeadline.Store(ok)
	return s.Store.GetRepoByID(ctx, h, id)
}

// A push job reads its repository with a deadline, so a database that does
// not answer cannot hold a sender for good.
func TestSendPushEventsReadsRepositoryWithDeadline(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	st := &getRepoStore{Store: e.be.store}
	e.be.store = st

	e.be.sendPushEvents(context.Background(), e.repo.ID(), e.admin, nil, pushSubscribers{})

	if !st.hasDeadline.Load() {
		t.Fatal("GetRepoByID got a context without a deadline")
	}
}

// A push that is still queued when the shutdown wait runs out is recorded as
// undelivered, and one that arrives after the queue is closed is too.
func TestAfterPushShutdownRecordsUndelivered(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	id := e.seedHook(t, webhook.EventPush)
	commit := makeCommit(t, e.be.repoPath("repo"))
	blockDeliveries(t, e, 10)
	refs := []hooks.HookArg{{OldSha: zeroSha, NewSha: commit, RefName: "refs/heads/main"}}

	e.be.AfterPush(e.ctx, e.repo, e.admin, refs)
	ctx, cancel := context.WithDeadline(e.ctx, time.Now().Add(-time.Second))
	defer cancel()
	e.be.WaitForDeliveries(ctx)
	e.be.AfterPush(e.ctx, e.repo, e.admin, refs)
	e.drainRecordings(t)

	want := []string{errShuttingDown.Error(), errShuttingDown.Error()}
	if got := e.deliveryErrors(t, id); !slices.Equal(got, want) {
		t.Fatalf("request errors = %q, want %q", got, want)
	}
}

// queryCountingStore counts the webhook reads that list and push paths make.
type queryCountingStore struct {
	store.Store
	perWebhookEvents, perEventSubscribers atomic.Int32
}

func (s *queryCountingStore) GetWebhookEventsByWebhookID(ctx context.Context, h db.Handler, id int64) ([]models.WebhookEvent, error) {
	s.perWebhookEvents.Add(1)
	return s.Store.GetWebhookEventsByWebhookID(ctx, h, id)
}

func (s *queryCountingStore) GetWebhooksByRepoIDWhereEvent(ctx context.Context, h db.Handler, repoID int64, events []int) ([]models.Webhook, error) {
	s.perEventSubscribers.Add(1)
	return s.Store.GetWebhooksByRepoIDWhereEvent(ctx, h, repoID, events)
}

// Listing webhooks reads their events with one query however many there
// are, and a push reads its subscribers with one, for all three events.
func TestWebhookReadsDoNotQueryPerWebhookOrEvent(t *testing.T) {
	t.Parallel()
	e := newWebhookEnv(t)
	cs := &queryCountingStore{Store: e.be.store}
	e.be.store = cs
	for i := range 4 {
		e.createHook(t, fmt.Sprintf("https://93.184.216.34/%d", i), webhook.EventPush, webhook.EventBranchTagCreate)
	}

	hooks, err := e.be.ListWebhooks(e.ctx, e.repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(hooks) != 4 {
		t.Fatalf("len(hooks) = %v, want 4", len(hooks))
	}
	for _, h := range hooks {
		if got, want := sortedEvents(h.Events), ([]webhook.Event{webhook.EventBranchTagCreate, webhook.EventPush}); !reflect.DeepEqual(got, want) {
			t.Fatalf("webhook %d events = %v, want %v", h.ID, got, want)
		}
	}
	if got := cs.perWebhookEvents.Load(); got != 0 {
		t.Fatalf("per-webhook event queries = %v, want 0", got)
	}

	e.be.queuePushEvents(e.ctx, e.repo, e.admin, nil)
	e.drainDeliveries(t)
	if got := cs.perEventSubscribers.Load(); got != 0 {
		t.Fatalf("per-event subscriber queries = %v, want 0", got)
	}
}
