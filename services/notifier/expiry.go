// expiry.go — review/consultancy expiry + SLA breach sweeps.
package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// expireStaleThreads flips open review threads to 'expired' after
// expiryInterval of inactivity. Silent — no notification (per C3 design).
func expireStaleThreads(ctx context.Context, pool *pgxpool.Pool, expiryInterval time.Duration) (int64, error) {
	tag, err := pool.Exec(ctx, `
		UPDATE review_threads
		SET status = 'expired'
		WHERE status = 'open'
		  AND last_activity_at < now() - $1::interval
	`, expiryInterval.String())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// expireStaleProposals flips 'proposed' consultancy engagements to 'expired'
// after proposalExpiry of inactivity (ADR-0044 §4).
func expireStaleProposals(ctx context.Context, pool *pgxpool.Pool, proposalExpiry time.Duration) (int64, error) {
	tag, err := pool.Exec(ctx, `
		UPDATE consultancy_engagements
		SET status = 'expired'
		WHERE status = 'proposed'
		  AND last_activity_at < now() - $1::interval
	`, proposalExpiry.String())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// detectSLABreaches records a consultancy_sla_breaches row + notifies both
// parties for each accepted engagement whose per-turn response deadline has
// lapsed (ADR-0052).
func detectSLABreaches(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	rows, err := pool.Query(ctx, `
		SELECT e.id::text, e.collective_id::text, e.provider_partner::text, e.client_partner::text,
		       e.topic, e.last_activity_at + e.sla_response_window,
		       (SELECT t.author_partner::text FROM consultancy_turns t
		          WHERE t.engagement_id = e.id ORDER BY t.posted_at DESC LIMIT 1)
		FROM consultancy_engagements e
		WHERE e.status = 'accepted'
		  AND e.sla_response_window IS NOT NULL
		  AND e.last_activity_at + e.sla_response_window < now()
	`)
	if err != nil {
		return 0, err
	}
	type cand struct {
		id, collectiveID, provider, client, topic string
		dueAt                                     time.Time
		lastAuthor                                *string
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.collectiveID, &c.provider, &c.client, &c.topic, &c.dueAt, &c.lastAuthor); err != nil {
			rows.Close()
			return 0, err
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	emitted := 0
	for _, c := range cands {
		owing, waiting := slaBreachParties(c.provider, c.client, c.lastAuthor)
		if err := recordBreach(ctx, pool, c.id, c.collectiveID, owing, waiting, c.topic, c.dueAt); err != nil {
			return emitted, err
		}
		emitted++
	}
	return emitted, nil
}

// recordBreach inserts one breach row (idempotent on engagement_id+due_at)
// and, only when the row is new, writes the two notifications + channel
// fan-out in one transaction.
func recordBreach(ctx context.Context, pool *pgxpool.Pool, engagementID, collectiveID, owing, waiting, topic string, dueAt time.Time) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var breachID string
	err = tx.QueryRow(ctx, `
		INSERT INTO consultancy_sla_breaches (collective_id, engagement_id, owing_partner, waiting_partner, due_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (engagement_id, due_at) DO NOTHING
		RETURNING id::text
	`, collectiveID, engagementID, owing, waiting, dueAt).Scan(&breachID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // already recorded for this overdue period
	}
	if err != nil {
		return err
	}

	notes := []struct{ recipient, ntype, preview string }{
		{owing, "consultancy_sla_overdue", "you're overdue responding on \"" + topic + "\""},
		{waiting, "consultancy_sla_breached", "the agreed response window was missed on \"" + topic + "\""},
	}
	for _, n := range notes {
		if _, err := tx.Exec(ctx, `
			INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
			VALUES ($1, 'partner', $2, $3, $4, $5)
			ON CONFLICT (recipient_kind, recipient_id, notification_type, subject_id) DO NOTHING
		`, collectiveID, n.recipient, n.ntype, breachID, n.preview); err != nil {
			return err
		}
		if err := fanOutChannelDeliveries(ctx, tx, collectiveID, "partner", n.recipient, n.ntype, breachID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
