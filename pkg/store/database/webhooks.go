package database

import (
	"context"
	"strings"

	"github.com/charmbracelet/soft-serve/pkg/db"
	"github.com/charmbracelet/soft-serve/pkg/db/models"
	"github.com/google/uuid"
)

// The queries compare a webhook ID with CAST(? AS BIGINT), not with ?. The
// SSH webhook commands take the ID from the user, and webhooks.id is a
// 32-bit SERIAL on Postgres, which types a bare parameter after the column
// and refuses a value past 2^31-1 as out of range. As BIGINT it compares
// like any other number, so such an ID names no webhook, as on SQLite.

// CreateWebhook implements store.Store.
func (*Store) CreateWebhook(ctx context.Context, h db.Handler, w models.Webhook) (int64, error) {
	var id int64
	query := h.Rebind(`INSERT INTO webhooks (repo_id, url, secret, content_type, active, updated_at)
			VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP) RETURNING id;`)
	err := h.GetContext(ctx, &id, query, w.RepoID, w.URL, w.Secret, w.ContentType, w.Active)
	if err != nil {
		return 0, err
	}

	return id, nil
}

// CreateWebhookDelivery implements store.Store.
//
// A send that was in flight when its webhook was deleted fails the insert on
// its foreign key, with an error that matches db.ErrForeignKey; the caller
// decides whether that is a failure (see the webhook package, for which it
// is not).
func (*Store) CreateWebhookDelivery(ctx context.Context, h db.Handler, d models.WebhookDelivery) error {
	query := h.Rebind(`INSERT INTO webhook_deliveries (id, webhook_id, event, request_url, request_method, request_error, request_headers, request_body, response_status, response_headers, response_body)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);`)
	_, err := h.ExecContext(ctx, query, d.ID, d.WebhookID, d.Event, d.RequestURL, d.RequestMethod, d.RequestError,
		d.RequestHeaders, d.RequestBody, d.ResponseStatus, d.ResponseHeaders, d.ResponseBody)
	return err
}

// CreateWebhookEvents implements store.Store.
func (*Store) CreateWebhookEvents(ctx context.Context, h db.Handler, webhookID int64, events []int) error {
	query := h.Rebind(`INSERT INTO webhook_events (webhook_id, event)
			VALUES (?, ?);`)
	for _, event := range events {
		_, err := h.ExecContext(ctx, query, webhookID, event)
		if err != nil {
			return err
		}
	}
	return nil
}

// DeleteWebhookForRepoByID implements store.Store.
func (*Store) DeleteWebhookForRepoByID(ctx context.Context, h db.Handler, repoID int64, id int64) error {
	query := h.Rebind(`DELETE FROM webhooks WHERE repo_id = ? AND id = CAST(? AS BIGINT);`)
	return affected(h.ExecContext(ctx, query, repoID, id))
}

// PruneWebhookDeliveries implements store.Store.
//
// Deliveries are ordered by seq, which increases with every delivery
// recorded. The subquery finds the seq of the newest delivery past the keep
// most recent, and everything up to it is deleted. Both steps walk the
// (webhook_id, seq) index, so the cost depends on keep and on the rows
// deleted, not on the size of the table. With keep or fewer deliveries the
// subquery is NULL and nothing is deleted. The same statement works on SQLite
// and Postgres.
func (*Store) PruneWebhookDeliveries(ctx context.Context, h db.Handler, webhookID int64, keep int) error {
	if keep < 0 {
		keep = 0
	}
	_, err := h.ExecContext(ctx, h.Rebind(pruneWebhookDeliveriesQuery), webhookID, webhookID, keep)
	return err
}

// pruneWebhookDeliveriesQuery takes the webhook ID twice and then keep.
const pruneWebhookDeliveriesQuery = `DELETE FROM webhook_deliveries
	WHERE webhook_id = CAST(? AS BIGINT)
	AND seq <= (
		SELECT seq FROM webhook_deliveries
		WHERE webhook_id = CAST(? AS BIGINT)
		ORDER BY seq DESC
		LIMIT 1 OFFSET ?
	);`

// DeleteWebhookEventsByID implements store.Store.
// Only events of webhookID are deleted, so a stray ID can never remove another
// webhook's subscription.
func (*Store) DeleteWebhookEventsByID(ctx context.Context, h db.Handler, webhookID int64, ids []int64) error {
	// sqlx rejects an empty IN clause, and there is nothing to delete.
	// Updating a webhook without changing its events reaches here with no IDs.
	if len(ids) == 0 {
		return nil
	}

	args := make([]any, 0, len(ids)+1)
	args = append(args, webhookID)
	for _, id := range ids {
		args = append(args, id)
	}
	query := h.Rebind(`DELETE FROM webhook_events WHERE webhook_id = CAST(? AS BIGINT) AND id IN (` + bigintPlaceholders(len(ids)) + `);`)
	_, err := h.ExecContext(ctx, query, args...)
	return err
}

// GetWebhookByID implements store.Store.
func (*Store) GetWebhookByID(ctx context.Context, h db.Handler, repoID int64, id int64) (models.Webhook, error) {
	query := h.Rebind(`SELECT ` + webhookColumns + ` FROM webhooks WHERE repo_id = ? AND id = CAST(? AS BIGINT);`)
	var wh models.Webhook
	err := h.GetContext(ctx, &wh, query, repoID, id)
	return wh, err
}

// maxListedWebhookDeliveries is how many deliveries the delivery listing
// return: the most recent ones of the webhook. Recording a delivery keeps this
// many per webhook (maxDeliveries in pkg/webhook), so normally nothing is left
// out; the limit bounds a listing when pruning has fallen behind.
const maxListedWebhookDeliveries = 100

// GetWebhookDeliveryByID implements store.Store.
func (*Store) GetWebhookDeliveryByID(ctx context.Context, h db.Handler, webhookID int64, id uuid.UUID) (models.WebhookDelivery, error) {
	query := h.Rebind(`SELECT ` + webhookDeliveryColumns + ` FROM webhook_deliveries WHERE webhook_id = CAST(? AS BIGINT) AND id = ?;`)
	var whd models.WebhookDelivery
	err := h.GetContext(ctx, &whd, query, webhookID, id)
	return whd, err
}

// GetWebhookEventsByWebhookID implements store.Store.
func (*Store) GetWebhookEventsByWebhookID(ctx context.Context, h db.Handler, webhookID int64) ([]models.WebhookEvent, error) {
	query := h.Rebind(`SELECT ` + webhookEventColumns + ` FROM webhook_events WHERE webhook_id = CAST(? AS BIGINT) ORDER BY id;`)
	var whes []models.WebhookEvent
	err := h.SelectContext(ctx, &whes, query, webhookID)
	return whes, err
}

// GetWebhookEventsByRepoID implements store.Store.
func (*Store) GetWebhookEventsByRepoID(ctx context.Context, h db.Handler, repoID int64) ([]models.WebhookEvent, error) {
	query := h.Rebind(`SELECT ` + webhookEventColumnsQualified + `
			FROM webhook_events
			INNER JOIN webhooks ON webhooks.id = webhook_events.webhook_id
			WHERE webhooks.repo_id = ?
			ORDER BY webhook_events.id;`)
	var whes []models.WebhookEvent
	err := h.SelectContext(ctx, &whes, query, repoID)
	return whes, err
}

// GetWebhookSubscriptionsByRepoIDWhereEvent implements store.Store. Like
// GetWebhooksByRepoIDWhereEvent it leaves out inactive webhooks.
func (*Store) GetWebhookSubscriptionsByRepoIDWhereEvent(ctx context.Context, h db.Handler, repoID int64, events []int) ([]models.WebhookSubscription, error) {
	if len(events) == 0 {
		return nil, nil
	}

	args := []any{repoID, true}
	for _, e := range events {
		args = append(args, e)
	}
	query := h.Rebind(`SELECT ` + webhookColumnsQualified + `, webhook_events.event AS event
			FROM webhooks
			INNER JOIN webhook_events ON webhook_events.webhook_id = webhooks.id
			WHERE webhooks.repo_id = ? AND webhooks.active = ? AND webhook_events.event IN (` + placeholders(len(events)) + `)
			ORDER BY webhooks.id, webhook_events.event;`)
	var subs []models.WebhookSubscription
	err := h.SelectContext(ctx, &subs, query, args...)
	return subs, err
}

// GetWebhooksByRepoID implements store.Store.
func (*Store) GetWebhooksByRepoID(ctx context.Context, h db.Handler, repoID int64) ([]models.Webhook, error) {
	query := h.Rebind(`SELECT ` + webhookColumns + ` FROM webhooks WHERE repo_id = ? ORDER BY id;`)
	var whs []models.Webhook
	err := h.SelectContext(ctx, &whs, query, repoID)
	return whs, err
}

// LockAndCountWebhooks implements store.Store.
//
// Postgres runs transactions in READ COMMITTED, where two transactions can
// each insert a webhook and count without seeing the other's. Locking the
// repository row before the COUNT makes the second wait until the first
// commits; its COUNT then runs with a fresh snapshot and sees the first one's
// webhook. FOR NO KEY UPDATE conflicts only with itself and FOR UPDATE, so
// unlike FOR UPDATE it does not block the key-share locks that inserts into
// tables referencing the repository take, including the caller's own insert
// in another transaction.
//
// SQLite has no row locks and needs none here: a write transaction holds the
// database's write lock until it ends, from BEGIN IMMEDIATE (see db.Open) or
// from its first write, so callers that insert before they count take turns.
func (*Store) LockAndCountWebhooks(ctx context.Context, h db.Handler, repoID int64) (int, error) {
	if h.DriverName() == "postgres" {
		if _, err := h.ExecContext(ctx, `SELECT 1 FROM repos WHERE id = $1 FOR NO KEY UPDATE;`, repoID); err != nil {
			return 0, err
		}
	}
	var n int
	err := h.GetContext(ctx, &n, h.Rebind(`SELECT COUNT(*) FROM webhooks WHERE repo_id = ?;`), repoID)
	return n, err
}

// GetWebhooksByRepoIDWhereEvent implements store.Store. Only active
// webhooks are returned, since this is what events are sent to; use
// GetWebhooksByRepoID to list every webhook.
func (*Store) GetWebhooksByRepoIDWhereEvent(ctx context.Context, h db.Handler, repoID int64, events []int) ([]models.Webhook, error) {
	if len(events) == 0 {
		return nil, nil
	}

	args := []any{repoID, true}
	for _, e := range events {
		args = append(args, e)
	}
	// EXISTS rather than a join, so a webhook subscribed to several of the
	// events is returned once.
	query := h.Rebind(`SELECT ` + webhookColumnsQualified + `
			FROM webhooks
			WHERE webhooks.repo_id = ? AND webhooks.active = ? AND EXISTS (
				SELECT 1 FROM webhook_events
				WHERE webhook_events.webhook_id = webhooks.id
				AND webhook_events.event IN (` + placeholders(len(events)) + `)
			)
			ORDER BY webhooks.id;`)
	var whs []models.Webhook
	err := h.SelectContext(ctx, &whs, query, args...)
	return whs, err
}

// GetActiveWebhookByIDWhereEvent implements store.Store.
func (*Store) GetActiveWebhookByIDWhereEvent(ctx context.Context, h db.Handler, repoID int64, id int64, event int) (models.Webhook, error) {
	query := h.Rebind(`SELECT ` + webhookColumnsQualified + `
			FROM webhooks
			INNER JOIN webhook_events ON webhooks.id = webhook_events.webhook_id
			WHERE webhooks.repo_id = ? AND webhooks.id = CAST(? AS BIGINT) AND webhooks.active = ? AND webhook_events.event = ?;`)
	var wh models.Webhook
	err := h.GetContext(ctx, &wh, query, repoID, id, true, event)
	return wh, err
}

// ListWebhookDeliveriesByWebhookID implements store.Store.
// Deliveries are returned oldest first, in the order they were recorded,
// limited to the most recent maxListedWebhookDeliveries.
func (*Store) ListWebhookDeliveriesByWebhookID(ctx context.Context, h db.Handler, webhookID int64) ([]models.WebhookDelivery, error) {
	query := h.Rebind(`SELECT id, response_status, event, created_at, seq FROM (
		SELECT id, response_status, event, created_at, seq FROM webhook_deliveries WHERE webhook_id = CAST(? AS BIGINT) ORDER BY seq DESC LIMIT ?
	) AS d ORDER BY seq;`)
	var whds []models.WebhookDelivery
	err := h.SelectContext(ctx, &whds, query, webhookID, maxListedWebhookDeliveries)
	return whds, err
}

// UpdateWebhookByID implements store.Store.
func (*Store) UpdateWebhookByID(ctx context.Context, h db.Handler, w models.Webhook) error {
	query := h.Rebind(`UPDATE webhooks SET url = ?, secret = ?, content_type = ?, active = ?, updated_at = CURRENT_TIMESTAMP WHERE repo_id = ? AND id = CAST(? AS BIGINT);`)
	return affected(h.ExecContext(ctx, query, w.URL, w.Secret, w.ContentType, w.Active, w.RepoID, w.ID))
}

// bigintPlaceholders is placeholders with each one cast to BIGINT, for IDs
// compared with a SERIAL column (see the note at the top).
func bigintPlaceholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("CAST(? AS BIGINT),", n), ",")
}

// placeholders returns n comma-separated "?" placeholders for an IN clause.
// The callers never pass n == 0; they return early for an empty list.
func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
