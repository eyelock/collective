// Package notifications is the question/review-lifecycle notifications
// surface (ADR-0030, FR30). Extracted from the gateway's *server (ADR-0176
// Tier 1).
package notifications

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// View is the shape returned by /v1/notifications.
type View struct {
	ID               string  `json:"id"`
	RecipientPartner string  `json:"recipient_partner"`
	Type             string  `json:"notification_type"`
	SubjectID        *string `json:"subject_id,omitempty"`
	Preview          *string `json:"preview,omitempty"`
	CreatedAt        string  `json:"created_at"`
	SeenAt           *string `json:"seen_at,omitempty"`
	// Title and ActorName are read-side joins onto the subject's own source row
	// (review_threads/consultancy_engagements/discussions and their turn/message
	// tables) — no new columns on notifications itself, no writer changes. Both
	// are nil when the notification's type has no titled source to join against
	// (e.g. question_received) or the source row was deleted since.
	Title        *string `json:"title,omitempty"`
	ActorName    *string `json:"actor_name,omitempty"`
	ActorIsAgent bool    `json:"actor_is_agent,omitempty"`
}

// Store is the data-access seam for the notifications surface. Handlers
// depend on this interface, not on *pgxpool.Pool, so their identity/scoping
// branches can be unit-tested with a fake. PgxStore is the production
// implementation; the SQL is moved verbatim from the inline handler queries,
// so behaviour is unchanged and the existing E2E remains the safety net.
type Store interface {
	// ListNotifications returns the caller's notifications, newest first. When
	// includeSeen is false only unseen rows are returned. limit/offset enable
	// cursor-free pagination; limit is capped at 100 by callers.
	ListNotifications(ctx context.Context, collectiveID, partnerID string, includeSeen bool, limit, offset int) ([]View, error)
	// MarkSeen marks one notification seen for the recipient; returns rows
	// affected (0 = not found / not theirs / already seen).
	MarkSeen(ctx context.Context, collectiveID, id, partnerID string) (int64, error)
	// MarkAllSeen marks every unseen notification for the caller seen; returns
	// the number of rows updated.
	MarkAllSeen(ctx context.Context, collectiveID, partnerID string) (int64, error)
	// MarkSeenBySubject marks the recipient's unseen notifications for one
	// subject as seen — opening the thread IS seeing them. Returns rows updated
	// (0 = nothing unseen for that subject; not an error).
	MarkSeenBySubject(ctx context.Context, collectiveID, subjectID, partnerID string) (int64, error)
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

// listNotificationsSQL joins each notification onto its own subject's source
// row to surface a human title and the responsible actor, without adding any
// column to notifications or touching a single writer:
//
//   - title reads review_threads.topic / consultancy_engagements.topic /
//     discussions.topic straight off the row subject_id already points at.
//   - actor reads the natural "who did this" column for propose/open/resolve
//     types (provider_partner, asker_partner, resolved_by, client_partner), or
//     — for the three turn/message types, where the notification's subject is
//     the thread/engagement/discussion rather than the specific post — the
//     LATERAL joins pull the latest child row's author. discussion_messages'
//     author is XOR'd between a partner and an agent (ADR-0051), so actor_name
//     resolves through whichever of partners/agents actually matches.
//   - a booking has no topic: its title is the first line of its purpose, and
//     its actor is the other party to it (the recipient is never the sender).
//   - the two notices about linked handles have no subject row, so their title
//     is fixed here.
//
// Every join is gated on notification_type so only the relevant source table
// contributes a non-NULL row; a type with no titled source (question_received,
// interaction_pending_approval, …) just leaves title/actor NULL.
const listNotificationsSQL = `
	SELECT
		n.id::text, n.recipient_id::text, n.notification_type, n.subject_id::text,
		n.preview, n.created_at, n.seen_at,
		COALESCE(rt.topic, ce.topic, d.topic, left(split_part(bk.purpose, E'\n', 1), 80),
			CASE n.notification_type
				WHEN 'external_identity_unproven' THEN 'Prove your linked handles'
				WHEN 'external_identity_ended' THEN 'A handle must be proven again'
			END),
		COALESCE(p.display_name, ag.name),
		(ag.id IS NOT NULL)
	FROM notifications n
	LEFT JOIN review_threads rt
		ON n.notification_type IN ('review_opened', 'review_turn', 'review_resolved')
		AND rt.id = n.subject_id
	LEFT JOIN consultancy_engagements ce
		ON n.notification_type IN ('consultancy_proposed', 'consultancy_turn', 'consultancy_resolved', 'consultancy_accepted', 'consultancy_declined')
		AND ce.id = n.subject_id
	LEFT JOIN discussions d
		ON n.notification_type IN ('discussion_message', 'discussion_mention')
		AND d.id = n.subject_id
	LEFT JOIN bookings bk
		ON n.notification_type IN ('booking_hold', 'booking_confirmed', 'booking_declined', 'booking_cancelled', 'booking_escalated')
		AND bk.id = n.subject_id AND bk.collective_id = n.collective_id
	LEFT JOIN LATERAL (
		SELECT author_partner FROM review_turns
		WHERE thread_id = rt.id ORDER BY posted_at DESC LIMIT 1
	) rlt ON n.notification_type = 'review_turn'
	LEFT JOIN LATERAL (
		SELECT author_partner FROM consultancy_turns
		WHERE engagement_id = ce.id ORDER BY posted_at DESC LIMIT 1
	) clt ON n.notification_type = 'consultancy_turn'
	LEFT JOIN LATERAL (
		SELECT author_partner, author_agent FROM discussion_messages
		WHERE discussion_id = d.id ORDER BY posted_at DESC LIMIT 1
	) dlt ON n.notification_type IN ('discussion_message', 'discussion_mention')
	LEFT JOIN partners p ON p.id = CASE n.notification_type
		WHEN 'review_opened' THEN rt.asker_partner
		WHEN 'review_resolved' THEN rt.resolved_by
		WHEN 'review_turn' THEN rlt.author_partner
		WHEN 'consultancy_proposed' THEN ce.provider_partner
		WHEN 'consultancy_resolved' THEN ce.resolved_by
		WHEN 'consultancy_accepted' THEN ce.client_partner
		WHEN 'consultancy_declined' THEN ce.client_partner
		WHEN 'consultancy_turn' THEN clt.author_partner
		WHEN 'discussion_message' THEN dlt.author_partner
		WHEN 'discussion_mention' THEN dlt.author_partner
		ELSE CASE WHEN n.recipient_id = bk.booker_partner_id THEN bk.bookee_partner_id ELSE bk.booker_partner_id END
	END
	LEFT JOIN agents ag ON ag.id = dlt.author_agent
	WHERE n.collective_id = $1 AND n.recipient_kind = 'partner' AND n.recipient_id = $2`

func (s PgxStore) ListNotifications(ctx context.Context, collectiveID, partnerID string, includeSeen bool, limit, offset int) ([]View, error) {
	sql := listNotificationsSQL
	if !includeSeen {
		sql += ` AND n.seen_at IS NULL`
	}
	sql += ` ORDER BY n.created_at DESC LIMIT $3 OFFSET $4`

	rows, err := s.Pool.Query(ctx, sql, collectiveID, partnerID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []View{}
	for rows.Next() {
		var v View
		var sid, preview, title, actorName *string
		var createdAt time.Time
		var seenAt *time.Time
		if err := rows.Scan(&v.ID, &v.RecipientPartner, &v.Type, &sid, &preview, &createdAt, &seenAt,
			&title, &actorName, &v.ActorIsAgent); err != nil {
			return nil, err
		}
		v.SubjectID = sid
		v.Preview = preview
		v.Title = title
		v.ActorName = actorName
		v.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		if seenAt != nil {
			s := seenAt.UTC().Format(time.RFC3339)
			v.SeenAt = &s
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgxStore) MarkSeen(ctx context.Context, collectiveID, id, partnerID string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE notifications SET seen_at = now()
		WHERE collective_id = $1 AND id = $2 AND recipient_kind = 'partner' AND recipient_id = $3 AND seen_at IS NULL
	`, collectiveID, id, partnerID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s PgxStore) MarkSeenBySubject(ctx context.Context, collectiveID, subjectID, partnerID string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE notifications SET seen_at = now()
		WHERE collective_id = $1 AND subject_id = $2 AND recipient_kind = 'partner' AND recipient_id = $3 AND seen_at IS NULL
	`, collectiveID, subjectID, partnerID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s PgxStore) MarkAllSeen(ctx context.Context, collectiveID, partnerID string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE notifications SET seen_at = now()
		WHERE collective_id = $1 AND recipient_kind = 'partner' AND recipient_id = $2 AND seen_at IS NULL
	`, collectiveID, partnerID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
