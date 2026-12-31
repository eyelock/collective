// Package interactions is the ADR-0074 slice 1 identity-moment surface —
// read-only projection of agent-handled asks (engagement_level='assistant')
// into a surface both the owner (whose agent answered) and the asker can read
// afterward. Extracted ADR-0176.
//
//	GET /v1/me/interactions    the caller's recent agent-handled asks, both as
//	                           owner and as asker (authorization is in the WHERE
//	                           clause — a third party gets an empty list)
//	GET /v1/interactions/{id}  one such ask, guarded: only the owner or the asker
//	                           may read it → 404 otherwise (NFR10 deny-as-absent)
//	GET /v1/conversations/{id} the turns of one ask conversation (ADR-0078)
//
// Q and A are extracted from the request/response payloads in Go (ExtractAsk /
// ExtractReply) rather than in SQL, because the payload key varies by agent
// (query/question/text/… for the ask; agent.response_field, default "answer",
// for the reply). ExtractAsk/ExtractReply are exported because data_export.go
// (a domain not moving in this slice) also needs them for its own payload
// projection — a one-directional dependency, no cycle.
package interactions

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// AssistantInteractionView is the read shape returned by GET /v1/me/interactions
// and GET /v1/interactions/{id}. It is a read-only projection over the
// interactions read-model the logger already populates from
// interaction.executed events.
type AssistantInteractionView struct {
	// ID is the outbox-event id (interactions.outbox_id) — the SAME id the broker
	// returns to the caller as interaction_id, and the one GET /v1/interactions/{id}
	// is keyed on. (interactions.id is the read-model's own PK; the caller never
	// sees it, and the logger creates the row async after the broker has already
	// replied — so the outbox id is the only stable, caller-known identifier.)
	ID            string `json:"id"`
	AskerPartner  string `json:"asker_partner"`
	AskerUsername string `json:"asker_username"`
	OwnerPartner  string `json:"owner_partner"`
	OwnerUsername string `json:"owner_username"`
	AgentID       string `json:"agent_id"`
	AgentName     string `json:"agent_name"`
	Question      string `json:"question"`
	Answer        string `json:"answer"`
	Status        string `json:"status"`
	OccurredAt    string `json:"occurred_at"`
	// ConversationID groups the turns of one drawer/front-door conversation
	// (ADR-0078). Minted by the surface that owns the conversation and carried
	// INSIDE request_payload (so the logger projects it). Empty for CLI/channel
	// asks and any ask brokered before stamping — those stay ungrouped.
	ConversationID string `json:"conversation_id,omitempty"`
}

// interactionsQuery is the SELECT shared by the list and single reads. It joins
// partners for the asker/owner handles (so the web tier never has to resolve a
// raw UUID for these two parties) and returns the raw payloads for Go-side
// question/answer extraction.
const interactionsQuery = `
	SELECT i.outbox_id::text, i.caller_partner::text, cp.username,
	       i.owner_partner::text, op.username,
	       i.agent_id::text, i.agent_name,
	       i.request_payload, i.response_payload,
	       i.status, i.occurred_at
	FROM interactions i
	JOIN partners cp ON cp.id = i.caller_partner
	JOIN partners op ON op.id = i.owner_partner
`

// Store is the read seam for the ADR-0074 identity-moment surface. Deps
// depends on this interface, not on *pgxpool.Pool, so authorization branches
// are unit-testable with a fake. Read-only: the ask itself needs no new write
// path — the logger already projects interaction.executed into the
// interactions table.
type Store interface {
	// ListAssistantForPartner returns the caller's recent agent-handled asks from
	// BOTH perspectives — as the agent owner and as the asker — newest first.
	// Authorization is in the WHERE clause (owner_partner OR caller_partner = me),
	// so a third party gets nothing. is_historical rows are excluded. limit bounds
	// the row count (ADR-0139 — the caller passes offset+pageLimit+1 so it can
	// detect "more" without a second query).
	ListAssistantForPartner(ctx context.Context, collectiveID, partnerID string, limit int) ([]AssistantInteractionView, error)
	// GetAssistantInteraction returns the assistant interaction rows matching id
	// within the collective. Zero rows (not one) when absent — the caller decides
	// 404 vs the owner/asker authorization guard.
	GetAssistantInteraction(ctx context.Context, collectiveID, id string) ([]AssistantInteractionView, error)
	// ListAssistantForConversation returns the turns of one conversation (ADR-0078)
	// — every assistant ask whose request_payload carries the given conversation_id —
	// oldest first, so the stitched page reads top-to-bottom. Scoped to the
	// collective; the party guard (caller or owner of any turn) is the handler's.
	ListAssistantForConversation(ctx context.Context, collectiveID, conversationID string) ([]AssistantInteractionView, error)
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

func (s PgxStore) ListAssistantForPartner(ctx context.Context, collectiveID, partnerID string, limit int) ([]AssistantInteractionView, error) {
	// ADR-0074 slice 2 — the deepest rung represents the chain. An ask that has
	// been continued with the human (a handler-transition out of it) is hidden
	// from the stream-backing list: the review it deepened into is the one row
	// that now carries the collaboration. The NOT EXISTS keys on the same
	// outbox-id the transition records as from_id, so it costs one indexed lookup,
	// not a per-row round-trip. The single read (GET /v1/interactions/{id}) is
	// deliberately NOT filtered — a superseded ask is still openable (its detail
	// shows the "↪ Continued with …" forward link).
	rows, err := s.Pool.Query(ctx, interactionsQuery+`
		WHERE i.collective_id = $1
		  AND i.engagement_level = 'assistant'
		  AND i.is_historical = false
		  AND NOT i.is_test
		  AND (i.owner_partner = $2 OR i.caller_partner = $2)
		  AND NOT EXISTS (
		    SELECT 1 FROM collaboration_transitions ct
		    WHERE ct.collective_id = i.collective_id
		      AND ct.from_kind = 'ask'
		      AND ct.from_id = i.outbox_id::text
		      AND ct.to_id IS NOT NULL
		  )
		ORDER BY i.occurred_at DESC
		LIMIT $3`, collectiveID, partnerID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAssistantInteractionViews(rows)
}

func (s PgxStore) GetAssistantInteraction(ctx context.Context, collectiveID, id string) ([]AssistantInteractionView, error) {
	rows, err := s.Pool.Query(ctx, interactionsQuery+`
		WHERE i.collective_id = $1
		  AND i.outbox_id = $2
		  AND i.engagement_level = 'assistant'
		  AND i.is_historical = false
		  AND NOT i.is_test`, collectiveID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAssistantInteractionViews(rows)
}

func (s PgxStore) ListAssistantForConversation(ctx context.Context, collectiveID, conversationID string) ([]AssistantInteractionView, error) {
	// The grouping key rides inside request_payload (ADR-0078), so the filter is a
	// JSONB ->> match. Oldest first: the stitched conversation page reads as a
	// thread, top to bottom. is_historical rows are excluded (a deleted turn drops
	// out of its conversation, same as the per-ask reads). No LIMIT — a single
	// conversation is bounded by the drawer's own turn cap.
	rows, err := s.Pool.Query(ctx, interactionsQuery+`
		WHERE i.collective_id = $1
		  AND i.engagement_level = 'assistant'
		  AND i.is_historical = false
		  AND NOT i.is_test
		  AND i.request_payload ->> 'conversation_id' = $2
		ORDER BY i.occurred_at ASC`, collectiveID, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAssistantInteractionViews(rows)
}

// scanAssistantInteractionViews maps the interactionsQuery rows into the view,
// extracting the human question/answer from the raw payloads in Go.
func scanAssistantInteractionViews(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]AssistantInteractionView, error) {
	out := []AssistantInteractionView{}
	for rows.Next() {
		var v AssistantInteractionView
		var reqPayload, respPayload []byte
		var occurredAt time.Time
		if err := rows.Scan(
			&v.ID, &v.AskerPartner, &v.AskerUsername,
			&v.OwnerPartner, &v.OwnerUsername,
			&v.AgentID, &v.AgentName,
			&reqPayload, &respPayload,
			&v.Status, &occurredAt,
		); err != nil {
			return nil, err
		}
		v.Question = ExtractAsk(reqPayload)
		v.Answer = ExtractReply(respPayload)
		v.ConversationID = ExtractConversationID(reqPayload)
		v.OccurredAt = occurredAt.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}

// ExtractAsk pulls the human question out of an assistant interaction's
// request_payload. Prefers "question" (the bare ask the web tier stores for
// display) over "query" (which may carry the composed LLM prompt), then the
// remaining candidate keys. Returns "" when no recognised key carries a
// non-empty string (the view falls back to a synthetic title in the web tier,
// never a raw payload dump).
func ExtractAsk(payload []byte) string {
	q := firstStringField(payload, "question", "query", "text", "input", "message", "prompt")
	// Strip the concierge relay envelope on rows that stored the composed
	// prompt, so threaded follow-ups title as the actual question.
	if i := strings.LastIndex(q, "The Partner now asks: "); i >= 0 {
		q = q[i+len("The Partner now asks: "):]
	}
	return strings.TrimSpace(q)
}

// ExtractConversationID pulls the ADR-0078 grouping key out of an assistant
// interaction's request_payload. It rides INSIDE the payload (the logger
// projects request_payload; top-level outbox envelope fields are dropped), so a
// stamped turn carries "conversation_id" here. Empty for unstamped asks (CLI,
// channels, pre-lens history) — those stay ungrouped.
func ExtractConversationID(payload []byte) string {
	return strings.TrimSpace(firstStringField(payload, "conversation_id"))
}

// ExtractReply pulls the agent's answer out of an assistant interaction's
// response_payload. The reply key is the agent's configured response_field —
// commonly "answer" (the default) or "reply" (the runtime path), but it can be
// anything (e.g. "joke"). So try the common keys first, then fall back to the
// first non-meta string field — mirroring the web's parseConciergeReply, so an
// agent with a custom response_field still has its answer surfaced. Meta fields
// (model/tokens/status/…) are never returned.
func ExtractReply(payload []byte) string {
	if v := firstStringField(payload, "reply", "answer"); v != "" {
		return v
	}
	return firstNonMetaStringField(payload)
}

// firstNonMetaStringField returns display text for the first JSON value whose
// key is not a known meta field. Used as the response_field fallback in
// ExtractReply. Most agents carry a plain string here, but a multi-variant
// agent (say-it-better's response_field nests a draft plus a softer and
// firmer alternative) may nest an object or array instead (#468) — those are
// rendered as labeled sections rather than silently dropped.
func firstNonMetaStringField(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(payload, &m); err != nil {
		return ""
	}
	for k, v := range m {
		switch k {
		case "model", "tokens", "status", "error", "runtime_status":
			continue
		}
		if s := renderReplyValue(v); s != "" {
			return s
		}
	}
	return ""
}

// renderReplyValue converts one response_field JSON value into display text.
// The common case is a plain string; a multi-variant reply nests its variants
// as an object (keyed by variant name, e.g. {"draft":…,"softer":…,"firmer":…})
// or an array of strings — every variant is rendered, clearly labeled, instead
// of the field silently reading as empty (#468).
func renderReplyValue(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case map[string]any:
		return renderVariantMap(val)
	case []any:
		return renderVariantList(val)
	default:
		return ""
	}
}

// variantKeyOrder puts the common say-it-better-style shape (a primary draft
// plus a softer and firmer take) first; everything else follows alphabetised
// so the rendered order is stable despite Go's randomised map iteration.
var variantKeyOrder = []string{"draft", "answer", "reply", "softer", "firmer"}

// renderVariantMap renders every non-empty string value in a nested
// response_field object as a labeled section, in variantKeyOrder then
// alphabetical. Non-string values (nested further, numbers, …) are skipped —
// this is a display fallback, not a general JSON renderer.
func renderVariantMap(m map[string]any) string {
	seen := make(map[string]bool, len(m))
	keys := make([]string, 0, len(m))
	for _, k := range variantKeyOrder {
		if _, ok := m[k]; ok {
			keys = append(keys, k)
			seen[k] = true
		}
	}
	rest := make([]string, 0, len(m))
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	keys = append(keys, rest...)

	var parts []string
	for _, k := range keys {
		s, ok := m[k].(string)
		if !ok || s == "" {
			continue
		}
		parts = append(parts, variantLabel(k)+": "+s)
	}
	return strings.Join(parts, "\n\n")
}

// renderVariantList joins the string elements of a response_field array,
// skipping any non-string element.
func renderVariantList(a []any) string {
	var parts []string
	for _, item := range a {
		if s, ok := item.(string); ok && s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n\n")
}

// variantLabel title-cases a snake_case or kebab-case key for display
// ("softer" -> "Softer", "follow_up" -> "Follow Up").
func variantLabel(k string) string {
	words := strings.FieldsFunc(k, func(r rune) bool { return r == '_' || r == '-' })
	for i, w := range words {
		if w == "" {
			continue
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// firstStringField returns the first key in keys whose value in the JSON object
// is a non-empty string. Pure; tolerant of nil/non-object payloads (returns "").
func firstStringField(payload []byte, keys ...string) string {
	if len(payload) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(payload, &m); err != nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}
