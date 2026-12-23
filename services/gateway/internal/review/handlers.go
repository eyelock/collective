// handlers.go — resolve/list/get for review threads + the consultancy-intent
// capture gesture. Open/turn logic lives in review.go.
package review

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
)

// HandleResolveReview marks a thread resolved. Either asker or target can
// call it. Idempotent: resolving an already-resolved thread returns 409.
//
//	@Summary      Resolve a review thread
//	@Description  Either participant can resolve. Idempotent: returns 409 if already resolved.
//	@Tags         reviews
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Thread UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Failure      409  {object}  map[string]string
//	@Router       /v1/reviews/{id}/resolve [post]
func (d *Deps) HandleResolveReview(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	threadID := r.PathValue("id")
	if _, err := uuid.Parse(threadID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid thread id"})
		return
	}

	asker, target, agentID, agentName, status, err := d.Store.LoadThreadForResolve(r.Context(), collectiveID, threadID)
	// owner_partner on the closing event is the thread's target (the agent owner).
	owner := target
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "review thread not found"})
		return
	}
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	// Party guard via the central resolver (ADR-0084/0089); asker/target from
	// the load still route the resolution notification. Non-party → the same
	// 404 as an absent thread (NFR10).
	isParty, err := d.Parties.IsParty(r.Context(), collectiveID, "review", threadID, callerID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return
	}
	if !isParty {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "review thread not found"})
		return
	}
	if status != "open" {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "thread is " + status})
		return
	}

	outboxID := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)
	otherParty := target
	if callerID == target {
		otherParty = asker
	}
	resultBody, _ := json.Marshal(map[string]any{"thread_id": threadID, "message": "thread resolved"})
	payload, _ := json.Marshal(map[string]any{
		"outbox_id":        outboxID,
		"collective_id":    collectiveID,
		"caller_partner":   callerID,
		"agent_id":         agentID,
		"agent_name":       agentName,
		"owner_partner":    owner,
		"engagement_level": "review",
		"status":           "resolved",
		"request_payload":  json.RawMessage(`{}`),
		"response_payload": json.RawMessage(resultBody),
		"occurred_at":      occurredAt,
		"thread_id":        threadID,
		"other_party":      otherParty,
	})

	affected, err := d.Store.ResolveThread(r.Context(), collectiveID, threadID, callerID, outboxID, payload)
	if err != nil {
		d.Logger.Error("review resolve failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "resolve failed"})
		return
	}
	if affected == 0 {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "thread is no longer open"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "thread_id": threadID})
}

// HandleListReviews lists threads the caller participates in (as asker or
// target). Filterable by ?status=open|resolved|expired.
//
//	@Summary      List review threads
//	@Tags         reviews
//	@Produce      json
//	@Security     BearerAuth
//	@Param        status  query     string  false  "Filter by status: open, resolved, expired"
//	@Success      200     {object}  map[string]interface{}
//	@Router       /v1/reviews [get]
func (d *Deps) HandleListReviews(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	statusFilter := r.URL.Query().Get("status")
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := d.Store.ListReviews(r.Context(), collectiveID, callerID, statusFilter, limit+1, offset)
	if err != nil {
		d.Logger.Error("review list query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	httpx.RespondJSON(w, http.StatusOK, out)
}

// HandleGetReview returns a single review thread with all its turns.
//
//	@Summary      Get a review thread
//	@Tags         reviews
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string        true  "Thread UUID"
//	@Success      200  {object}  reviewDetail
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/reviews/{id} [get]
func (d *Deps) HandleGetReview(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	threadID := r.PathValue("id")
	if _, err := uuid.Parse(threadID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid thread id"})
		return
	}
	summary, err := d.Store.GetReview(r.Context(), collectiveID, threadID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "review thread not found"})
		return
	}
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if callerID != summary.AskerPartner && callerID != summary.TargetPartner {
		// Silent denial — don't leak existence to non-participants.
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "review thread not found"})
		return
	}

	turns, err := d.Store.ListTurns(r.Context(), threadID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "turns query failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, reviewDetail{ReviewThreadSummary: summary, Turns: turns})
}

// consultancyIntentRequest is the POST /v1/consultancies body — the
// consultancy-INTENT capture gesture ("I would have liked consultancy here"),
// distinct from the consultancy engagement itself (internal/consultancy).
type consultancyIntentRequest struct {
	AgentID       string `json:"agent_id,omitempty"`
	UseCase       string `json:"use_case"`
	ExpectedValue string `json:"expected_value,omitempty"`
}

// HandleConsultancyIntent captures a "I would have liked consultancy here" gesture.
//
//	@Summary      Record consultancy intent
//	@Description  Records that a Partner wanted consultancy but didn't proceed. No invocation or billing — pure product feedback signal.
//	@Tags         consultancy
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      consultancyIntentRequest  true  "Intent payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Router       /v1/consultancies [post]
func (d *Deps) HandleConsultancyIntent(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	var req consultancyIntentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.UseCase = strings.TrimSpace(req.UseCase)
	if req.UseCase == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "use_case is required"})
		return
	}
	var agentID *string
	if req.AgentID != "" {
		if _, err := uuid.Parse(req.AgentID); err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "agent_id must be a UUID"})
			return
		}
		agentID = &req.AgentID
	}
	var expectedOpt *string
	if req.ExpectedValue != "" {
		expectedOpt = &req.ExpectedValue
	}
	intentID, err := d.Store.InsertConsultancyIntent(r.Context(), collectiveID, callerID, agentID, expectedOpt, req.UseCase)
	if err != nil {
		d.Logger.Error("consultancy intent insert failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "insert failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "intent_id": intentID})
}
