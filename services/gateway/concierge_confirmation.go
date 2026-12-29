// ADR-0168 — a consent gate on Concierge-discovered agents.
//
// The front-door /v1/concierge/chat tool loop (ADR-0061) can discover-then-invoke a
// Partner's agent before the requester ever sees who they're about to talk
// to. When the concierge's own `interact` tool is about to dispatch
// engagement_level=assistant to an agent the requester doesn't own, it calls
// POST /v1/concierge/confirmations first instead of going straight to
// /v1/interactions. A self-owned or collective-owned (ADR-0094 exemption, same
// as FR31) agent, or one already confirmed earlier in this conversation,
// needs no gate and the caller proceeds straight to /v1/interactions as today.
// Otherwise a pending row is parked and the concierge surfaces a visible
// confirm/decline card instead of a reply:
//
//	POST /v1/concierge/confirmations             check-or-create a pending
//	                                              hand-off confirmation
//	POST /v1/concierge/confirmations/{id}/confirm requester confirms — the
//	                                              gateway invokes the agent
//	                                              synchronously and returns
//	                                              the real result
//	POST /v1/concierge/confirmations/{id}/decline requester declines —
//	                                              terminal, agent never runs
//
// Authority is the requester's own identity (requester_partner == caller) —
// this is requester-consent, not owner-consent (contrast FR31/ADR-0054,
// where the decider is the agent's owner). Deliberately not layered onto
// pending_interactions: different decider, different lifecycle (short TTL,
// no notifier, no cross-session durability — see the migration comment).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/pending"
)

// ConfirmationCheckRequest is the body of POST /v1/concierge/confirmations.
type ConfirmationCheckRequest struct {
	AgentID         string          `json:"agent_id"`
	ConversationID  string          `json:"conversation_id"`
	EngagementLevel string          `json:"engagement_level"`
	Payload         json.RawMessage `json:"payload"`
}

// ConfirmationCheckResponse tells the concierge whether the hand-off may
// proceed straight to /v1/interactions (NeedsConfirmation=false) or must pause
// for the requester (NeedsConfirmation=true, with the card fields to render).
type ConfirmationCheckResponse struct {
	NeedsConfirmation  bool   `json:"needs_confirmation"`
	ConfirmationID     string `json:"confirmation_id,omitempty"`
	AgentName          string `json:"agent_name,omitempty"`
	AgentOwnerUsername string `json:"agent_owner_username,omitempty"`
	Teaser             string `json:"teaser,omitempty"`
}

// ConfirmationDecisionResponse is the body of the confirm/decline endpoints.
// On confirm, Result/Safeguards carry the real invocation outcome — the same
// shape apitypes.InteractResponse uses, so the web layer's existing parsing applies.
type ConfirmationDecisionResponse struct {
	Status        string               `json:"status"`
	Reason        string               `json:"reason,omitempty"`
	AgentName     string               `json:"agent_name,omitempty"`
	OwnerUsername string               `json:"owner_username,omitempty"`
	Result        json.RawMessage      `json:"result,omitempty"`
	Safeguards    *apitypes.Safeguards `json:"safeguards,omitempty"`
}

// handleCheckConfirmation — the concierge's interact tool calls this before
// dispatching engagement_level=assistant. Fail-closed by construction: no
// row means no confirmation exists, so the caller MUST treat an error
// response as "needs confirmation" (never silently proceeds to /v1/interactions
// on a broken check — see chat.ts's checkAgentConfirmation).
//
//	@Summary      Check or create a discovery consent gate (ADR-0168)
//	@Tags         concierge
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      ConfirmationCheckRequest  true  "Hand-off being proposed"
//	@Success      200   {object}  ConfirmationCheckResponse
//	@Router       /v1/concierge/confirmations [post]
func (s *server) handleCheckConfirmation(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, ConfirmationDecisionResponse{Status: "error", Reason: "no caller identity"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	collectiveSlug := authctx.CollectiveSlug(r.Context())

	var req ConfirmationCheckRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, ConfirmationDecisionResponse{Status: "denied", Reason: "invalid JSON body: " + err.Error()})
		return
	}
	if req.AgentID == "" || req.ConversationID == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, ConfirmationDecisionResponse{Status: "denied", Reason: "missing agent_id or conversation_id"})
		return
	}
	if req.EngagementLevel == "" {
		req.EngagementLevel = "assistant"
	}
	// A confirmed hand-off is answered synchronously: assistant is the only
	// level the Concierge gates (ADR-0168).
	req.EngagementLevel = strings.ToLower(req.EngagementLevel)
	if req.EngagementLevel != "assistant" {
		httpx.RespondJSON(w, http.StatusBadRequest, ConfirmationDecisionResponse{Status: "denied", Reason: "invalid engagement_level"})
		return
	}
	if !validConversationID(req.ConversationID) {
		httpx.RespondJSON(w, http.StatusBadRequest, ConfirmationDecisionResponse{Status: "denied", Reason: "invalid conversation_id"})
		return
	}

	// The payload is stored and later recorded as the interaction's input, so it
	// meets the same rule as POST /v1/interactions.
	if !validPayloadConversationID(req.Payload) {
		httpx.RespondJSON(w, http.StatusBadRequest, ConfirmationDecisionResponse{Status: "denied", Reason: "conversation_id is not a valid UUID"})
		return
	}

	ctx := r.Context()
	ar, err := s.registry.ResolveAccess(ctx, collectiveSlug, req.AgentID, callerID)
	if err != nil {
		s.logger.Error("confirmation check: registry resolve failed", "err", err)
		httpx.RespondJSON(w, http.StatusBadGateway, ConfirmationDecisionResponse{Status: "error", Reason: "registry unreachable"})
		return
	}
	if !ar.Access.Allowed || !levelAllows(ar.Access.Level, req.EngagementLevel) {
		// Not this gate's concern — let the real /v1/interactions call 403 as
		// normal; no pending row, no card, nothing to confirm.
		httpx.RespondJSON(w, http.StatusOK, ConfirmationCheckResponse{NeedsConfirmation: false})
		return
	}
	// Self-owned or collective-owned (ADR-0094, same exemption FR31 uses):
	// no third party to be surprised about.
	if ar.Agent.OwnerScope == "collective" || ar.Agent.OwnerPartner == callerID {
		httpx.RespondJSON(w, http.StatusOK, ConfirmationCheckResponse{NeedsConfirmation: false})
		return
	}

	if existing, err := s.confirmations.FindActive(ctx, collectiveID, req.ConversationID, req.AgentID, callerID); err != nil {
		s.logger.Error("confirmation lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, ConfirmationDecisionResponse{Status: "error", Reason: "lookup failed"})
		return
	} else if existing != nil {
		if existing.Status == "confirmed" {
			httpx.RespondJSON(w, http.StatusOK, ConfirmationCheckResponse{NeedsConfirmation: false})
			return
		}
		// Still pending from an earlier turn this same conversation — hand
		// back the same card rather than parking a duplicate row.
		httpx.RespondJSON(w, http.StatusOK, ConfirmationCheckResponse{
			NeedsConfirmation:  true,
			ConfirmationID:     existing.ID,
			AgentName:          existing.AgentName,
			AgentOwnerUsername: existing.AgentOwnerUsername,
			Teaser:             existing.Teaser,
		})
		return
	}

	snapshot, err := json.Marshal(ar.Agent)
	if err != nil {
		s.logger.Error("agent snapshot marshal failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, ConfirmationDecisionResponse{Status: "error", Reason: "snapshot failed"})
		return
	}
	reqPayload := req.Payload
	if len(reqPayload) == 0 {
		reqPayload = json.RawMessage(`{}`)
	}
	teaser := agentTeaser(ar.Agent)
	id := uuid.New().String()
	err = s.confirmations.Create(ctx, confirmationInsert{
		ID:                 id,
		CollectiveID:       collectiveID,
		ConversationID:     req.ConversationID,
		RequesterPartner:   callerID,
		AgentID:            req.AgentID,
		AgentName:          ar.Agent.Name,
		AgentOwnerUsername: ar.Agent.OwnerUsername,
		Teaser:             teaser,
		EngagementLevel:    req.EngagementLevel,
		RequestPayload:     reqPayload,
		AgentSnapshot:      snapshot,
	})
	if err != nil {
		s.logger.Error("confirmation create failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, ConfirmationDecisionResponse{Status: "error", Reason: "create failed"})
		return
	}
	s.logger.Info("discovery hand-off parked for confirmation", "confirmation_id", id, "requester", callerID, "agent", ar.Agent.Name, "owner", ar.Agent.OwnerUsername)
	httpx.RespondJSON(w, http.StatusOK, ConfirmationCheckResponse{
		NeedsConfirmation:  true,
		ConfirmationID:     id,
		AgentName:          ar.Agent.Name,
		AgentOwnerUsername: ar.Agent.OwnerUsername,
		Teaser:             teaser,
	})
}

// maxConversationIDLen bounds the caller-supplied ADR-0078 grouping key.
const maxConversationIDLen = 128

func validConversationID(id string) bool {
	return len(id) <= maxConversationIDLen && strings.IndexFunc(id, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// agentTeaser builds the one-line capability blurb the confirm card shows.
// Deliberately just the agent's own published description, not a live probe
// result — ADR-0168 open question 3 leans toward this simplicity; a stale
// teaser is a cosmetic cost, not a correctness one, since confirming always
// replays the exact stored payload regardless of what the teaser said.
func agentTeaser(agent registryAgent) string {
	if agent.Description == "" {
		return "This looks like a job for " + agent.Name + "."
	}
	return agent.Description
}

// handleConfirmHandoff — the requester confirms; the gateway runs the agent
// with the stored payload, under the same access, approval and runtime rules as
// POST /v1/interactions, and returns the real result.
//
//	@Summary      Confirm a discovery hand-off (ADR-0168)
//	@Tags         concierge
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Pending confirmation UUID"
//	@Success      200  {object}  ConfirmationDecisionResponse
//	@Failure      403  {object}  ConfirmationDecisionResponse  "access denied"
//	@Failure      404  {object}  ConfirmationDecisionResponse
//	@Failure      409  {object}  ConfirmationDecisionResponse  "no longer pending or expired"
//	@Router       /v1/concierge/confirmations/{id}/confirm [post]
func (s *server) handleConfirmHandoff(w http.ResponseWriter, r *http.Request) {
	s.decideHandoff(w, r, "confirm")
}

// handleDeclineHandoff — the requester declines; terminal, the agent never runs.
//
//	@Summary      Decline a discovery hand-off (ADR-0168)
//	@Tags         concierge
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Pending confirmation UUID"
//	@Success      200  {object}  ConfirmationDecisionResponse
//	@Failure      404  {object}  ConfirmationDecisionResponse
//	@Failure      409  {object}  ConfirmationDecisionResponse  "no longer pending or expired"
//	@Router       /v1/concierge/confirmations/{id}/decline [post]
func (s *server) handleDeclineHandoff(w http.ResponseWriter, r *http.Request) {
	s.decideHandoff(w, r, "decline")
}

func (s *server) decideHandoff(w http.ResponseWriter, r *http.Request, action string) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, ConfirmationDecisionResponse{Status: "error", Reason: "no caller identity"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	collectiveSlug := authctx.CollectiveSlug(r.Context())
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, ConfirmationDecisionResponse{Status: "denied", Reason: "invalid confirmation id"})
		return
	}

	ctx := r.Context()
	rec, err := s.confirmations.LoadForDecision(ctx, collectiveID, id)
	if err != nil {
		s.logger.Error("confirmation load failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, ConfirmationDecisionResponse{Status: "error", Reason: "lookup failed"})
		return
	}
	if rec == nil {
		httpx.RespondJSON(w, http.StatusNotFound, ConfirmationDecisionResponse{Status: "denied", Reason: "confirmation not found or expired"})
		return
	}
	// Requester-only — this is the human who asked, not the agent owner.
	if rec.RequesterPartner != callerID {
		httpx.RespondJSON(w, http.StatusNotFound, ConfirmationDecisionResponse{Status: "denied", Reason: "confirmation not found or expired"})
		return
	}
	if rec.Status != "pending" {
		httpx.RespondJSON(w, http.StatusConflict, ConfirmationDecisionResponse{Status: "denied", Reason: "confirmation is " + rec.Status})
		return
	}

	if action == "decline" {
		s.declineHandoff(ctx, w, collectiveID, *rec)
		return
	}
	s.confirmHandoff(ctx, w, collectiveID, collectiveSlug, *rec)
}

func (s *server) declineHandoff(ctx context.Context, w http.ResponseWriter, collectiveID string, rec confirmationRecord) {
	affected, err := s.confirmations.Decline(ctx, collectiveID, rec.ID, rec.RequesterPartner)
	if err != nil {
		s.logger.Error("decline transition failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, ConfirmationDecisionResponse{Status: "error", Reason: "decline failed"})
		return
	}
	if affected == 0 {
		httpx.RespondJSON(w, http.StatusConflict, ConfirmationDecisionResponse{Status: "denied", Reason: "confirmation is no longer pending"})
		return
	}
	s.logger.Info("discovery hand-off declined", "confirmation_id", rec.ID, "requester", rec.RequesterPartner)
	httpx.RespondJSON(w, http.StatusOK, ConfirmationDecisionResponse{
		Status:        "declined",
		AgentName:     rec.AgentName,
		OwnerUsername: rec.AgentOwnerUsername,
	})
}

func (s *server) confirmHandoff(ctx context.Context, w http.ResponseWriter, collectiveID, collectiveSlug string, rec confirmationRecord) {
	var agent registryAgent
	if err := json.Unmarshal(rec.AgentSnapshot, &agent); err != nil {
		s.logger.Error("agent snapshot unmarshal failed", "err", err, "confirmation_id", rec.ID)
		httpx.RespondJSON(w, http.StatusInternalServerError, ConfirmationDecisionResponse{Status: "error", Reason: "corrupt agent snapshot"})
		return
	}

	// A row may have been parked before this rule; refuse it while still pending.
	if !validPayloadConversationID(rec.RequestPayload) {
		httpx.RespondJSON(w, http.StatusBadRequest, ConfirmationDecisionResponse{Status: "denied", Reason: "conversation_id is not a valid UUID"})
		return
	}

	// Access is checked again now: a grant may have changed since the proposal.
	ar, err := s.registry.ResolveAccess(ctx, collectiveSlug, rec.AgentID, rec.RequesterPartner)
	if errors.Is(err, errAgentNotFound) {
		httpx.RespondJSON(w, http.StatusNotFound, ConfirmationDecisionResponse{Status: "denied", Reason: "agent not found"})
		return
	}
	if err != nil {
		s.logger.Error("confirm: registry resolve failed", "err", err)
		httpx.RespondJSON(w, http.StatusBadGateway, ConfirmationDecisionResponse{Status: "error", Reason: "registry unreachable"})
		return
	}
	if !ar.Access.Allowed {
		httpx.RespondJSON(w, http.StatusForbidden, ConfirmationDecisionResponse{Status: "denied", Reason: ar.Access.Reason})
		return
	}
	if !levelAllows(ar.Access.Level, rec.EngagementLevel) {
		httpx.RespondJSON(w, http.StatusForbidden, ConfirmationDecisionResponse{Status: "denied", Reason: reasonBoundedOnly})
		return
	}
	// The snapshot pins what was proposed; who owns the agent, whether it waits
	// for them and where it runs are as they stand now.
	agent.OwnerScope, agent.OwnerPartner = ar.Agent.OwnerScope, ar.Agent.OwnerPartner
	agent.RequiresApproval, agent.RuntimeURL = ar.Agent.RequiresApproval, ar.Agent.RuntimeURL

	affected, err := s.confirmations.Confirm(ctx, collectiveID, rec.ID, rec.RequesterPartner)
	if err != nil {
		s.logger.Error("confirm transition failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, ConfirmationDecisionResponse{Status: "error", Reason: "confirm failed"})
		return
	}
	if affected == 0 {
		httpx.RespondJSON(w, http.StatusConflict, ConfirmationDecisionResponse{Status: "denied", Reason: "confirmation is no longer pending"})
		return
	}

	req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: rec.EngagementLevel, Payload: rec.RequestPayload}
	if needsOwnerApproval(agent) {
		_, _, err := s.park(ctx, collectiveID, agent, rec.RequesterPartner, req)
		if errors.Is(err, pending.ErrOwnerDeactivated) {
			httpx.RespondJSON(w, http.StatusOK, ConfirmationDecisionResponse{
				Status: forums.StatusNotTakingRequests, Reason: reasonNotTakingRequests,
				AgentName: agent.Name, OwnerUsername: agent.OwnerUsername,
			})
			return
		}
		if err != nil {
			s.logger.Error("park for approval failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, ConfirmationDecisionResponse{Status: "error", Reason: "park failed"})
			return
		}
		// No result: there is no reply until the owner approves.
		httpx.RespondJSON(w, http.StatusOK, ConfirmationDecisionResponse{
			Status:        "pending_approval",
			Reason:        "waiting for the agent owner's approval",
			AgentName:     agent.Name,
			OwnerUsername: agent.OwnerUsername,
		})
		return
	}
	run := s.runAgent(ctx, agentRun{
		CollectiveID: collectiveID, CollectiveSlug: collectiveSlug, CallerID: rec.RequesterPartner,
		Agent: agent, Req: req,
	})
	result, invocationStatus, reason := run.Result, run.Status, run.Reason
	safeguards, llmResp := run.Safeguards, run.Usage

	// emitOutbox also records the model usage (one llm.usage event per call).
	recordCtx, done := recordContext(ctx)
	defer done()
	_, err = s.emitOutbox(recordCtx, collectiveID, "interaction.executed", agent, rec.RequesterPartner, req, result, invocationStatus, safeguards, llmResp)
	if err != nil {
		s.logger.Error("outbox emit failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, ConfirmationDecisionResponse{Status: "error", Reason: "outbox write failed"})
		return
	}
	s.logger.Info("discovery hand-off confirmed", "confirmation_id", rec.ID, "requester", rec.RequesterPartner, "agent", agent.Name, "status", invocationStatus)
	httpx.RespondJSON(w, http.StatusOK, ConfirmationDecisionResponse{
		Status:        invocationStatus,
		Reason:        reason,
		AgentName:     agent.Name,
		OwnerUsername: agent.OwnerUsername,
		Result:        result,
		Safeguards:    safeguards,
	})
}
