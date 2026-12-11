package backend

import (
	"context"
	"encoding/json"
	"errors"
	neturl "net/url"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"charm.land/log/v2"
	"github.com/charmbracelet/soft-serve/internal/termtext"
	"github.com/charmbracelet/soft-serve/pkg/db"
	"github.com/charmbracelet/soft-serve/pkg/db/models"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/ssrf"
	"github.com/charmbracelet/soft-serve/pkg/store"
	"github.com/charmbracelet/soft-serve/pkg/webhook"
	"github.com/google/uuid"
)

// WebhookInput is a webhook as CreateWebhook and UpdateWebhook write it:
// everything but its repository and ID.
type WebhookInput struct {
	// URL is where the webhook's requests go.
	URL string
	// ContentType is how a request's body is encoded.
	ContentType webhook.ContentType
	// Secret signs the requests; empty for none.
	Secret string
	// Events are the events the webhook is sent for. A repeated event
	// counts once.
	Events []webhook.Event
	// Active is whether requests are sent at all.
	Active bool
}

// CreateWebhook creates a webhook for a repository.
func (d *Backend) CreateWebhook(ctx context.Context, repo proto.Repository, in WebhookInput) error {
	url := termtext.Sanitize(in.URL)
	if err := validateWebhookInput(ctx, d.webhookAllowedHosts(), url, in.ContentType, in.Events); err != nil {
		return err
	}
	events := dedupeEvents(in.Events)

	err := d.db.TransactionContext(ctx, func(tx *db.Tx) error {
		lastID, err := d.store.CreateWebhook(ctx, tx, models.Webhook{RepoID: repo.ID(), URL: url, Secret: in.Secret, ContentType: int(in.ContentType), Active: in.Active})
		if err != nil {
			return err
		}

		// The cap is checked after the insert, in the same transaction, which
		// rolls the insert back if the repository is over it. On SQLite the
		// transaction holds the write lock through the count: from BEGIN
		// IMMEDIATE (see db.Open), or, when the data source asks for deferred
		// transactions, from the insert, which is why it comes first. On
		// Postgres the count locks the repository first, so creates racing
		// at the cap take turns.
		total, err := d.store.LockAndCountWebhooks(ctx, tx, repo.ID())
		if err != nil {
			return err
		}
		if total > webhook.MaxWebhooksPerRepo {
			return webhook.ErrTooManyWebhooks
		}

		evs := make([]int, len(events))
		for i, e := range events {
			evs[i] = int(e)
		}
		if err := d.store.CreateWebhookEvents(ctx, tx, lastID, evs); err != nil {
			return err
		}

		return nil
	})
	// A repository deleted meanwhile fails the insert on its foreign key;
	// report it as gone.
	return store.RepoGoneError(ctx, d.store, d.db, repo.ID(), err)
}

// Webhook returns a webhook for a repository.
func (d *Backend) Webhook(ctx context.Context, repo proto.Repository, id int64) (webhook.Hook, error) {
	var wh webhook.Hook
	if err := d.db.ReadTransactionContext(ctx, func(tx *db.Tx) error {
		h, err := d.store.GetWebhookByID(ctx, tx, repo.ID(), id)
		if err != nil {
			return webhookNotFound(err)
		}
		events, err := d.store.GetWebhookEventsByWebhookID(ctx, tx, id)
		if err != nil {
			return err
		}

		evs := make([]webhook.Event, len(events))
		for i, e := range events {
			evs[i] = webhook.Event(e.Event)
		}
		wh = webhook.NewHook(h, evs)

		return nil
	}); err != nil {
		return webhook.Hook{}, err
	}

	return wh, nil
}

// ListWebhooks lists webhooks for a repository.
func (d *Backend) ListWebhooks(ctx context.Context, repo proto.Repository) ([]webhook.Hook, error) {
	var webhooks []models.Webhook
	webhookEvents := map[int64][]models.WebhookEvent{}
	if err := d.db.ReadTransactionContext(ctx, func(tx *db.Tx) error {
		var err error
		webhooks, err = d.store.GetWebhooksByRepoID(ctx, tx, repo.ID())
		if err != nil {
			return err
		}

		// One query for every webhook's events, not one per webhook.
		events, err := d.store.GetWebhookEventsByRepoID(ctx, tx, repo.ID())
		if err != nil {
			return err
		}
		for _, e := range events {
			webhookEvents[e.WebhookID] = append(webhookEvents[e.WebhookID], e)
		}

		return nil
	}); err != nil {
		return nil, err
	}

	hooks := make([]webhook.Hook, len(webhooks))
	for i, h := range webhooks {
		events := make([]webhook.Event, len(webhookEvents[h.ID]))
		for i, e := range webhookEvents[h.ID] {
			events[i] = webhook.Event(e.Event)
		}

		hooks[i] = webhook.NewHook(h, events)
	}

	return hooks, nil
}

// UpdateWebhook replaces the webhook id of repo with in.
func (d *Backend) UpdateWebhook(ctx context.Context, repo proto.Repository, id int64, in WebhookInput) error {
	url := termtext.Sanitize(in.URL)
	if err := validateWebhookInput(ctx, d.webhookAllowedHosts(), url, in.ContentType, in.Events); err != nil {
		return err
	}
	updatedEvents := dedupeEvents(in.Events)

	return d.db.TransactionContext(ctx, func(tx *db.Tx) error {
		// The webhook must belong to this repository: the update matches no
		// row otherwise and fails with db.ErrRecordNotFound, before the event
		// rewrite below can touch another repository's webhook.
		if err := d.store.UpdateWebhookByID(ctx, tx, models.Webhook{ID: id, RepoID: repo.ID(), URL: url, Secret: in.Secret, ContentType: int(in.ContentType), Active: in.Active}); err != nil {
			return webhookNotFound(err)
		}

		currentEvents, err := d.store.GetWebhookEventsByWebhookID(ctx, tx, id)
		if err != nil {
			return err
		}

		// Delete events that are no longer in the list.
		toBeDeleted := make([]int64, 0)
		for _, e := range currentEvents {
			found := false
			for _, ne := range updatedEvents {
				if int(ne) == e.Event {
					found = true
					break
				}
			}
			if !found {
				toBeDeleted = append(toBeDeleted, e.ID)
			}
		}

		if err := d.store.DeleteWebhookEventsByID(ctx, tx, id, toBeDeleted); err != nil {
			return err
		}

		// Prune events that are already in the list.
		newEvents := make([]int, 0)
		for _, e := range updatedEvents {
			found := false
			for _, ne := range currentEvents {
				if int(e) == ne.Event {
					found = true
					break
				}
			}
			if !found {
				newEvents = append(newEvents, int(e))
			}
		}

		if err := d.store.CreateWebhookEvents(ctx, tx, id, newEvents); err != nil {
			return err
		}

		return nil
	})
}

// DeleteWebhook deletes a webhook for a repository.
func (d *Backend) DeleteWebhook(ctx context.Context, repo proto.Repository, id int64) error {
	// Its events and deliveries go with it by ON DELETE CASCADE. A webhook
	// of another repository matches no row and is not found.
	return d.db.TransactionContext(ctx, func(tx *db.Tx) error {
		// Lock the repository's row first, as creating a webhook does, so
		// that this and a delete of the repository take turns.
		if _, err := d.store.LockAndCountWebhooks(ctx, tx, repo.ID()); err != nil {
			return err
		}
		return webhookNotFound(d.store.DeleteWebhookForRepoByID(ctx, tx, repo.ID(), id))
	})
}

// ListWebhookDeliveries lists webhook deliveries for a webhook belonging to
// the given repository.
//
// The webhook is resolved scoped to the repository, so a caller authorized
// only for repo A cannot read deliveries of a webhook owned by repo B.
func (d *Backend) ListWebhookDeliveries(ctx context.Context, repo proto.Repository, id int64) ([]webhook.Delivery, error) {
	var deliveries []models.WebhookDelivery
	if err := d.db.ReadTransactionContext(ctx, func(tx *db.Tx) error {
		if _, err := d.store.GetWebhookByID(ctx, tx, repo.ID(), id); err != nil {
			return webhookNotFound(err)
		}

		var err error
		deliveries, err = d.store.ListWebhookDeliveriesByWebhookID(ctx, tx, id)
		if err != nil {
			return err
		}

		return nil
	}); err != nil {
		return nil, err
	}

	ds := make([]webhook.Delivery, len(deliveries))
	for i, del := range deliveries {
		ds[i] = webhook.Delivery{
			WebhookDelivery: del,
			Event:           webhook.Event(del.Event),
		}
	}

	return ds, nil
}

// RedeliverWebhookDelivery redelivers a webhook delivery.
//
// An inactive webhook is refused with webhook.ErrWebhookInactive: deactivating
// a webhook stops every request to its URL, including manual redeliveries, so
// a receiver that was turned off is not sent to by mistake. Activate the
// webhook first to redeliver.
func (d *Backend) RedeliverWebhookDelivery(ctx context.Context, repo proto.Repository, id int64, delID uuid.UUID) error {
	var delivery models.WebhookDelivery
	var wh models.Webhook
	if err := d.db.ReadTransactionContext(ctx, func(tx *db.Tx) error {
		var err error
		wh, err = d.store.GetWebhookByID(ctx, tx, repo.ID(), id)
		if err != nil {
			if err = webhookNotFound(err); errors.Is(err, proto.ErrWebhookNotFound) {
				d.logger.Debug("redelivery of an unknown webhook", "webhook", id, "repo", repo.Name())
			} else {
				d.logger.Error("error getting webhook", "webhook", id, "repo", repo.Name(), "err", err)
			}
			return err
		}

		delivery, err = d.store.GetWebhookDeliveryByID(ctx, tx, id, delID)
		if err != nil {
			return deliveryNotFound(err)
		}

		// Checked after the lookup, so an unknown delivery is reported as
		// not found whether or not the webhook is active.
		if !wh.Active {
			return webhook.ErrWebhookInactive
		}

		return nil
	}); err != nil {
		return err
	}

	// Log identifiers only: the stored body, headers and signature carry repo,
	// user and commit data, and must not end up in server logs.
	d.logger.Info("redelivering webhook delivery", "delivery", delID, "webhook", id, "event", webhook.Event(delivery.Event), "repo", repo.Name())

	// The stored body is in the content type the delivery was sent with, which
	// may differ from the webhook's current one if it was changed since. Use
	// the stored Content-Type header and fall back to the webhook's only when
	// that header is missing.
	// An unrecognized stored value is treated like a missing one.
	ct := webhook.ContentType(wh.ContentType) //nolint:gosec // the column holds a ContentType the server wrote (int8 range)
	stored, found, err := storedContentType(delivery.RequestHeaders)
	switch {
	case err != nil:
		d.logger.Warn("unrecognized content type in webhook delivery, using the webhook's", "delivery", delID, "webhook", id, "content_type", ct, "err", err)
	case found:
		ct = stored
	}
	// The stored body is sent as it is. It is still checked to be what its
	// content type says, so a body the server could not have written is
	// refused rather than sent.
	if ct == webhook.ContentTypeForm {
		if _, err := neturl.ParseQuery(delivery.RequestBody); err != nil {
			// The parse error quotes part of the body, so it is returned to
			// the caller but not logged.
			d.logger.Error("error parsing webhook form body", "delivery", delID, "webhook", id)
			return err
		}
	} else {
		var raw json.RawMessage
		if err := json.Unmarshal([]byte(delivery.RequestBody), &raw); err != nil {
			// As above: the error can quote part of the body.
			d.logger.Error("error unmarshaling webhook payload", "delivery", delID, "webhook", id)
			return err
		}
	}

	// The redelivery keeps the GUID the receiver was first sent, so it can
	// tell the event apart from a new one. A delivery recorded before GUIDs
	// were kept across redeliveries may lack a usable header; its own id is
	// the GUID it was sent with then.
	guid := delivery.ID
	if v, ok := storedHeader(delivery.RequestHeaders, webhook.HeaderDelivery); ok {
		if parsed, err := uuid.Parse(v); err == nil {
			guid = parsed
		}
	}

	return d.webhooks.Redeliver(ctx, wh, webhook.Event(delivery.Event), ct, []byte(delivery.RequestBody), guid)
}

// webhookNotFound maps a missing webhook row to proto.ErrWebhookNotFound,
// so the caller never sees the driver's error. Other errors are returned
// unchanged.
func webhookNotFound(err error) error {
	if errors.Is(err, db.ErrRecordNotFound) {
		return proto.ErrWebhookNotFound
	}
	return err
}

// deliveryNotFound is webhookNotFound for a webhook delivery.
func deliveryNotFound(err error) error {
	if errors.Is(err, db.ErrRecordNotFound) {
		return proto.ErrDeliveryNotFound
	}
	return err
}

// storedContentType returns the Content-Type of a delivery from its stored
// request headers. It reports false when there is no Content-Type line.
func storedContentType(headers string) (webhook.ContentType, bool, error) {
	value, ok := storedHeader(headers, "Content-Type")
	if !ok {
		return 0, false, nil
	}
	ct, err := webhook.ParseContentType(value)
	return ct, true, err
}

// storedHeader returns the first value of the header name from a delivery's
// stored request headers, which hold one "Name: value" line per header. Names
// are matched without regard to case. It reports false when there is no such
// line.
func storedHeader(headers, name string) (string, bool) {
	for _, line := range strings.Split(headers, "\n") {
		k, value, ok := strings.Cut(line, ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), name) {
			continue
		}
		return strings.TrimSpace(value), true
	}
	return "", false
}

// WebhookDelivery returns a webhook delivery for a webhook belonging to the
// given repository.
//
// The webhook is resolved scoped to the repository, so a caller authorized
// only for repo A cannot read a delivery of a webhook owned by repo B.
// Deliveries expose the full request URL, headers, and body, so this scoping
// is what keeps them from leaking across repositories.
func (d *Backend) WebhookDelivery(ctx context.Context, repo proto.Repository, webhookID int64, id uuid.UUID) (webhook.Delivery, error) {
	var delivery webhook.Delivery
	if err := d.db.ReadTransactionContext(ctx, func(tx *db.Tx) error {
		if _, err := d.store.GetWebhookByID(ctx, tx, repo.ID(), webhookID); err != nil {
			return webhookNotFound(err)
		}

		del, err := d.store.GetWebhookDeliveryByID(ctx, tx, webhookID, id)
		if err != nil {
			return deliveryNotFound(err)
		}

		delivery = webhook.Delivery{
			WebhookDelivery: del,
			Event:           webhook.Event(del.Event),
		}

		return nil
	}); err != nil {
		return webhook.Delivery{}, err
	}

	return delivery, nil
}

// webhookAllowedHosts returns the private and internal destinations the
// operator allows webhooks to reach (webhook.allowed_hosts).
func (d *Backend) webhookAllowedHosts() ssrf.AllowedHosts {
	if d.cfg == nil {
		return nil
	}
	return d.cfg.Webhook.ParsedAllowedHosts()
}

// validateWebhookInput checks a webhook's URL, content type and events before
// anything is stored. The URL may reach the private and internal
// destinations allowed permits. The URL's hostname lookup ends with ctx.
func validateWebhookInput(ctx context.Context, allowed ssrf.AllowedHosts, url string, contentType webhook.ContentType, events []webhook.Event) error {
	// Validate webhook URL to prevent SSRF attacks.
	if err := webhook.ValidateWebhookURLAllowing(ctx, url, allowed); err != nil {
		return err
	}
	if contentType.String() == "" {
		return webhook.ErrInvalidContentType
	}
	for _, e := range events {
		if e.String() == "" {
			return webhook.ErrInvalidEvent
		}
	}
	return nil
}

// dedupeEvents returns events without repeats, keeping the first occurrence.
// A webhook can subscribe to an event only once.
func dedupeEvents(events []webhook.Event) []webhook.Event {
	seen := make(map[webhook.Event]bool, len(events))
	out := make([]webhook.Event, 0, len(events))
	for _, e := range events {
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out
}

// ShutdownDeliveryTimeout is how long shutdown waits for background
// deliveries. It is separate from the shorter HTTP and SSH drain, since a drain
// that stops early abandons the deliveries. It covers a request that started
// just before shutdown and runs to the client's cap (ssrf.ClientTimeout), with
// time for the re-read of its webhook before it and its record after it (see
// recordTimeout in the webhook package). Only a few seconds are left beyond
// that, so queued deliveries are sent only if the running ones finish sooner.
// The automatic retries of a failed delivery (see the webhook package's
// retryWindow) add a few seconds to a request that failed quickly, and are not
// made after a slow one, so they fit in the same margin. Deliveries still
// queued when the wait ends are recorded as undelivered (see
// WaitForDeliveries).
// A second signal stops the wait early.
const ShutdownDeliveryTimeout = time.Minute

// afterChangeTimeout bounds the reads made after a change is committed to
// build and send its webhook event.
const afterChangeTimeout = 30 * time.Second

// afterChangeContext returns a context for the reads made after a change is
// committed to build and send its webhook event. It keeps ctx's values but not
// its cancellation, so a caller that goes away right after the commit, such as
// an SSH client that disconnects, does not lose the event. The reads are
// bounded by afterChangeTimeout instead. The caller must call the returned
// cancel function.
func afterChangeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), afterChangeTimeout)
}

// SendBranchTagEvent sends the webhook event for the branch or tag ref that
// user created (before is the zero ID) or deleted (after is the zero ID) in
// repo, a change that is already committed, the same way the backend's own
// changes do (see sendAfterChange). It returns an error only when the event
// cannot be built.
func (d *Backend) SendBranchTagEvent(ctx context.Context, user proto.User, repo proto.Repository, ref, before, after string) error {
	ctx, cancel := afterChangeContext(ctx)
	defer cancel()
	ev, err := d.webhooks.NewBranchTagEvent(ctx, user, repo, ref, before, after)
	if err != nil {
		return err
	}
	d.sendAfterChange(ctx, ev)
	return nil
}

// SendDefaultBranchChangeEvent sends the webhook event for user's change of
// repo's default branch from oldBranch, as SendBranchTagEvent does.
func (d *Backend) SendDefaultBranchChangeEvent(ctx context.Context, user proto.User, repo proto.Repository, oldBranch string) error {
	ctx, cancel := afterChangeContext(ctx)
	defer cancel()
	ev, err := d.webhooks.NewDefaultBranchChangeEvent(ctx, user, repo, oldBranch)
	if err != nil {
		return err
	}
	d.sendAfterChange(ctx, ev)
	return nil
}

// sendAfterChange sends the webhook event for a change that is already
// committed. The subscribers are read now and the deliveries run in the
// background, so the caller does not wait on receivers. Neither is cut short
// by the caller's context ending (see afterChangeContext). The change has
// happened, so a failure is logged rather than returned.
func (d *Backend) sendAfterChange(ctx context.Context, ev webhook.EventPayload) {
	ctx, cancel := afterChangeContext(ctx)
	defer cancel()
	hooks, err := d.webhooks.Subscribers(ctx, ev)
	if err != nil {
		d.logEventNotDelivered(ev, err)
		return
	}
	d.deliverAfterChange(ctx, hooks, ev, true)
}

// maxBackgroundDeliveries caps the goroutines that send events in the
// background, and maxQueuedDeliveries caps the events waiting for one of them.
// Together they bound the memory and goroutines the deliveries use.
//
// One repository's events cannot take all of them: maxRepoRunningDeliveries
// caps the senders one repository uses at once, and maxRepoDeliveries caps its
// events queued plus running. A repository whose receivers are slow or never
// answer, each send taking up to the per-hook timeout, then only delays and
// drops its own events, and the others keep being sent.
//
// Nor can one owner's repositories: maxOwnerRunningDeliveries caps the senders
// all of one owner's repositories use at once, and maxOwnerQueuedDeliveries
// caps the events they hold in the queue, a quarter of it. Without the second
// cap, 16 repositories at maxRepoDeliveries each would fill the queue, and a
// user whose receivers stall would get everyone else's events dropped. So a
// user with many repositories whose receivers stall still leaves senders and
// queue room for everyone else.
// A push is one delivery however many refs it carries, so
// maxPushJobEvents and maxPushJobTime bound how much of a sender one push can
// take (see sendPushEvents).
//
// maxRepoRunningDeliveries is 1 so that one repository's events are sent one
// at a time, in the order they were queued. A payload carries the state at
// the time of its change, so a receiver handed two of them out of order, such
// as making a repository private and then public again, would end in the
// wrong state.
const (
	maxBackgroundDeliveries   = 32
	maxQueuedDeliveries       = 1024
	maxRepoRunningDeliveries  = 1
	maxOwnerRunningDeliveries = 8
	maxOwnerQueuedDeliveries  = maxQueuedDeliveries / 4
	maxRepoDeliveries         = 64
)

// errDeliveryQueueFull is recorded for an event that was dropped because the
// delivery queue was full.
var errDeliveryQueueFull = errors.New("not sent: webhook delivery queue is full")

// maxPushJobEvents and maxPushJobTime bound one push's delivery, which sends
// every event of every ref, each to up to the hook limit of receivers that may
// each take the per-hook timeout. Events past either bound are recorded as
// failed deliveries rather than sent, so they can be redelivered.
const (
	maxPushJobEvents = 100
	maxPushJobTime   = 5 * time.Minute
)

// errPushJobBudget is recorded for a push event that was not sent because its
// delivery used up maxPushJobEvents or maxPushJobTime.
var errPushJobBudget = errors.New("not sent: push webhook delivery used up its share of the sender")

// errShuttingDown is recorded for an event that was not sent because the
// server was shutting down: it arrived after the delivery queue was closed, or
// was still queued when shutdown stopped waiting for it.
var errShuttingDown = errors.New("not sent: server was shutting down")

// shutdownRecordTimeout is how long shutdown, after it stops waiting for the
// queued deliveries, waits for the recorder to write the undelivered rows of
// those it abandoned. It bounds the time shutdown adds to its delivery wait.
const shutdownRecordTimeout = 10 * time.Second

// errOwnerDeliveriesFull is recorded for an event that was dropped because its
// repository's owner already had maxOwnerQueuedDeliveries events queued.
var errOwnerDeliveriesFull = errors.New("not sent: too many webhook deliveries pending for this repository's owner")

// errRepoDeliveriesFull is recorded for an event that was dropped because its
// repository already had maxRepoDeliveries events queued or running.
var errRepoDeliveriesFull = errors.New("not sent: too many webhook deliveries pending for this repository")

// deliverAfterChange sends ev to hooks in the background and never waits on
// receivers. The send is detached from the request's cancellation; each
// request is bounded by the webhook package's per-hook timeout.
//
// When every sender is busy, or the repository already uses its share of
// them, the event waits in a bounded queue. When the queue, or the
// repository's or its owner's share of it, is full, the event is dropped: it is logged and,
// if record is set, recorded as a failed delivery so it can be redelivered.
func (d *Backend) deliverAfterChange(ctx context.Context, hooks []models.Webhook, ev webhook.EventPayload, record bool) {
	if len(hooks) == 0 {
		return
	}
	bg := context.WithoutCancel(ctx)
	send := func() {
		if d.abandoned.Load() {
			// Shutdown gave up on the queue: record the event rather than
			// send it, so it can be redelivered.
			if record {
				d.recordDroppedEvent(bg, hooks, ev, errShuttingDown)
			}
			return
		}
		var err error
		if record {
			err = d.webhooks.Deliver(bg, hooks, ev)
		} else {
			err = d.webhooks.DeliverUnrecorded(bg, hooks, ev)
		}
		if err != nil {
			d.logEventNotDelivered(ev, err)
		}
	}

	var reason error
	var owner int64
	if o, ok := ev.(interface{ OwnerID() int64 }); ok {
		owner = o.OwnerID()
	}
	switch d.deliveries.enqueue(owner, ev.RepositoryID(), send) {
	case enqueueClosed:
		d.logger.Warn("webhook event skipped: server is shutting down", "event", ev.Event(), "repo_id", ev.RepositoryID())
		reason = errShuttingDown
	case enqueueFull:
		d.logger.Error("webhook event dropped: delivery queue is full", "event", ev.Event(), "repo_id", ev.RepositoryID(), "queued", maxQueuedDeliveries)
		reason = errDeliveryQueueFull
	case enqueueRepoFull:
		d.logger.Error("webhook event dropped: repository has too many pending deliveries", "event", ev.Event(), "repo_id", ev.RepositoryID(), "pending", maxRepoDeliveries)
		reason = errRepoDeliveriesFull
	case enqueueOwnerFull:
		d.logger.Error("webhook event dropped: owner has too many queued deliveries", "event", ev.Event(), "repo_id", ev.RepositoryID(), "owner_id", owner, "queued", maxOwnerQueuedDeliveries)
		reason = errOwnerDeliveriesFull
	}
	if reason != nil && record {
		d.recordDropped("webhook event", ev.RepositoryID(), func() {
			d.recordDroppedEvent(bg, hooks, ev, reason)
		})
	}
}

// recordDroppedEvent records ev as undelivered to hooks for reason, in at most
// maxRecordJobTime.
func (d *Backend) recordDroppedEvent(bg context.Context, hooks []models.Webhook, ev webhook.EventPayload, reason error) {
	ctx, cancel := context.WithTimeout(bg, maxRecordJobTime)
	defer cancel()
	if err := d.webhooks.RecordUndelivered(ctx, hooks, ev, reason); err != nil {
		d.logger.Error("dropped webhook event not recorded", "event", ev.Event(), "repo_id", ev.RepositoryID(), "err", err)
	}
}

// recordDropped runs job, which records dropped events, on the background
// recorder, so the caller, often a push, does not wait for the database
// writes: each recorded delivery costs a transaction to insert it and one to
// prune the old ones. If the recorder is already backed up, the job is not
// run and the drop is only logged; the queue was full to begin with, so
// recording must not become a second unbounded backlog.
func (d *Backend) recordDropped(what string, repoID int64, job func()) {
	if !d.recorder.submit(job) {
		d.logger.Error(what+" dropped and not recorded: too many recordings pending", "repo_id", repoID, "pending", maxPendingRecordings)
	}
}

// maxPendingRecordings bounds the recording jobs waiting for the recorder, and
// maxRecordJobTime the time one of them may take.
const (
	maxPendingRecordings = 256
	maxRecordJobTime     = afterChangeTimeout
)

// recorder runs the jobs that record dropped events, one at a time, in the
// order they were submitted, with at most maxPending waiting. Like
// deliveryQueue it counts them until they have run, so shutdown can wait.
type recorder struct {
	maxPending int
	logger     *log.Logger

	mu      sync.Mutex
	running bool
	queue   []func()
	count   int // queued plus running
	idle    chan struct{}
}

func newRecorder(maxPending int, logger *log.Logger) *recorder {
	return &recorder{maxPending: maxPending, logger: logger}
}

// submit queues job and reports false, without queueing it, if maxPending jobs
// are already waiting. It never blocks on a running job.
func (r *recorder) submit(job func()) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.count >= r.maxPending {
		return false
	}
	r.count++
	r.queue = append(r.queue, job)
	if !r.running {
		r.running = true
		go r.work()
	}
	return true
}

func (r *recorder) work() {
	for {
		r.mu.Lock()
		if len(r.queue) == 0 {
			r.running = false
			r.mu.Unlock()
			return
		}
		job := r.queue[0]
		r.queue[0] = nil
		r.queue = r.queue[1:]
		r.mu.Unlock()

		r.run(job)

		r.mu.Lock()
		r.count--
		if r.count == 0 && r.idle != nil {
			close(r.idle)
			r.idle = nil
		}
		r.mu.Unlock()
	}
}

// run runs one job, logging a panic in it instead of crashing the process.
func (r *recorder) run(job func()) {
	defer func() {
		if p := recover(); p != nil {
			r.logger.Error("recording dropped webhook events panicked", "panic", p, "stack", string(debug.Stack()))
		}
	}()
	job()
}

// pending returns how many jobs are queued or running and a channel that is
// closed once none are.
func (r *recorder) pending() (int, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	finished := make(chan struct{})
	if r.count == 0 {
		close(finished)
	} else if r.idle == nil {
		r.idle = finished
	} else {
		finished = r.idle
	}
	return r.count, finished
}

// enqueueResult is the outcome of deliveryQueue.enqueue.
type enqueueResult int

const (
	enqueued enqueueResult = iota
	enqueueFull
	enqueueRepoFull
	enqueueOwnerFull
	enqueueClosed
)

// deliveryQueue runs webhook deliveries on at most maxWorkers goroutines, with
// at most maxPending deliveries waiting. Each delivery belongs to a
// repository, and no repository has more than maxRepoRunning deliveries
// running or more than maxRepo queued plus running. Each repository also
// belongs to an owner, and the repositories of one owner together have no more
// than maxOwnerRunning deliveries running or maxOwnerQueued waiting; owner 0 is
// not limited. A queued
// delivery held back by its owner's cap leaves its worker free for others, and
// is taken when one of that owner's deliveries finishes. Queued deliveries are
// taken from the repositories in turn, so one repository's backlog does not
// hold back the others'. One repository's deliveries start in the order they
// were queued, so with maxRepoRunning at 1 they also finish in that order.
//
// It counts every delivery from enqueue until it has run, so shutdown can wait
// for them. Once closed, it refuses new ones, so a request still running
// during shutdown cannot add to a count that is already being waited on.
type deliveryQueue struct {
	maxWorkers      int
	maxPending      int
	maxRepoRunning  int
	maxOwnerRunning int
	maxOwnerQueued  int
	maxRepo         int
	logger          *log.Logger

	mu      sync.Mutex
	closed  bool
	workers int
	queued  int                       // waiting, over all repositories
	repos   map[int64]*repoDeliveries // repositories with deliveries queued or running
	owners  map[int64]int             // running deliveries per owner, without the unlimited owner 0
	ownerQ  map[int64]int             // queued deliveries per owner, likewise
	backlog []int64                   // repositories with queued deliveries, in turn order
	count   int                       // queued plus running
	idle    chan struct{}
}

// repoDeliveries is one repository's share of a deliveryQueue.
type repoDeliveries struct {
	owner   int64
	running int
	queued  []func()
}

func newDeliveryQueue(maxWorkers, maxPending int, logger *log.Logger) *deliveryQueue {
	return &deliveryQueue{
		maxWorkers:      maxWorkers,
		maxPending:      maxPending,
		maxRepoRunning:  maxRepoRunningDeliveries,
		maxOwnerRunning: maxOwnerRunningDeliveries,
		maxOwnerQueued:  maxOwnerQueuedDeliveries,
		maxRepo:         maxRepoDeliveries,
		logger:          logger,
		repos:           map[int64]*repoDeliveries{},
		owners:          map[int64]int{},
		ownerQ:          map[int64]int{},
	}
}

// ownerFree reports whether owner may run another delivery. The caller holds
// q.mu.
func (q *deliveryQueue) ownerFree(owner int64) bool {
	return owner == 0 || q.owners[owner] < q.maxOwnerRunning
}

// enqueue starts job for repository repoID, owned by owner, on a new goroutine if one is free,
// the repository has not used up its share of them and has nothing queued
// ahead of job, or queues it. It never blocks on a running job.
func (q *deliveryQueue) enqueue(owner, repoID int64, job func()) enqueueResult {
	q.mu.Lock()
	defer q.mu.Unlock()
	r := q.repos[repoID]
	if r == nil {
		r = &repoDeliveries{owner: owner}
	}
	switch {
	case q.closed:
		return enqueueClosed
	case r.running+len(r.queued) >= q.maxRepo:
		return enqueueRepoFull
	case q.workers < q.maxWorkers && r.running < q.maxRepoRunning && len(r.queued) == 0 && q.ownerFree(r.owner):
		q.workers++
		r.running++
		q.ownerStart(r.owner)
		go q.work(repoID, job)
	case r.owner != 0 && q.ownerQ[r.owner] >= q.maxOwnerQueued:
		return enqueueOwnerFull
	case q.queued < q.maxPending:
		if r.owner != 0 {
			q.ownerQ[r.owner]++
		}
		if len(r.queued) == 0 {
			q.backlog = append(q.backlog, repoID)
		}
		r.queued = append(r.queued, job)
		q.queued++
	default:
		return enqueueFull
	}
	q.repos[repoID] = r
	q.count++
	return enqueued
}

// work runs job for repository repoID, then queued jobs until none it may run
// are left.
func (q *deliveryQueue) work(repoID int64, job func()) {
	for {
		q.run(job)

		q.mu.Lock()
		r := q.repos[repoID]
		r.running--
		q.ownerStop(r.owner)
		if r.running == 0 && len(r.queued) == 0 {
			delete(q.repos, repoID)
		}
		q.count--
		if q.count == 0 && q.idle != nil {
			close(q.idle)
			q.idle = nil
		}
		var ok bool
		repoID, job, ok = q.next()
		if !ok {
			q.workers--
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
	}
}

// next takes the first queued job of the first repository in the backlog that
// is below its running cap, and moves that repository to the back of the
// backlog if it has more queued. It reports false when there is none. The
// caller holds q.mu.
//
// A repository skipped for being at its cap, or for its owner being at theirs,
// has a job running, and the worker that finishes it calls next again, so its
// queued jobs are not stranded.
func (q *deliveryQueue) next() (int64, func(), bool) {
	for i, repoID := range q.backlog {
		r := q.repos[repoID]
		if r.running >= q.maxRepoRunning || !q.ownerFree(r.owner) {
			continue
		}
		job := r.queued[0]
		r.queued[0] = nil
		r.queued = r.queued[1:]
		r.running++
		q.ownerStart(r.owner)
		q.queued--
		q.ownerDequeue(r.owner, 1)
		q.backlog = append(q.backlog[:i], q.backlog[i+1:]...)
		if len(r.queued) > 0 {
			q.backlog = append(q.backlog, repoID)
		}
		return repoID, job, true
	}
	return 0, nil, false
}

// ownerStart and ownerStop count a running delivery of owner. The caller holds
// q.mu.
func (q *deliveryQueue) ownerStart(owner int64) {
	if owner != 0 {
		q.owners[owner]++
	}
}

// ownerDequeue counts n queued deliveries of owner as no longer queued. The
// caller holds q.mu.
func (q *deliveryQueue) ownerDequeue(owner int64, n int) {
	if owner != 0 {
		if q.ownerQ[owner] -= n; q.ownerQ[owner] <= 0 {
			delete(q.ownerQ, owner)
		}
	}
}

func (q *deliveryQueue) ownerStop(owner int64) {
	if owner != 0 {
		if q.owners[owner]--; q.owners[owner] == 0 {
			delete(q.owners, owner)
		}
	}
}

// run runs one job. A panic in it is logged rather than allowed to crash the
// process, since no request handler is there to recover it.
func (q *deliveryQueue) run(job func()) {
	defer func() {
		if r := recover(); r != nil {
			q.logger.Error("webhook delivery panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	job()
}

// close refuses new deliveries. It returns how many are queued or running and
// a channel that is closed once they have all run.
func (q *deliveryQueue) close() (int, <-chan struct{}) {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	return q.pending()
}

// drain takes every queued delivery out of the queue and returns them, so a
// caller that has stopped waiting for the queue can still do something with
// them. The running ones are not touched. Each taken delivery counts as
// finished.
func (q *deliveryQueue) drain() []func() {
	q.mu.Lock()
	defer q.mu.Unlock()
	var jobs []func()
	for _, repoID := range q.backlog {
		r := q.repos[repoID]
		jobs = append(jobs, r.queued...)
		q.count -= len(r.queued)
		q.ownerDequeue(r.owner, len(r.queued))
		r.queued = nil
		if r.running == 0 {
			delete(q.repos, repoID)
		}
	}
	q.backlog = nil
	q.queued = 0
	if q.count == 0 && q.idle != nil {
		close(q.idle)
		q.idle = nil
	}
	return jobs
}

// pending returns how many deliveries are queued or running and a channel that
// is closed once none are.
func (q *deliveryQueue) pending() (int, <-chan struct{}) {
	q.mu.Lock()
	defer q.mu.Unlock()
	finished := make(chan struct{})
	if q.count == 0 {
		close(finished)
	} else if q.idle == nil {
		q.idle = finished
	} else {
		finished = q.idle
	}
	return q.count, finished
}

// StopDeliveries stops new webhook deliveries from starting, as
// WaitForDeliveries does, without waiting for the queued and running ones.
func (d *Backend) StopDeliveries() {
	d.deliveries.close()
}

// WaitForDeliveries stops new webhook deliveries from starting and waits for
// the queued and running ones to finish. It gives up when ctx is done and logs
// a warning, since the remaining deliveries are then abandoned. Call it after
// the servers have stopped accepting requests.
//
// When the wait ends because ctx's deadline passed, the deliveries still
// queued are not just dropped: each is recorded as an undelivered webhook
// delivery, so it can be redelivered, for up to shutdownRecordTimeout more.
// A ctx that was cancelled, as by a second signal, ends the wait at once and
// records nothing.
func (d *Backend) WaitForDeliveries(ctx context.Context) {
	pending, finished := d.deliveries.close()
	recording, recorded := d.recorder.pending()
	if pending == 0 && recording == 0 {
		return
	}
	d.logger.Info("waiting for webhook deliveries", "pending", pending, "recording", recording)
	for _, c := range []<-chan struct{}{finished, recorded} {
		select {
		case <-c:
		case <-ctx.Done():
			left, _ := d.deliveries.pending()
			recording, _ := d.recorder.pending()
			d.logger.Warn("shutting down with webhook deliveries still running", "pending", left, "recording", recording, "err", ctx.Err())
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				d.recordAbandoned()
			}
			return
		}
	}
}

// recordAbandoned records the deliveries still queued when shutdown stopped
// waiting for them. A job that starts from now on records instead of sending
// (see abandoned), and the queued ones are handed to the recorder, which runs
// them as it does the drops of a full queue. It waits for the recorder for at
// most shutdownRecordTimeout.
func (d *Backend) recordAbandoned() {
	d.abandoned.Store(true)
	jobs := d.deliveries.drain()
	lost := 0
	for _, job := range jobs {
		if !d.recorder.submit(job) {
			lost++
		}
	}
	if len(jobs) == 0 {
		return
	}
	if lost > 0 {
		d.logger.Error("abandoned webhook deliveries dropped and not recorded: too many recordings pending", "count", lost, "pending", maxPendingRecordings)
	}
	_, recorded := d.recorder.pending()
	select {
	case <-recorded:
	case <-time.After(shutdownRecordTimeout):
		d.logger.Error("abandoned webhook deliveries not all recorded: out of time", "abandoned", len(jobs))
	}
}

func (d *Backend) logEventNotDelivered(ev webhook.EventPayload, err error) {
	d.logger.Error("webhook event not delivered", "event", ev.Event(), "repo_id", ev.RepositoryID(), "err", err)
}
