// projectDiscussionsOnce — Postgres-backed discussion projection (ADR-0030).
// Pure helpers (deriveDiscussionNotifications) live in discussions.go.
package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type discussionFeedRow struct {
	collectiveID string
	discussionID string
	forumID      string
	preview      string
	recipients   []byte
	recordedAt   time.Time
}

// projectDiscussionsOnce drains discussion_message_events since the discussion
// checkpoint, fanning each out to per-recipient notifications + channel
// deliveries. Mirrors projectOnce's checkpoint-advances-even-when-empty rule.
func projectDiscussionsOnce(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool) (int, error) {
	var since time.Time
	if err := pool.QueryRow(ctx, `SELECT last_recorded_at FROM notifier_checkpoint WHERE consumer = $1`, discussionConsumerName).Scan(&since); err != nil {
		return 0, err
	}

	// forum_id comes from a join to discussions — discussion_message_events
	// itself doesn't carry it — so the per-forum notification pref (#365) can
	// be checked per row below without a second round trip.
	rows, err := pool.Query(ctx, `
		SELECT dme.collective_id::text, dme.discussion_id::text, d.forum_id::text, dme.preview, dme.recipients, dme.recorded_at
		FROM discussion_message_events dme
		JOIN discussions d ON d.id = dme.discussion_id
		WHERE dme.recorded_at > $1
		ORDER BY dme.recorded_at
		LIMIT 500
	`, since)
	if err != nil {
		return 0, err
	}
	var batch []discussionFeedRow
	for rows.Next() {
		var r discussionFeedRow
		if err := rows.Scan(&r.collectiveID, &r.discussionID, &r.forumID, &r.preview, &r.recipients, &r.recordedAt); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, r)
	}
	rows.Close()

	if len(batch) == listTruncationLimit {
		logger.Warn("discussion event batch truncated at LIMIT cap",
			"since", since, "limit", listTruncationLimit)
	}

	var maxRecordedAt time.Time
	if err := pool.QueryRow(ctx, `SELECT COALESCE(MAX(recorded_at), $1) FROM discussion_message_events`, since).Scan(&maxRecordedAt); err != nil {
		return 0, err
	}
	if len(batch) == 0 {
		_, _ = pool.Exec(ctx, `UPDATE notifier_checkpoint SET last_recorded_at = $1, updated_at = now() WHERE consumer = $2`, maxRecordedAt, discussionConsumerName)
		return 0, nil
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	emitted := 0
	for _, r := range batch {
		for _, n := range deriveDiscussionNotifications(r.recipients, r.discussionID, r.preview) {
			// ADR-0059: a recipient who muted this thread gets neither a
			// notification row nor (via the RowsAffected gate below) a channel
			// delivery. The NOT EXISTS makes the suppression atomic with insert.
			//
			// #365 (ADR-0080): a recipient who turned off forum.{forumID}.notifications
			// is suppressed the same way — opt-out, so an absent/non-false row
			// (unset, or any other value) still notifies.
			prefKey := "forum." + r.forumID + ".notifications"
			fresh := false
			stored, err := storeRecord(ctx, logger, tx, n, func(tx pgx.Tx) error {
				ct, err := tx.Exec(ctx, `
				INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
				SELECT $1, 'partner', $2, $3, $4, $5
				WHERE NOT EXISTS (
					SELECT 1 FROM muted_discussions mu
					WHERE mu.partner_id = $2 AND mu.discussion_id = $4
				)
				AND NOT EXISTS (
					SELECT 1 FROM partner_preferences pp
					WHERE pp.partner_id = $2 AND pp.key = $6 AND pp.value = 'false'::jsonb
				)
				ON CONFLICT (recipient_kind, recipient_id, notification_type, subject_id) DO NOTHING
			`, r.collectiveID, n.RecipientPartner, n.Type, n.SubjectID, n.Preview, prefKey)
				if err != nil || ct.RowsAffected() == 0 {
					return err
				}
				fresh = true
				return fanOutChannelDeliveries(ctx, tx, r.collectiveID, "partner", n.RecipientPartner, n.Type, n.SubjectID)
			})
			if err != nil {
				return 0, err
			}
			if stored && fresh {
				emitted++
			}
		}
		if r.recordedAt.After(maxRecordedAt) {
			maxRecordedAt = r.recordedAt
		}
	}

	if _, err := tx.Exec(ctx, `UPDATE notifier_checkpoint SET last_recorded_at = $1, updated_at = now() WHERE consumer = $2`, maxRecordedAt, discussionConsumerName); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return emitted, nil
}
