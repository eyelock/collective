// schedule.go — booking → notification projection (ADR-0162 S1, riding the
// ADR-0122 one-model). The gateway writes schedule_events in the same tx as
// the booking write (recipient computed there — only the handler knows the
// counterparty); this drains them into notifications + channel deliveries,
// mirroring projectDiscussionsOnce.
package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// scheduleConsumerName is the separate checkpoint for the schedule feed.
const scheduleConsumerName = "notifier-schedule"

// scheduleNotificationType maps a schedule_events.event_type to its
// notification_type. Pure function so the vocabulary is testable.
// Unknown types map to "" (skip) — the projection must not crash on a feed
// row written by a newer gateway.
func scheduleNotificationType(eventType string) string {
	switch eventType {
	case "hold":
		// The hold awaiting confirmation — the bookee's inbox item (ADR-0122);
		// the preview carries the booking's purpose markdown.
		return "booking_hold"
	case "confirmed":
		return "booking_confirmed"
	case "declined":
		return "booking_declined"
	case "cancelled":
		return "booking_cancelled"
	case "escalated":
		// The requester demanded a human (ADR-0162 §2 S5) — the bookee's
		// attention is exactly what the fail-open invariant needs to surface.
		return "booking_escalated"
	}
	return ""
}

type scheduleFeedRow struct {
	collectiveID string
	bookingID    string
	eventType    string
	recipient    string
	preview      string
	recordedAt   time.Time
}

// projectScheduleOnce drains schedule_events since the schedule checkpoint,
// fanning each out to a notification + channel deliveries. Watermark advances
// only to the greatest recorded_at actually SELECTed (the cross-snapshot-drop
// rule projectOnce documents).
func projectScheduleOnce(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool) (int, error) {
	var since time.Time
	if err := pool.QueryRow(ctx, `SELECT last_recorded_at FROM notifier_checkpoint WHERE consumer = $1`, scheduleConsumerName).Scan(&since); err != nil {
		return 0, err
	}

	rows, err := pool.Query(ctx, `
		SELECT collective_id::text, booking_id::text, event_type, recipient_partner_id::text, preview, recorded_at
		FROM schedule_events
		WHERE recorded_at > $1
		ORDER BY recorded_at
		LIMIT 500
	`, since)
	if err != nil {
		return 0, err
	}
	var batch []scheduleFeedRow
	for rows.Next() {
		var r scheduleFeedRow
		if err := rows.Scan(&r.collectiveID, &r.bookingID, &r.eventType, &r.recipient, &r.preview, &r.recordedAt); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, r)
	}
	rows.Close()

	if len(batch) == listTruncationLimit {
		logger.Warn("schedule event batch truncated at LIMIT cap",
			"since", since, "limit", listTruncationLimit)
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
	var maxRecordedAt time.Time
	for _, r := range batch {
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

	if _, err := tx.Exec(ctx, `UPDATE notifier_checkpoint SET last_recorded_at = $1, updated_at = now() WHERE consumer = $2`, maxRecordedAt, scheduleConsumerName); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return emitted, nil
}
