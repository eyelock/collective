// projectScheduleOnce — Postgres-backed booking → notification projection
// (ADR-0162 S1). The event vocabulary is in schedule.go.
package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type scheduleFeedRow struct {
	id           string
	collectiveID string
	bookingID    string
	eventType    string
	recipient    string
	preview      string
	recordedAt   time.Time
}

// projectScheduleOnce fans out the schedule_events not yet handled, each to a
// notification + channel deliveries, and marks them in the same transaction.
//
// It selects by mark, not by time (ADR-0137): the gateway writes this feed in
// concurrent booking transactions, so a row can become visible after rows with a
// later recorded_at have been read.
func projectScheduleOnce(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool) (int, error) {
	rows, err := pool.Query(ctx, `
		SELECT id::text, collective_id::text, booking_id::text, event_type, recipient_partner_id::text, preview, recorded_at
		FROM schedule_events
		WHERE notified_at IS NULL
		ORDER BY recorded_at
		LIMIT 500
	`)
	if err != nil {
		return 0, err
	}
	var batch []scheduleFeedRow
	for rows.Next() {
		var r scheduleFeedRow
		if err := rows.Scan(&r.id, &r.collectiveID, &r.bookingID, &r.eventType, &r.recipient, &r.preview, &r.recordedAt); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	if len(batch) == listTruncationLimit {
		logger.Warn("schedule event batch truncated at LIMIT cap", "limit", listTruncationLimit)
	}
	if len(batch) == 0 {
		return 0, nil
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	emitted := 0
	ids := make([]string, 0, len(batch))
	var maxRecordedAt time.Time
	for _, r := range batch {
		ids = append(ids, r.id)
		if r.recordedAt.After(maxRecordedAt) {
			maxRecordedAt = r.recordedAt
		}
		ntype := scheduleNotificationType(r.eventType)
		if ntype == "" {
			continue
		}
		n := derivedNotification{RecipientPartner: r.recipient, Type: ntype, SubjectID: r.bookingID, Preview: r.preview}
		fresh := false
		stored, err := storeRecord(ctx, logger, tx, n, func(tx pgx.Tx) error {
			ct, err := tx.Exec(ctx, `
			INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
			VALUES ($1, 'partner', $2, $3, $4, $5)
			ON CONFLICT (recipient_kind, recipient_id, notification_type, subject_id) DO NOTHING
		`, r.collectiveID, r.recipient, ntype, r.bookingID, r.preview)
			if err != nil || ct.RowsAffected() == 0 {
				return err
			}
			fresh = true
			return fanOutChannelDeliveries(ctx, tx, r.collectiveID, "partner", r.recipient, ntype, r.bookingID)
		})
		if err != nil {
			return 0, err
		}
		if stored && fresh {
			emitted++
		}
	}

	// Only the rows read above are marked, never a time range.
	if _, err := tx.Exec(ctx, `UPDATE schedule_events SET notified_at = now() WHERE id = ANY($1::uuid[])`, ids); err != nil {
		return 0, err
	}
	// The checkpoint no longer selects anything. It stays as the progress mark an
	// operator reads, and where a rollback to the watermark reader resumes.
	if _, err := tx.Exec(ctx, `UPDATE notifier_checkpoint SET last_recorded_at = GREATEST(last_recorded_at, $1), updated_at = now() WHERE consumer = $2`, maxRecordedAt, scheduleConsumerName); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return emitted, nil
}
