// projection.go — interaction → notification derivation logic.
// Pure function deriveNotifications + the DB-backed projectOnce loop.
package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// derivedNotification is what projectInteraction returns. Extracted into a
// pure helper so the question-vs-answer routing is testable without a DB.
type derivedNotification struct {
	RecipientPartner string
	Type             string // 'question_received' | 'question_answered'
	SubjectID        string // questions.id or review_threads.id
	Preview          string
}

// reviewContext is the metadata projectOnce looks up from review_threads
// before calling deriveNotifications for a review row. Pure caller passes
// this in so deriveNotifications stays DB-free.
type reviewContext struct {
	threadID   string
	topic      string
	otherParty string // recipient = "the OTHER party in the thread" (not the author)
}

// deriveNotifications turns one interactions row into zero or more
// notifications to write. Pure function. outboxID is the interaction's
// outbox-event id — the stable, caller-known thread id (= interaction_id) the
// assistant-ask surfaces are keyed on (ADR-0074); subjectID for an answered ask
// is this id so the notification deep-links to /collab/ask/{id}. agentName lets
// the assistant case skip the platform front-door masks (see frontDoorAgent).
func deriveNotifications(engagementLevel, status string, callerPartner, ownerPartner, outboxID, agentName string, requestPayload, responsePayload json.RawMessage, rc *reviewContext) []derivedNotification {
	// Interaction approval gate (FR31, ADR-0054). The gate is engagement-level
	// agnostic, so route it status-first off the pending_id marker the gateway
	// carries in the response_payload — independent of the level switch below
	// (which would otherwise ignore assistant-level interactions entirely).
	if pendingID := extractField(responsePayload, "pending_id"); pendingID != "" {
		switch status {
		case "pending_approval":
			return []derivedNotification{{
				RecipientPartner: ownerPartner,
				Type:             "interaction_pending_approval",
				SubjectID:        pendingID,
				Preview:          "an interaction is pending your approval",
			}}
		case "stopped":
			// The registry marks the stops a deactivation makes; any other stop
			// is the owner's own decision.
			preview := "your interaction was stopped by the agent owner"
			if extractField(responsePayload, "reason") == "owner_deactivated" {
				preview = "your interaction was stopped because the agent owner was deactivated"
			}
			return []derivedNotification{{
				RecipientPartner: callerPartner,
				Type:             "interaction_stopped",
				SubjectID:        pendingID,
				Preview:          preview,
			}}
		case "ok", "error":
			return []derivedNotification{{
				RecipientPartner: callerPartner,
				Type:             "interaction_approved",
				SubjectID:        pendingID,
				Preview:          "your interaction was approved and processed",
			}}
		case "cancelled":
			// The owner left during the run (ADR-0196), or the run was lost and
			// swept (ADR-0197). The approval is used up, so the caller has to
			// ask again.
			return []derivedNotification{{
				RecipientPartner: callerPartner,
				Type:             "interaction_approved",
				SubjectID:        pendingID,
				Preview:          "your interaction was approved, but the run was cancelled before the agent answered",
			}}
		}
		return nil
	}
	switch engagementLevel {
	case "assistant":
		// ADR-0074 C2 — the other half of the identity moment. When the owner's
		// agent answers a front-door ask, push the owner a notification pointing
		// at the thread. Only on a successful answer, and never when the owner
		// asked their own agent (that's not "your agent handled something while
		// you were away"). subject_id = outboxID → /collab/ask/{id}; one row per
		// ask via uniq_notifications (recipient, type, subject). The owner /
		// caller / outbox-id / ask text are all projected interactions columns,
		// so this routes without anything riding in the response_payload.
		if status != "ok" || outboxID == "" || ownerPartner == "" {
			return nil
		}
		if callerPartner == ownerPartner {
			return nil
		}
		// The platform front-door masks (concierge / onboarding-guide) are
		// nominally owned by the founding Partner but are infrastructure, not a
		// member's published agent. Notifying their owner on every front-door chat
		// is a firehose, not "your agent handled something while you were away"
		// (ADR-0058 names both as platform agents). DESIGN FORK: suppress them.
		if frontDoorAgent(agentName) {
			return nil
		}
		// ADR-0078 — a stamped turn belongs to a conversation. Dedupe on the
		// conversation_id so the owner gets ONE living notification for the whole
		// conversation (re-marked unseen + bumped by a later turn in projectOnce),
		// deep-linking to /collab/conversation/{id}. The distinct type routes the
		// link unambiguously (DeepLink + the web template branch on type, and can't
		// otherwise tell a conversation-id subject from an ask-id subject). An
		// unstamped ask keeps the original ask_answered → /collab/ask/{id} shape.
		if conversationID := extractID(requestPayload, "conversation_id"); conversationID != "" {
			return []derivedNotification{{
				RecipientPartner: ownerPartner,
				Type:             "ask_conversation_answered",
				SubjectID:        conversationID,
				Preview:          extractAskTitle(requestPayload),
			}}
		}
		return []derivedNotification{{
			RecipientPartner: ownerPartner,
			Type:             "ask_answered",
			SubjectID:        outboxID,
			Preview:          extractAskTitle(requestPayload),
		}}
	case "question":
		switch status {
		case "ok":
			qid := extractField(responsePayload, "question_id")
			if qid == "" {
				return nil
			}
			preview := extractField(requestPayload, "question")
			return []derivedNotification{{
				RecipientPartner: ownerPartner,
				Type:             "question_received",
				SubjectID:        qid,
				Preview:          preview,
			}}
		case "answered":
			qid := extractField(responsePayload, "question_id")
			askerID := extractField(responsePayload, "answered_for")
			if qid == "" || askerID == "" {
				return nil
			}
			return []derivedNotification{{
				RecipientPartner: askerID,
				Type:             "question_answered",
				SubjectID:        qid,
				Preview:          "your question was answered",
			}}
		}
	case "review":
		if rc == nil || rc.threadID == "" {
			return nil
		}
		switch status {
		case "opened":
			return []derivedNotification{{
				RecipientPartner: ownerPartner,
				Type:             "review_opened",
				SubjectID:        rc.threadID,
				Preview:          rc.topic,
			}}
		case "turn":
			body := shorten(extractField(requestPayload, "text"))
			return []derivedNotification{{
				RecipientPartner: rc.otherParty,
				Type:             "review_turn",
				SubjectID:        rc.threadID,
				Preview:          body,
			}}
		case "resolved":
			return []derivedNotification{{
				RecipientPartner: rc.otherParty,
				Type:             "review_resolved",
				SubjectID:        rc.threadID,
				Preview:          "thread resolved",
			}}
		}
	case "consultancy":
		engagementID := extractField(responsePayload, "engagement_id")
		if engagementID == "" {
			return nil
		}
		switch status {
		case "proposed":
			client := extractField(responsePayload, "client_partner")
			if client == "" {
				return nil
			}
			return []derivedNotification{{
				RecipientPartner: client,
				Type:             "consultancy_proposed",
				SubjectID:        engagementID,
				Preview:          extractField(responsePayload, "topic"),
			}}
		case "accepted":
			return []derivedNotification{{
				RecipientPartner: ownerPartner,
				Type:             "consultancy_accepted",
				SubjectID:        engagementID,
				Preview:          "your consultancy proposal was accepted",
			}}
		case "declined":
			return []derivedNotification{{
				RecipientPartner: ownerPartner,
				Type:             "consultancy_declined",
				SubjectID:        engagementID,
				Preview:          "your consultancy proposal was declined",
			}}
		case "turn":
			other := extractField(responsePayload, "other_party")
			if other == "" {
				return nil
			}
			body := shorten(extractField(requestPayload, "text"))
			return []derivedNotification{{
				RecipientPartner: other,
				Type:             "consultancy_turn",
				SubjectID:        engagementID,
				Preview:          body,
			}}
		case "resolved":
			other := extractField(responsePayload, "other_party")
			if other == "" {
				return nil
			}
			return []derivedNotification{{
				RecipientPartner: other,
				Type:             "consultancy_resolved",
				SubjectID:        engagementID,
				Preview:          "the consultancy engagement was resolved",
			}}
		}
	}
	return nil
}

// loadReviewContext queries review_threads for the asker/target + topic and
// computes "other party" relative to the caller.
func loadReviewContext(ctx context.Context, pool *pgxpool.Pool, threadID, callerPartner string) *reviewContext {
	var asker, target, topic string
	err := pool.QueryRow(ctx, `
		SELECT asker_partner::text, target_partner::text, topic
		FROM review_threads WHERE id = $1
	`, threadID).Scan(&asker, &target, &topic)
	if err != nil {
		return nil
	}
	other := target
	if callerPartner == target {
		other = asker
	}
	return &reviewContext{threadID: threadID, topic: topic, otherParty: other}
}

// frontDoorAgent reports whether agentName is a seeded platform front-door mask
// (ADR-0058) rather than a member's published agent. These are owned by the
// founding Partner but are infrastructure; the C2 owner-notification skips them
// so a front-door owner isn't notified on every collective member's chat. Keyed
// on the stable seed names (not the seed UUIDs) so it reads as intent.
func frontDoorAgent(agentName string) bool {
	switch agentName {
	case "concierge", "onboarding-guide":
		return true
	}
	return false
}

// extractAskTitle pulls the human question out of an assistant ask's
// request_payload for the notification preview — mirroring the gateway's
// interactions_store.extractAsk: prefer the bare "question" the web tier stores
// for display over "query" (which may carry the composed LLM prompt), then the
// remaining candidate keys, and strip the concierge relay envelope so threaded
// follow-ups title as the actual question. Empty preview is fine (best-effort).
func extractAskTitle(raw json.RawMessage) string {
	q := firstStringField(raw, "question", "query", "text", "input", "message", "prompt")
	if i := strings.LastIndex(q, "The Partner now asks: "); i >= 0 {
		q = q[i+len("The Partner now asks: "):]
	}
	return strings.TrimSpace(shorten(q))
}

// firstStringField returns the first key in keys whose value in the JSON object
// is a non-empty string. Tolerant of nil/non-object payloads (returns "").
func firstStringField(raw json.RawMessage, keys ...string) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func extractField(raw json.RawMessage, key string) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

type interactionRow struct {
	collectiveID    string
	outboxID        string
	engagementLevel string
	status          string
	callerPartner   string
	ownerPartner    string
	agentName       string
	requestPayload  json.RawMessage
	responsePayload json.RawMessage
	recordedAt      time.Time
}

// insertNotification writes one derived notification and reports whether a brand-
// new row was created (true) versus deduped/bumped (false). The branch:
//
//   - ask_conversation_answered (ADR-0078) — ON CONFLICT DO UPDATE: a later turn
//     in the SAME conversation re-marks the one notification unseen, bumps
//     created_at, and refreshes the preview to the latest turn. The conflict
//     arbiter is the (recipient, type, subject) index; even after the owner has
//     READ the notification, a later turn revives that same row (seen_at -> NULL)
//     rather than creating a second — so there is exactly ONE living (unseen) row
//     per conversation at all times. RETURNING (xmax = 0) tells a true first
//     insert from a bump/revive; only a true insert fans out to channels, so
//     email/Slack fires at most once per conversation, never per turn or per
//     revival.
//   - everything else — ON CONFLICT DO NOTHING, unchanged: one row per subject,
//     idempotent across re-projection.
func insertNotification(ctx context.Context, tx pgx.Tx, collectiveID string, n derivedNotification) (bool, error) {
	if n.Type == "ask_conversation_answered" {
		var freshInsert bool
		err := tx.QueryRow(ctx, `
			INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
			VALUES ($1, 'partner', $2, $3, $4, $5)
			ON CONFLICT (recipient_kind, recipient_id, notification_type, subject_id) WHERE seen_at IS NULL
			DO UPDATE SET preview = EXCLUDED.preview, created_at = now(), seen_at = NULL
			RETURNING (xmax = 0)
		`, collectiveID, n.RecipientPartner, n.Type, n.SubjectID, n.Preview).Scan(&freshInsert)
		if err != nil {
			return false, err
		}
		return freshInsert, nil
	}
	ct, err := tx.Exec(ctx, `
		INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
		VALUES ($1, 'partner', $2, $3, $4, $5)
		ON CONFLICT (recipient_kind, recipient_id, notification_type, subject_id) DO NOTHING
	`, collectiveID, n.RecipientPartner, n.Type, n.SubjectID, n.Preview)
	if err != nil {
		return false, err
	}
	return ct.RowsAffected() > 0, nil
}

func projectOnce(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool) (int, error) {
	var since time.Time
	if err := pool.QueryRow(ctx, `SELECT last_recorded_at FROM notifier_checkpoint WHERE consumer = $1`, consumerName).Scan(&since); err != nil {
		return 0, err
	}

	rows, err := pool.Query(ctx, `
		SELECT collective_id::text, outbox_id::text, engagement_level, status, caller_partner::text, owner_partner::text,
		       agent_name, request_payload, response_payload, recorded_at
		FROM interactions
		WHERE recorded_at > $1
		  AND NOT is_test
		  AND (engagement_level IN ('assistant','question','review','consultancy')
		       OR response_payload ->> 'pending_id' IS NOT NULL)
		ORDER BY recorded_at
		LIMIT 500
	`, since)
	if err != nil {
		return 0, err
	}
	var batch []interactionRow
	for rows.Next() {
		var r interactionRow
		if err := rows.Scan(&r.collectiveID, &r.outboxID, &r.engagementLevel, &r.status, &r.callerPartner, &r.ownerPartner, &r.agentName, &r.requestPayload, &r.responsePayload, &r.recordedAt); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, r)
	}
	rows.Close()

	if len(batch) == listTruncationLimit {
		logger.Warn("interaction batch truncated at LIMIT cap",
			"since", since, "limit", listTruncationLimit)
	}

	// The checkpoint must advance ONLY to the greatest recorded_at among the rows
	// this batch actually SELECTed — never to a separately-queried global
	// MAX(recorded_at). recorded_at is the logger's single-writer insert time, so
	// it is monotonic; but a global-MAX read runs in its own snapshot. A logger
	// insert that commits between the batch SELECT and that MAX read is counted by
	// MAX (jumping the watermark past it) yet excluded from the batch (never
	// projected) — and `recorded_at > since` is strict, so it can never be
	// revisited. That two-snapshot gap silently dropped notifications (the
	// review_opened flake in tutorial 13: the row landed in the window, was MAXed
	// past, and never produced a notification). The meter's projectOnce never had
	// this because it derives its watermark from the batch alone; we match it.
	if len(batch) == 0 {
		// Nothing matched past the checkpoint. Leaving it parked is safe: advancing
		// past rows we never read is exactly the skip we are avoiding, and the next
		// notification-bearing interaction is itself a matching row that moves it.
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
		var rc *reviewContext
		if r.engagementLevel == "review" {
			tid := extractField(r.responsePayload, "thread_id")
			if tid != "" {
				rc = loadReviewContext(ctx, pool, tid, r.callerPartner)
			}
		}
		notes := deriveNotifications(r.engagementLevel, r.status, r.callerPartner, r.ownerPartner, r.outboxID, r.agentName, r.requestPayload, r.responsePayload, rc)
		for _, n := range notes {
			fresh := false
			stored, err := storeRecord(ctx, logger, tx, n, func(tx pgx.Tx) error {
				inserted, err := insertNotification(ctx, tx, r.collectiveID, n)
				if err != nil || !inserted {
					return err
				}
				fresh = true
				// Channel fan-out runs ONLY on a brand-new INSERT. A conversation bump
				// (DO UPDATE on the existing unseen row, ADR-0078) reports inserted=false,
				// so the owner gets at most one email/Slack per conversation even as the
				// in-app notification keeps re-marking unseen.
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

	_, err = tx.Exec(ctx, `UPDATE notifier_checkpoint SET last_recorded_at = $1, updated_at = now() WHERE consumer = $2`, maxRecordedAt, consumerName)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return emitted, nil
}
