// FR31 — interaction approval gate (ADR-0054).
//
// When an agent is marked requires_approval, a qualifying assistant /
// Partner-runtime interaction is NOT invoked. handleInteract parks it as a
// pending_interactions row (status pending_approval), returns 202 with a
// pending interaction_id, and the notifier projects "pending your approval" to
// the owner. The owner then:
//
//	POST /v1/interactions/{id}/approve  → the gateway re-invokes the agent
//	                                      synchronously, records the real
//	                                      interaction, transitions to approved.
//	POST /v1/interactions/{id}/stop     → terminal; transitions to stopped,
//	                                      notifies the caller.
//	GET  /v1/interactions?status=pending_approval → the owner's pending queue.
//
// Authority is agent ownership (pending.owner_partner == caller), not an RBAC
// slug — consistent with review/consultancy. The agent's invoke config is
// snapshotted at park time (ADR-0054 §4) because approve runs under the owner's
// JWT and can't re-resolve the original caller's access.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/pending"
)

// parkForApproval defers a gated interaction. Called from handleInteract's
// default arm (assistant / runtime) when ar.Agent.RequiresApproval is set,
// after resolveAccess passes and before any invocation.
func (s *server) parkForApproval(
	ctx context.Context,
	w http.ResponseWriter,
	collectiveID string,
	ar *registryAccessResponse,
	callerID string,
	req apitypes.InteractRequest,
) {
	pendingID := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)

	reqPayload := req.Payload
	if len(reqPayload) == 0 {
		reqPayload = json.RawMessage(`{}`)
	}
	snapshot, err := json.Marshal(ar.Agent)
	if err != nil {
		s.logger.Error("agent snapshot marshal failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "snapshot failed"})
		return
	}

	// response_payload carries pending_id so the notifier (which routes off
	// interactions.response_payload) can address the owner without a DB lookup.
	resultBody, _ := json.Marshal(map[string]any{
		"pending_id": pendingID,
		"message":    "interaction pending the agent owner's approval",
	})
	payload := s.gateEvent(pendingID, collectiveID, callerID, ar.Agent, ar.Agent.OwnerPartner,
		req.EngagementLevel, "pending_approval", reqPayload, resultBody, occurredAt)

	ins := pending.InteractionInsert{
		ID:              pendingID,
		CollectiveID:    collectiveID,
		AgentID:         ar.Agent.ID,
		AgentName:       ar.Agent.Name,
		CallerPartner:   callerID,
		OwnerPartner:    ar.Agent.OwnerPartner,
		EngagementLevel: req.EngagementLevel,
		RequestPayload:  reqPayload,
		AgentSnapshot:   snapshot,
	}
	if err := s.pending.Park(ctx, ins, payload); err != nil {
		s.logger.Error("park for approval failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "park failed"})
		return
	}
	s.logger.Info("interaction parked for approval", "pending_id", pendingID, "caller", callerID, "owner", ar.Agent.OwnerPartner, "agent", ar.Agent.Name)

	// 202 Accepted — the agent has not run; the owner must approve first.
	httpx.RespondJSON(w, http.StatusAccepted, apitypes.InteractResponse{
		Status:          "pending_approval",
		InteractionID:   pendingID,
		EngagementLevel: req.EngagementLevel,
		AgentName:       ar.Agent.Name,
		OwnerPartner:    ar.Agent.OwnerPartner,
		Result:          resultBody,
	})
}

// handleApproveInteraction — owner approves a pending interaction; the gateway
// re-invokes the agent synchronously and records the real interaction.
//
//	@Summary      Approve pending interaction
//	@Description  Agent owner approves a parked interaction. The gateway re-invokes the agent synchronously and returns the result.
//	@Tags         interactions
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Pending interaction UUID"
//	@Success      200  {object}  apitypes.InteractResponse
//	@Failure      404  {object}  apitypes.InteractResponse
//	@Failure      409  {object}  apitypes.InteractResponse  "interaction is no longer pending"
//	@Router       /v1/interactions/{id}/approve [post]
func (s *server) handleApproveInteraction(w http.ResponseWriter, r *http.Request) {
	s.decideInteraction(w, r, "approve")
}

// handleStopInteraction — owner stops a pending interaction (terminal).
//
//	@Summary      Stop pending interaction
//	@Description  Agent owner cancels a parked interaction without invoking the agent. Terminal — the caller is notified.
//	@Tags         interactions
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Pending interaction UUID"
//	@Success      200  {object}  apitypes.InteractResponse
//	@Failure      404  {object}  apitypes.InteractResponse
//	@Failure      409  {object}  apitypes.InteractResponse  "interaction is no longer pending"
//	@Router       /v1/interactions/{id}/stop [post]
func (s *server) handleStopInteraction(w http.ResponseWriter, r *http.Request) {
	s.decideInteraction(w, r, "stop")
}

// decideInteraction is the shared body for approve/stop: load the pending row,
// enforce ownership + pending_approval state, then either re-invoke (approve)
// or close it out (stop).
func (s *server) decideInteraction(w http.ResponseWriter, r *http.Request, action string) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "no caller identity"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	collectiveSlug := authctx.CollectiveSlug(r.Context())
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "invalid interaction id"})
		return
	}

	ctx := r.Context()
	rec, err := s.pending.LoadForDecision(ctx, collectiveID, id)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, apitypes.InteractResponse{Status: "denied", Reason: "pending interaction not found"})
		return
	}
	if err != nil {
		s.logger.Error("pending load failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "lookup failed"})
		return
	}
	// Ownership = authority. Non-owners get a silent 404 (don't leak existence).
	if rec.OwnerPartner != callerID {
		httpx.RespondJSON(w, http.StatusNotFound, apitypes.InteractResponse{Status: "denied", Reason: "pending interaction not found"})
		return
	}
	if rec.Status != "pending_approval" {
		httpx.RespondJSON(w, http.StatusConflict, apitypes.InteractResponse{Status: "denied", Reason: "interaction is " + rec.Status})
		return
	}

	if action == "stop" {
		s.stopPending(ctx, w, rec)
		return
	}
	s.approvePending(ctx, w, collectiveID, collectiveSlug, rec)
}

// approvePending re-invokes the agent for a pending interaction and records the
// real interaction.executed event, transitioning the row to approved.
func (s *server) approvePending(ctx context.Context, w http.ResponseWriter, collectiveID, collectiveSlug string, rec pending.Record) {
	var agent registryAgent
	if err := json.Unmarshal(rec.AgentSnapshot, &agent); err != nil {
		s.logger.Error("agent snapshot unmarshal failed", "err", err, "pending_id", rec.ID)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "corrupt agent snapshot"})
		return
	}

	resultOutboxID := uuid.New().String()
	result, status, safeguards, llmResp := s.invokeForApproval(ctx, collectiveID, collectiveSlug, rec, agent, resultOutboxID)

	// pending_id rides in the response_payload so the notifier routes the
	// "approved" notification to the original caller.
	resultWithMarker := mergePendingID(result, rec.ID)
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)
	payload := s.gateEvent(resultOutboxID, collectiveID, rec.CallerPartner, agent, agent.OwnerPartner,
		rec.EngagementLevel, status, rec.RequestPayload, resultWithMarker, occurredAt)

	affected, err := s.pending.Approve(ctx, collectiveID, rec.ID, rec.OwnerPartner, resultOutboxID, payload)
	if err != nil {
		s.logger.Error("approve transition failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "approve failed"})
		return
	}
	if affected == 0 {
		httpx.RespondJSON(w, http.StatusConflict, apitypes.InteractResponse{Status: "denied", Reason: "interaction is no longer pending"})
		return
	}
	s.logger.Info("interaction approved", "pending_id", rec.ID, "owner", rec.OwnerPartner, "status", status)
	if llmResp != nil {
		s.emitLLMUsage(ctx, collectiveID, resultOutboxID, agent, rec.CallerPartner, occurredAt, llmResp)
	}
	httpx.RespondJSON(w, http.StatusOK, apitypes.InteractResponse{
		Status:          status,
		InteractionID:   resultOutboxID,
		EngagementLevel: rec.EngagementLevel,
		AgentName:       agent.Name,
		OwnerPartner:    agent.OwnerPartner,
		Result:          result,
		Safeguards:      safeguards,
	})
}

// stopPending closes a pending interaction out without invoking the agent.
func (s *server) stopPending(ctx context.Context, w http.ResponseWriter, rec pending.Record) {
	outboxID := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)
	agent := registryAgent{ID: rec.AgentID, Name: rec.AgentName, OwnerPartner: rec.OwnerPartner}
	resultBody, _ := json.Marshal(map[string]any{
		"pending_id": rec.ID,
		"message":    "interaction stopped by the agent owner",
	})
	payload := s.gateEvent(outboxID, rec.CollectiveID, rec.CallerPartner, agent, rec.OwnerPartner,
		rec.EngagementLevel, "stopped", rec.RequestPayload, resultBody, occurredAt)

	affected, err := s.pending.Stop(ctx, rec.CollectiveID, rec.ID, rec.OwnerPartner, outboxID, payload)
	if err != nil {
		s.logger.Error("stop transition failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "stop failed"})
		return
	}
	if affected == 0 {
		httpx.RespondJSON(w, http.StatusConflict, apitypes.InteractResponse{Status: "denied", Reason: "interaction is no longer pending"})
		return
	}
	s.logger.Info("interaction stopped", "pending_id", rec.ID, "owner", rec.OwnerPartner)
	httpx.RespondJSON(w, http.StatusOK, apitypes.InteractResponse{
		Status:          "stopped",
		InteractionID:   outboxID,
		EngagementLevel: rec.EngagementLevel,
		AgentName:       rec.AgentName,
		OwnerPartner:    rec.OwnerPartner,
		Result:          resultBody,
	})
}

// invokeForApproval runs the resolved agent down the same fork handleInteract
// would have taken (Partner-runtime vs local), returning the result payload,
// the interaction status, and the assistant safeguards envelope (if any).
func (s *server) invokeForApproval(ctx context.Context, collectiveID, collectiveSlug string, rec pending.Record, agent registryAgent, resultOutboxID string) (json.RawMessage, string, *apitypes.Safeguards, *LLMResponse) {
	ireq := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: rec.EngagementLevel, Payload: rec.RequestPayload}

	var result json.RawMessage
	var status string
	var llmResp *LLMResponse
	if agent.RuntimeURL != "" {
		inv := buildInvokeRequest(collectiveID, collectiveSlug, rec.CallerPartner, "", resultOutboxID, agent, ireq)
		ir, st, err := s.runtime.Invoke(ctx, agent.RuntimeURL, inv, 0)
		if err != nil {
			s.logger.Warn("partner runtime invoke non-ok (approve)", "agent", agent.Name, "status", st, "err", err)
		}
		status = st
		if status == "ok" {
			result = runtimeResponsePayload(ir, agent.ResponseField)
		} else {
			result, _ = json.Marshal(map[string]any{"error": "partner runtime unavailable", "runtime_status": status})
		}
	} else {
		resolved := s.resolveLLM(ctx, agent, collectiveID, rec.CallerPartner, "")
		skillsContext := s.composeSkillsContext(ctx, agent.ID, collectiveSlug)
		result, status, llmResp = invokeAgent(ctx, s.llm, s.logger, agent, rec.RequestPayload, resolved, skillsContext)
		// The result goes to the caller, so it is worded for them.
		result, _ = s.explainSetupGap(ctx, agent, collectiveID, collectiveSlug, rec.CallerPartner, resolved, result, status)
	}

	var safeguards *apitypes.Safeguards
	if rec.EngagementLevel == "assistant" && status == "ok" {
		sg := applySafeguards(agent)
		safeguards = &sg
	}
	return result, status, safeguards, llmResp
}

// handleListPendingInteractions lists interactions awaiting the caller's approval (as agent owner).
//
//	@Summary      List pending interactions
//	@Description  Returns interactions in status=pending_approval for agents owned by the caller.
//	@Tags         interactions
//	@Produce      json
//	@Security     BearerAuth
//	@Param        status  query     string  false  "Must be 'pending_approval' (only supported value)"
//	@Success      200     {object}  map[string]interface{}
//	@Router       /v1/interactions [get]
func (s *server) handleListPendingInteractions(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	// Only the pending_approval queue is supported today (FR31); guard so the
	// route's contract is explicit rather than silently returning everything.
	if status := r.URL.Query().Get("status"); status != "" && status != "pending_approval" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "only status=pending_approval is supported"})
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.pending.ListPendingForOwner(r.Context(), collectiveID, callerID, limit+1, offset)
	if err != nil {
		s.logger.Error("pending list query failed", "err", err)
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

// gateEvent builds the interaction.executed outbox payload for a gate event.
// Same envelope as consultancyEvent; the response_payload carries pending_id so
// the notifier can route off interactions.response_payload (no DB lookup).
func (s *server) gateEvent(outboxID, collectiveID, callerID string, agent registryAgent, ownerPartner, engagementLevel, status string, requestPayload, responsePayload json.RawMessage, occurredAt string) []byte {
	out, _ := json.Marshal(map[string]any{
		"outbox_id":        outboxID,
		"collective_id":    collectiveID,
		"caller_partner":   callerID,
		"agent_id":         agent.ID,
		"agent_name":       agent.Name,
		"owner_partner":    ownerPartner,
		"engagement_level": engagementLevel,
		"status":           status,
		"request_payload":  requestPayload,
		"response_payload": responsePayload,
		"occurred_at":      occurredAt,
	})
	return out
}

// mergePendingID layers pending_id onto an agent result object (mirrors how
// runtimeResponsePayload layers platform fields), so the notifier can address
// the caller off the response_payload. Pure.
func mergePendingID(result json.RawMessage, pendingID string) json.RawMessage {
	m := map[string]any{}
	if len(result) > 0 {
		_ = json.Unmarshal(result, &m)
	}
	m["pending_id"] = pendingID
	b, _ := json.Marshal(m)
	return b
}
