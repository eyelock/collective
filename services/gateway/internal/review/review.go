// Package review implements the review engagement level (Wave 1 C3;
// extracted ADR-0179 Tier 2 slice 7).
//
// `engagement_level=review` is the multi-turn, lighter-than-consultancy
// engagement spectrum level. It branches by payload.thread_id:
//   - missing  → open a new thread (caller must have agent access)
//   - present  → post a turn (caller must be a participant; thread open)
//
// Each turn becomes an interaction row (engagement_level=review) so the
// meter rolls turn-count naturally. Notifier projects review_opened,
// review_turn, review_resolved into the unified notifications table.
//
// Also: POST /v1/reviews/{id}/resolve, GET /v1/reviews, GET /v1/reviews/{id},
// and POST /v1/consultancies (the consultancy-INTENT capture gesture — a
// distinct, lighter thing than the consultancy engagement itself, which
// lives in internal/consultancy). None of the management endpoints require
// agent access — they're scoped to thread participants (asker or target).
//
// File layout:
//
//	review.go   types, open/turn logic, Deps
//	handlers.go resolve/list/get/consultancy-intent
//	store.go    the Postgres-backed Store
//
// Agent/SupersessionChecker are narrow, locally-defined seams onto package
// main's registryAgent/*registryAccessResponse (dispatch) and the transitions
// domain's rungSupersededError (kept out-of-package regardless of whether
// transitions itself has moved yet) — main.go's composition root adapts
// between them, mirroring internal/consultancy's identical shape.
package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/interactions"
	"github.com/eyelock/collective/services/gateway/internal/partyclient"
	"github.com/eyelock/collective/services/gateway/internal/transitions"
	"github.com/eyelock/collective/services/gateway/internal/visibility"
)

const reviewTopicMaxLen = 200

// Agent is the narrow agent shape review needs from an access decision —
// mirrors package main's registryAgent (which carries much more: LLM dispatch
// fields, runtime fields, approval fields). Same shape as internal/consultancy's.
type Agent struct {
	ID           string
	Name         string
	OwnerPartner string
}

// SupersessionChecker is the narrow seam onto the transitions domain's
// supersession check (kept out-of-package regardless of whether transitions
// itself has moved yet) — same name/shape as internal/consultancy's, minus
// the graduation-recording methods review doesn't need (its own handoff
// transition is written atomically inside OpenThread instead).
type SupersessionChecker interface {
	// RungSupersededError mirrors package main's rungSupersededError — the
	// ADR-0074 freeze gate: a rung that already deepened cannot source
	// another graduation, and a review that already graduated is read-only.
	RungSupersededError(ctx context.Context, collectiveID, kind, id string) (superseded bool, reason string, err error)
}

// reviewPayload is the contract under apitypes.InteractRequest.Payload when
// engagement_level=review.
//
//	{"topic": "...", "text": "..."}                    — open a new thread
//	{"thread_id": "<uuid>", "text": "..."}             — post a turn
//
// SourceKind/SourceID (ADR-0074 slice 2) are the optional linkage back to the
// rung this review deepened out of — today only an agent-handled ask
// (source_kind='ask', source_id=the ask's outbox id). Both-or-neither. When
// present, opening the review records the agent→human handoff transition and
// resolves the review target from the ask (the ask's owner), not from the
// payload — so the asker can't redirect the thread at someone else.
type reviewPayload struct {
	ThreadID   string `json:"thread_id,omitempty"`
	Topic      string `json:"topic,omitempty"`
	Text       string `json:"text"`
	SourceKind string `json:"source_kind,omitempty"`
	SourceID   string `json:"source_id,omitempty"`
}

// ThreadInsert carries the columns for opening a new review thread (the thread
// row + its opening turn share the outbox id). SourceKind/SourceID are the
// optional polymorphic linkage back to the rung this review deepened out of
// (ADR-0074: an agent-handled ask) — empty for a standalone review. Transition,
// when non-nil, is the handoff fact recorded in the SAME transaction as the
// thread insert (the dial turned and the rung was created atomically).
type ThreadInsert struct {
	ThreadID      string
	CollectiveID  string
	AskerPartner  string
	TargetPartner string
	AgentID       string
	Topic         string
	OutboxID      string
	TurnID        string
	Body          string
	SourceKind    string
	SourceID      string
	Transition    *transitions.Insert
}

// ReviewThreadSummary is the read projection of one review thread.
type ReviewThreadSummary struct {
	ID             string `json:"thread_id"`
	AskerPartner   string `json:"asker_partner"`
	AskerUsername  string `json:"asker_username"`
	TargetPartner  string `json:"target_partner"`
	TargetUsername string `json:"target_username"`
	AgentID        string `json:"agent_id"`
	AgentName      string `json:"agent_name"`
	Topic          string `json:"topic"`
	Status         string `json:"status"`
	OpenedAt       string `json:"opened_at"`
	LastActivityAt string `json:"last_activity_at"`
	ResolvedAt     string `json:"resolved_at,omitempty"`
	TurnCount      int    `json:"turn_count"`
	// LastTurnAuthor is the partner who posted the newest turn: the other
	// participant has the next move.
	LastTurnAuthor string `json:"last_turn_author,omitempty"`
	// Source* (ADR-0074) is the optional linkage back to the rung this review
	// deepened out of (an ask). Empty for a standalone review. The unified
	// stream reads it to hide a superseded predecessor (the deepest rung wins).
	SourceKind string `json:"source_kind,omitempty"`
	SourceID   string `json:"source_id,omitempty"`
}

// TurnView is one posted turn in a review thread.
type TurnView struct {
	ID             string `json:"turn_id"`
	AuthorPartner  string `json:"author_partner"`
	AuthorUsername string `json:"author_username"`
	Body           string `json:"body"`
	PostedAt       string `json:"posted_at"`
}

type reviewDetail struct {
	ReviewThreadSummary
	Turns []TurnView `json:"turns"`
}

// Store is the data-access seam for the review engagement level + the
// consultancy-intent capture (ADR-0030, Wave 1 C3). The handlers depend on
// this interface, not on *pgxpool.Pool, so their participant-authz and
// status-conflict branches can be unit-tested with a fake. PgxStore is the
// production implementation.
type Store interface {
	// OpenThread inserts a new thread + its opening turn + the outbox event,
	// atomically. payloadJSON is the pre-built outbox payload.
	OpenThread(ctx context.Context, t ThreadInsert, payloadJSON []byte) error
	// LoadThreadForTurn returns the participant + status fields a turn-post
	// authz check needs. pgx.ErrNoRows when the thread is absent.
	LoadThreadForTurn(ctx context.Context, collectiveID, threadID string) (asker, target, agentID, status string, err error)
	// PostTurn appends a turn, bumps last_activity_at, and emits the outbox
	// event, atomically.
	PostTurn(ctx context.Context, collectiveID, threadID, turnID, authorPartner, body, outboxID string, payloadJSON []byte) error
	// LoadThreadForResolve returns the fields the resolve handler needs
	// (joins agents.name). pgx.ErrNoRows when absent.
	LoadThreadForResolve(ctx context.Context, collectiveID, threadID string) (asker, target, agentID, agentName, status string, err error)
	// ResolveThread marks a thread resolved + emits the outbox event,
	// atomically. Guarded on status='open'; returns rows affected (0 = lost
	// the race) without writing the outbox event in that case.
	ResolveThread(ctx context.Context, collectiveID, threadID, resolvedBy, outboxID string, payloadJSON []byte) (int64, error)
	// ListReviews lists threads the caller participates in (asker or target),
	// optionally filtered by status ("" = all), newest-activity first, bounded
	// by limit/offset (ADR-0139).
	ListReviews(ctx context.Context, collectiveID, partnerID, statusFilter string, limit, offset int) ([]ReviewThreadSummary, error)
	// GetReview loads one thread summary. pgx.ErrNoRows when absent.
	GetReview(ctx context.Context, collectiveID, threadID string) (ReviewThreadSummary, error)
	// ListTurns returns a thread's turns in posted order.
	ListTurns(ctx context.Context, threadID string) ([]TurnView, error)
	// ListInboxReviews lists open threads where the caller is the target; when
	// includeAll is true it also returns threads where the caller is the asker.
	ListInboxReviews(ctx context.Context, collectiveID, partnerID string, includeAll bool) ([]ReviewThreadSummary, error)
	// InsertConsultancyIntent records a consultancy-intent gesture; returns the
	// new row id. agentID / expectedValue are nil for the optional columns.
	InsertConsultancyIntent(ctx context.Context, collectiveID, askerPartner string, agentID, expectedValue *string, useCase string) (string, error)
}

// Deps holds exactly the dependencies the review handlers need.
type Deps struct {
	Store        Store
	Interactions interactions.Store
	Parties      partyclient.Checker
	Visibility   visibility.Checker
	Collectives  collective.Resolver
	Supersession SupersessionChecker
	Logger       *slog.Logger
}

// HandleReviewInteraction routes a review request to the appropriate handler.
func (d *Deps) HandleReviewInteraction(
	ctx context.Context,
	w http.ResponseWriter,
	collectiveID string,
	agent Agent,
	callerID string,
	req apitypes.InteractRequest,
) {
	var rp reviewPayload
	if err := json.Unmarshal(req.Payload, &rp); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "invalid review payload: " + err.Error()})
		return
	}
	rp.Text = strings.TrimSpace(rp.Text)
	if rp.Text == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "payload.text is required and must be non-empty"})
		return
	}
	if rp.ThreadID == "" {
		d.openReviewThread(ctx, w, collectiveID, agent, callerID, req, rp)
	} else {
		d.postReviewTurn(ctx, w, collectiveID, agent, callerID, req, rp)
	}
}

// openReviewThread creates a new review thread + its opening turn + the
// interaction.executed outbox event in a single transaction.
func (d *Deps) openReviewThread(
	ctx context.Context,
	w http.ResponseWriter,
	collectiveID string,
	agent Agent,
	callerID string,
	req apitypes.InteractRequest,
	rp reviewPayload,
) {
	rp.Topic = strings.TrimSpace(rp.Topic)
	if rp.Topic == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "payload.topic is required when opening a review"})
		return
	}
	if len(rp.Topic) > reviewTopicMaxLen {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: fmt.Sprintf("payload.topic must be ≤ %d chars", reviewTopicMaxLen)})
		return
	}

	// Optional source linkage (ADR-0074 slice 2 — the agent→human handoff). When
	// present it pins the review target to the ask's owner and records the
	// transition. targetPartner defaults to the resolved agent owner; the
	// ask-source path overrides it to the ask's owner (which IS that owner).
	rp.SourceKind = strings.TrimSpace(rp.SourceKind)
	rp.SourceID = strings.TrimSpace(rp.SourceID)
	targetPartner := agent.OwnerPartner
	var transition *transitions.Insert
	if rp.SourceKind != "" || rp.SourceID != "" {
		if rp.SourceKind == "" || rp.SourceID == "" {
			httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "source_kind and source_id must be provided together"})
			return
		}
		if rp.SourceKind != "ask" {
			httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "only source_kind='ask' is supported"})
			return
		}
		if _, err := uuid.Parse(rp.SourceID); err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "source_id must be the ask's interaction id (a UUID)"})
			return
		}
		// Verify the caller IS the ask's asker, and resolve the review target =
		// the ask's owner (the owner of the agent that answered). A non-party (or a
		// non-existent ask) is denied as absent — the same 404 as a missing ask.
		rows, err := d.Interactions.GetAssistantInteraction(ctx, collectiveID, rp.SourceID)
		if err != nil {
			d.Logger.Error("review source lookup failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "source lookup failed"})
			return
		}
		if len(rows) == 0 {
			httpx.RespondJSON(w, http.StatusNotFound, apitypes.InteractResponse{Status: "denied", Reason: "source ask not found"})
			return
		}
		ask := rows[0]
		// Either party may turn the dial: the asker continues with the owner, or
		// the owner steps in with the asker (ADR-0074 owner step-in). The review
		// target is always the OTHER party. NFR10: a non-party sees the same 404
		// as a non-existent source.
		reason := ""
		switch callerID {
		case ask.AskerPartner:
			targetPartner = ask.OwnerPartner
			reason = "asker continued the ask with the human"
		case ask.OwnerPartner:
			targetPartner = ask.AskerPartner
			reason = "owner stepped in to continue the ask"
		default:
			httpx.RespondJSON(w, http.StatusNotFound, apitypes.InteractResponse{Status: "denied", Reason: "source ask not found"})
			return
		}
		// Freeze gate (ADR-0074): a second continuation would fork the chain —
		// the first review is where the conversation lives now.
		if superseded, freezeReason, err := d.Supersession.RungSupersededError(ctx, collectiveID, "ask", rp.SourceID); err != nil {
			d.Logger.Error("ask supersession check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "supersession check failed"})
			return
		} else if superseded {
			httpx.RespondJSON(w, http.StatusConflict, apitypes.InteractResponse{Status: "denied", Reason: freezeReason})
			return
		}
		transition = &transitions.Insert{
			CollectiveID: collectiveID,
			FromKind:     "ask",
			FromID:       rp.SourceID,
			ToKind:       "review",
			Dial:         "handler",
			FromValue:    "agent",
			ToValue:      "human",
			ActorKind:    "partner",
			ActorID:      callerID,
			Reason:       reason,
		}
	}

	// Initiation guard (ADR-0099 §4): opening a thread with a person requires
	// the counterparty be in the caller's visibility set — an introducer edge
	// or a shared ACTIVE project. Turns on existing threads stay party-guarded
	// (postTurnCore); this gates only the open. Fail-closed.
	if targetPartner != "" && targetPartner != callerID {
		visible, err := d.Visibility.VisibleTo(ctx, collectiveID, callerID, targetPartner)
		if err != nil {
			d.Logger.Error("visibility check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "visibility check failed"})
			return
		}
		if !visible {
			httpx.RespondJSON(w, http.StatusForbidden, apitypes.InteractResponse{Status: "denied", Reason: "no active relationship with this member"})
			return
		}
	}

	threadID := uuid.New().String()
	turnID := uuid.New().String()
	outboxID := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)
	if transition != nil {
		transition.ToID = threadID
	}

	resultBody, _ := json.Marshal(map[string]any{
		"thread_id": threadID,
		"turn_id":   turnID,
		"message":   "review thread opened; target Partner will be notified",
	})
	payload, _ := json.Marshal(map[string]any{
		"outbox_id":        outboxID,
		"collective_id":    collectiveID,
		"caller_partner":   callerID,
		"agent_id":         agent.ID,
		"agent_name":       agent.Name,
		"owner_partner":    targetPartner,
		"engagement_level": "review",
		"status":           "opened",
		"request_payload":  req.Payload,
		"response_payload": json.RawMessage(resultBody),
		"occurred_at":      occurredAt,
		"thread_id":        threadID,
		"turn_id":          turnID,
		"topic":            rp.Topic,
	})

	if err := d.Store.OpenThread(ctx, ThreadInsert{
		ThreadID:      threadID,
		CollectiveID:  collectiveID,
		AskerPartner:  callerID,
		TargetPartner: targetPartner,
		AgentID:       agent.ID,
		Topic:         rp.Topic,
		OutboxID:      outboxID,
		TurnID:        turnID,
		Body:          rp.Text,
		SourceKind:    rp.SourceKind,
		SourceID:      rp.SourceID,
		Transition:    transition,
	}, payload); err != nil {
		d.Logger.Error("review open failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "thread open failed"})
		return
	}
	d.Logger.Info("review opened", "thread_id", threadID, "asker", callerID, "target", targetPartner, "agent", agent.Name, "source_kind", rp.SourceKind)
	httpx.RespondJSON(w, http.StatusOK, apitypes.InteractResponse{
		Status:          "ok",
		InteractionID:   outboxID,
		EngagementLevel: "review",
		AgentName:       agent.Name,
		OwnerPartner:    agent.OwnerPartner,
		Result:          resultBody,
		ThreadID:        threadID,
		TurnID:          turnID,
	})
}

// postReviewTurn appends a new turn to an open thread. Authorization: caller
// must be asker or target. ACL access to the underlying agent is NOT
// re-checked — once a thread is open, participants can keep responding even
// if the ACL changed after.
func (d *Deps) postReviewTurn(
	ctx context.Context,
	w http.ResponseWriter,
	collectiveID string,
	agent Agent,
	callerID string,
	req apitypes.InteractRequest,
	rp reviewPayload,
) {
	if _, err := uuid.Parse(rp.ThreadID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "thread_id must be a UUID"})
		return
	}

	// Freeze gate (ADR-0074): a review the dial turned out of (graduated to a
	// consultancy) is read-only — a new turn must not land where nobody is
	// looking. The API tier enforces what the web tier already hides (PR #130).
	if superseded, reason, err := d.Supersession.RungSupersededError(ctx, collectiveID, "review", rp.ThreadID); err != nil {
		d.Logger.Error("review supersession check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "supersession check failed"})
		return
	} else if superseded {
		httpx.RespondJSON(w, http.StatusConflict, apitypes.InteractResponse{Status: "denied", Reason: reason})
		return
	}

	turnID, outboxID, code, reason := d.PostTurnCore(ctx, collectiveID, callerID, rp.ThreadID, agent.ID, agent.Name, rp.Text, req.Payload)
	if code != 0 {
		status := "denied"
		if code >= 500 {
			status = "error"
		}
		httpx.RespondJSON(w, code, apitypes.InteractResponse{Status: status, Reason: reason})
		return
	}
	resultBody, _ := json.Marshal(map[string]any{"thread_id": rp.ThreadID, "turn_id": turnID, "message": "turn posted"})
	httpx.RespondJSON(w, http.StatusOK, apitypes.InteractResponse{
		Status:          "ok",
		InteractionID:   outboxID,
		EngagementLevel: "review",
		AgentName:       agent.Name,
		OwnerPartner:    agent.OwnerPartner,
		Result:          resultBody,
		ThreadID:        rp.ThreadID,
		TurnID:          turnID,
	})
}

// PostTurnCore validates that callerID is a participant of an open thread, then
// appends a turn authored by them in one transaction with the outbox event.
// When expectedAgentID is non-empty it must match the thread's agent (a
// confused-deputy guard for the partner-JWT path); inbound dispatch passes ""
// and trusts the thread's own agent. agentName is the display label for the
// event. Shared by postReviewTurn (partner-JWT) and inbound dispatch (ADR-0038)
// so the turn write has one source of truth. Exported: package main's inbound
// dispatch (internal_dispatch.go) calls it directly since review/consultancy
// weren't extracted when that endpoint was built. Returns
// (turnID, outboxID, httpCode, reason); httpCode 0 means success.
func (d *Deps) PostTurnCore(ctx context.Context, collectiveID, callerID, threadID, expectedAgentID, agentName, text string, requestPayload json.RawMessage) (string, string, int, string) {
	asker, target, agentID, status, err := d.Store.LoadThreadForTurn(ctx, collectiveID, threadID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", http.StatusNotFound, "review thread not found" // silent — don't leak existence
	}
	if err != nil {
		return "", "", http.StatusInternalServerError, "lookup failed"
	}
	// Party guard via the central resolver (ADR-0084/0089). The load above still
	// carries asker/target — they route the turn notification to the other party.
	isParty, err := d.Parties.IsParty(ctx, collectiveID, "review", threadID, callerID)
	if err != nil {
		return "", "", http.StatusInternalServerError, "permission check failed"
	}
	if !isParty {
		return "", "", http.StatusForbidden, "only thread participants can post turns"
	}
	if status != "open" {
		return "", "", http.StatusConflict, "thread is " + status
	}
	if expectedAgentID != "" && agentID != expectedAgentID {
		return "", "", http.StatusBadRequest, "agent_id does not match the thread's agent"
	}

	turnID := uuid.New().String()
	outboxID := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)
	resultBody, _ := json.Marshal(map[string]any{"thread_id": threadID, "turn_id": turnID, "message": "turn posted"})
	otherParty := target
	if callerID == target {
		otherParty = asker
	}
	payload, _ := json.Marshal(map[string]any{
		"outbox_id":        outboxID,
		"collective_id":    collectiveID,
		"caller_partner":   callerID,
		"agent_id":         agentID,
		"agent_name":       agentName,
		"owner_partner":    target, // the agent owner is the thread's target
		"engagement_level": "review",
		"status":           "turn",
		"request_payload":  requestPayload,
		"response_payload": json.RawMessage(resultBody),
		"occurred_at":      occurredAt,
		"thread_id":        threadID,
		"turn_id":          turnID,
		"other_party":      otherParty,
	})

	if err := d.Store.PostTurn(ctx, collectiveID, threadID, turnID, callerID, text, outboxID, payload); err != nil {
		d.Logger.Error("review turn post failed", "err", err)
		return "", "", http.StatusInternalServerError, "turn post failed"
	}
	return turnID, outboxID, 0, ""
}

// --- GET /v1/reviews ---------------------------------------------------------

// handleListReviews's response type and the resolve/get handlers live in
// handlers.go; the summary/turn/detail types above are shared by both files.
