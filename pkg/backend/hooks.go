package backend

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/soft-serve/git"
	"github.com/charmbracelet/soft-serve/pkg/db"
	"github.com/charmbracelet/soft-serve/pkg/db/models"
	"github.com/charmbracelet/soft-serve/pkg/hooks"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/webhook"
)

// AfterPush does the post-receive and post-update work, in the server
// rather than in a hook process, for a push to repo by user that updated
// refs. The transport calls it once receive-pack has exited, with
// the refs git gave post-receive (see hooks.PushRefs): only the refs it
// actually updated, so a ref that git or a hook rejected sends nothing.
//
// It writes the repository's info/last-modified and queues the push and
// branch/tag webhook events on the server's bounded delivery queue, behind
// the repository's other events. The events name user, the account the
// transport authenticated, as their sender and pusher: nil, for an
// anonymous or keyless push or a key with no account, leaves them empty.
//
// The push has happened, so a failure is logged rather than returned, and a
// caller that has gone away does not stop it (see afterChangeContext).
// Shutdown waits for the calls in flight (WaitForAfterPush); one that starts
// after that wait is over does nothing but log, since the delivery queue and
// the database are about to close.
func (d *Backend) AfterPush(ctx context.Context, repo proto.Repository, user proto.User, refs []hooks.HookArg) {
	if repo == nil || len(refs) == 0 {
		return
	}
	if !d.afterPushes.begin() {
		d.logger.Warn("push work skipped: server is shutting down", "repo", repo.Name(), "refs", len(refs))
		return
	}
	defer d.afterPushes.end()
	if d.afterPushStarted != nil {
		d.afterPushStarted()
	}
	ctx, cancel := afterChangeContext(ctx)
	defer cancel()

	if err := d.populateLastModified(ctx, repo.Name()); err != nil {
		d.logger.Error("error populating last-modified", "repo", repo.Name(), "err", err)
	}
	d.queuePushEvents(ctx, repo, user, refs)
}

// afterPushGate counts the AfterPush calls in flight and refuses new ones once
// closed. Its zero value is open and ready to use.
type afterPushGate struct {
	mu     sync.Mutex
	count  int
	closed bool
	// idle is closed when count returns to zero; it is set while count > 0.
	idle chan struct{}
}

// begin reports whether a call may start, and counts it if so.
func (g *afterPushGate) begin() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	if g.count == 0 {
		g.idle = make(chan struct{})
	}
	g.count++
	return true
}

// end uncounts a call begin allowed.
func (g *afterPushGate) end() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.count--
	if g.count == 0 {
		close(g.idle)
	}
}

// closeWhenIdle closes the gate at a moment when no call is in flight, and
// returns nil. Calls may still begin while it waits. When ctx is done first
// it closes the gate anyway and returns how many calls are left, with ctx's
// error.
func (g *afterPushGate) closeWhenIdle(ctx context.Context) (int, error) {
	for {
		g.mu.Lock()
		if g.count == 0 {
			g.closed = true
			g.mu.Unlock()
			return 0, nil
		}
		idle := g.idle
		g.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
			g.mu.Lock()
			g.closed = true
			left := g.count
			g.mu.Unlock()
			return left, ctx.Err()
		}
	}
}

// WaitForAfterPush waits for the AfterPush calls in flight, which write
// last-modified and queue the push's webhook events, and makes later calls
// do nothing. Shutdown calls it after the servers have stopped, before it
// closes the delivery queue and the caller closes the database. A handler
// that a drain cut off can reach AfterPush after the drain, so calls that
// begin during the wait are waited for too. It gives up when ctx is done and
// logs a warning, since the calls left may then find the queue or the
// database closed.
func (d *Backend) WaitForAfterPush(ctx context.Context) {
	if left, err := d.afterPushes.closeWhenIdle(ctx); err != nil {
		d.logger.Warn("shutting down with push work still running", "pending", left, "err", err)
	}
}

// pushSubscribers are the active webhooks of a repository that subscribe to
// each event a push sends.
type pushSubscribers map[webhook.Event][]models.Webhook

// pushEvents are the events a push sends, in the order it sends them for
// each ref.
var pushEvents = []webhook.Event{webhook.EventBranchTagCreate, webhook.EventBranchTagDelete, webhook.EventPush}

// eventInts returns evs as the ints the store takes.
func eventInts(evs []webhook.Event) []int {
	ints := make([]int, len(evs))
	for i, ev := range evs {
		ints[i] = int(ev)
	}
	return ints
}

// queuePushEvents queues the webhook events of a push to repo on the
// delivery queue, as one job that sends them in order. The subscribers are
// read once, and a push to a repository without any sends nothing and
// builds no payload.
func (d *Backend) queuePushEvents(ctx context.Context, repo proto.Repository, user proto.User, refs []hooks.HookArg) {
	// One query reads the subscribers of all the events. Its rows come by
	// webhook, so each event's list keeps the webhook order.
	rows, err := d.store.GetWebhookSubscriptionsByRepoIDWhereEvent(ctx, d.db, repo.ID(), eventInts(pushEvents))
	if err != nil {
		d.logger.Error("push webhook events not sent: reading the subscribers failed", "repo", repo.Name(), "err", err)
		return
	}
	subs := pushSubscribers{}
	for _, r := range rows {
		ev := webhook.Event(r.Event)
		subs[ev] = append(subs[ev], r.Webhook)
	}
	if len(subs) == 0 {
		return
	}

	bg := context.WithoutCancel(ctx)
	job := func() {
		if d.abandoned.Load() {
			// Shutdown gave up on the queue: record the events rather than
			// send them, so they can be redelivered.
			d.recordDroppedPush(bg, repo, user, refs, subs, errShuttingDown)
			return
		}
		d.sendPushEvents(bg, repo.ID(), user, refs, subs)
	}
	var reason error
	switch d.deliveries.enqueue(repo.UserID(), repo.ID(), job) {
	case enqueueClosed:
		d.logger.Warn("push webhook events skipped: server is shutting down", "repo_id", repo.ID(), "refs", len(refs))
		reason = errShuttingDown
	case enqueueFull:
		d.logger.Error("push webhook events dropped: delivery queue is full", "repo_id", repo.ID(), "refs", len(refs), "queued", maxQueuedDeliveries)
		reason = errDeliveryQueueFull
	case enqueueRepoFull:
		d.logger.Error("push webhook events dropped: repository has too many pending deliveries", "repo_id", repo.ID(), "refs", len(refs), "pending", maxRepoDeliveries)
		reason = errRepoDeliveriesFull
	case enqueueOwnerFull:
		d.logger.Error("push webhook events dropped: owner has too many queued deliveries", "repo_id", repo.ID(), "refs", len(refs), "owner_id", repo.UserID(), "queued", maxOwnerQueuedDeliveries)
		reason = errOwnerDeliveriesFull
	}
	if reason != nil {
		// As for other events, a dropped event is recorded so it can be
		// redelivered. Building and recording them is left to the
		// recorder, with a time limit for the whole push, so the push
		// does not wait for it, however many refs and hooks it has.
		d.recordDropped("push webhook events", repo.ID(), func() {
			d.recordDroppedPush(bg, repo, user, refs, subs, reason)
		})
	}
}

// recordDroppedPush records the events of a push that was dropped for reason,
// building each just before it is recorded. It stops after maxRecordJobTime,
// and logs the refs it left.
func (d *Backend) recordDroppedPush(bg context.Context, repo proto.Repository, user proto.User, refs []hooks.HookArg, subs pushSubscribers, reason error) {
	ctx, cancel := context.WithTimeout(bg, maxRecordJobTime)
	defer cancel()
	done := d.forEachPushEvent(ctx, repo, user, refs, subs, func(whs []models.Webhook, ev webhook.EventPayload) bool {
		if ctx.Err() != nil {
			return false
		}
		if err := d.webhooks.RecordUndelivered(ctx, whs, ev, reason); err != nil {
			d.logger.Error("dropped webhook event not recorded", "event", ev.Event(), "repo_id", ev.RepositoryID(), "err", err)
		}
		return true
	})
	if left := len(refs) - done; left > 0 {
		d.logger.Error("dropped push webhook events not recorded: out of time", "repo_id", repo.ID(), "refs", len(refs), "refs_not_recorded", left, "err", ctx.Err())
	}
}

// sendPushEvents builds and sends the events of a push to the repository
// with ID id. It runs on the delivery queue. The repository is read again,
// so the payloads describe it as it is now, under its current name. Each
// payload is built just before it is sent, so a push of many refs holds one
// at a time. One push may not keep a sender for long: after maxPushJobEvents
// events or maxPushJobTime, the rest are recorded as failed deliveries, so
// they can be redelivered, instead of sent. A job queued before shutdown runs like any other; shutdown's
// wait for the queue (WaitForDeliveries) bounds it, and a job still queued
// when that wait ends records its events instead (see abandoned).
func (d *Backend) sendPushEvents(ctx context.Context, id int64, user proto.User, refs []hooks.HookArg, subs pushSubscribers) {
	// The read has a deadline of its own: this job holds a sender, and a
	// database that does not answer must not hold it for good.
	rctx, cancel := context.WithTimeout(ctx, afterChangeTimeout)
	m, err := d.store.GetRepoByID(rctx, d.db, id)
	cancel()
	if errors.Is(err, db.ErrRecordNotFound) {
		d.logger.Debug("push webhook events not sent: the repository is gone", "repo_id", id)
		return
	}
	if err != nil {
		d.logger.Error("push webhook events not sent: reading the repository failed", "repo_id", id, "err", err)
		return
	}
	repo := d.repoFromRow(m.Name, m)
	deadline := time.Now().Add(maxPushJobTime)
	sent, skipped := 0, 0
	var giveUp time.Time
	done := d.forEachPushEvent(ctx, repo, user, refs, subs, func(whs []models.Webhook, ev webhook.EventPayload) bool {
		if sent >= maxPushJobEvents || !time.Now().Before(deadline) {
			// Recording the rest has a bound of its own, or a push of
			// very many refs would hold the sender just to record them.
			if giveUp.IsZero() {
				giveUp = time.Now().Add(afterChangeTimeout)
			} else if time.Now().After(giveUp) {
				return false
			}
			skipped++
			if err := d.webhooks.RecordUndelivered(ctx, whs, ev, errPushJobBudget); err != nil {
				d.logger.Error("push webhook event over budget not recorded", "event", ev.Event(), "repo_id", ev.RepositoryID(), "err", err)
			}
			return true
		}
		sent++
		if err := d.webhooks.Deliver(ctx, whs, ev); err != nil {
			d.logEventNotDelivered(ev, err)
		}
		return true
	})
	if skipped > 0 {
		d.logger.Warn("push webhook events over budget recorded without sending", "repo_id", id, "sent", sent, "recorded", skipped)
	}
	if left := len(refs) - done; left > 0 && ctx.Err() == nil {
		d.logger.Error("push webhook events over budget not recorded: out of time", "repo_id", id, "refs_not_recorded", left)
	}
}

// forEachPushEvent builds, for each ref in order, the branch/tag event of a
// created or deleted ref and then the push event, each only when it has
// subscribers, and calls fn with them. It stops when fn returns false or
// ctx is done, and returns how many refs it went through to the end. A
// payload that cannot be built is logged and skipped.
func (d *Backend) forEachPushEvent(ctx context.Context, repo proto.Repository, user proto.User, refs []hooks.HookArg, subs pushSubscribers, fn func([]models.Webhook, webhook.EventPayload) bool) int {
	for i, ref := range refs {
		if ctx.Err() != nil {
			return i
		}
		var ev webhook.Event
		// Only branches and tags make branch/tag events; other refs, such
		// as refs/notes/*, only make push events.
		if isBranchOrTagRef(ref.RefName) {
			switch {
			case git.IsZeroHash(ref.OldSha):
				ev = webhook.EventBranchTagCreate
			case git.IsZeroHash(ref.NewSha):
				ev = webhook.EventBranchTagDelete
			}
		}
		if whs := subs[ev]; ev != 0 && len(whs) > 0 {
			if payload, err := d.buildPushEvent(ctx, ev, repo, user, ref); err != nil {
				d.logger.Error("error creating branch_tag webhook", "repo", repo.Name(), "ref", ref.RefName, "err", err)
			} else if !fn(whs, payload) {
				return i
			}
		}
		if whs := subs[webhook.EventPush]; len(whs) > 0 {
			if payload, err := d.buildPushEvent(ctx, webhook.EventPush, repo, user, ref); err != nil {
				d.logger.Error("error creating push webhook", "repo", repo.Name(), "ref", ref.RefName, "err", err)
			} else if !fn(whs, payload) {
				return i
			}
		}
	}
	return len(refs)
}

// buildPushEvent builds the payload of event ev for ref, giving it at most
// afterChangeTimeout.
func (d *Backend) buildPushEvent(ctx context.Context, ev webhook.Event, repo proto.Repository, user proto.User, ref hooks.HookArg) (webhook.EventPayload, error) {
	ctx, cancel := context.WithTimeout(ctx, afterChangeTimeout)
	defer cancel()
	switch ev {
	case webhook.EventPush:
		return d.webhooks.NewPushEvent(ctx, user, repo, ref.RefName, ref.OldSha, ref.NewSha)
	case webhook.EventBranchTagCreate, webhook.EventBranchTagDelete:
		return d.webhooks.NewBranchTagEvent(ctx, user, repo, ref.RefName, ref.OldSha, ref.NewSha)
	}
	return nil, fmt.Errorf("not a push event: %v", ev)
}

// isBranchOrTagRef reports whether name is a branch or a tag.
func isBranchOrTagRef(name string) bool {
	return strings.HasPrefix(name, "refs/heads/") || strings.HasPrefix(name, "refs/tags/")
}
