// FR31 — interaction approval gate (ADR-0054).
//
// When an agent is marked requires_approval, a qualifying assistant /
// Partner-runtime interaction is NOT invoked. handleInteract parks it as a
// pending_interactions row (status pending_approval), returns 202 with a
// pending interaction_id, and the notifier projects "pending your approval" to
// the owner. The owner then:
//
//	POST /v1/interactions/{id}/approve  → transitions to approved, then the
//	                                      gateway re-invokes the agent
//	                                      synchronously and records the real
//	                                      interaction (ADR-0197).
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
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/pending"
)

// parkForApproval defers a gated interaction and answers 202. Called from
// handleInteract's default arm after the access checks and before any run.
func (s *server) parkForApproval(
	ctx context.Context,
	w http.ResponseWriter,
	collectiveID string,
	ar *registryAccessResponse,
	callerID string,
	req apitypes.InteractRequest,
) {
	pendingID, resultBody, err := s.park(ctx, collectiveID, ar.Agent, callerID, req)
	if errors.Is(err, pending.ErrOwnerDeactivated) {
		_, _ = s.emitOutbox(ctx, collectiveID, "interaction.denied", ar.Agent, callerID, req, nil, "denied:"+reasonNotTakingRequests, nil, nil)
		// Its own status on a 200: clients word "denied" or a 403 as "no match"
		// and other codes as an outage, and the caller has to be told this.
		httpx.RespondJSON(w, http.StatusOK, apitypes.InteractResponse{
			Status: forums.StatusNotTakingRequests, Reason: reasonNotTakingRequests,
			EngagementLevel: req.EngagementLevel, AgentName: ar.Agent.Name,
		})
		return
	}
	if err != nil {
		s.logger.Error("park for approval failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "park failed"})
		return
	}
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

// park puts a run in the agent owner's approval queue.
func (s *server) park(ctx context.Context, collectiveID string, agent registryAgent, callerID string, req apitypes.InteractRequest) (string, json.RawMessage, error) {
	pendingID := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)

	reqPayload := req.Payload
	if len(reqPayload) == 0 {
		reqPayload = json.RawMessage(`{}`)
	}
	snapshot, err := json.Marshal(agent)
	if err != nil {
		return "", nil, fmt.Errorf("agent snapshot: %w", err)
	}

	// response_payload carries pending_id so the notifier (which routes off
	// interactions.response_payload) can address the owner without a DB lookup.
	resultBody, _ := json.Marshal(map[string]any{
		"pending_id": pendingID,
		"message":    "interaction pending the agent owner's approval",
	})
	payload := s.gateEvent(pendingID, collectiveID, callerID, agent, agent.OwnerPartner,
		req.EngagementLevel, "pending_approval", reqPayload, resultBody, occurredAt)

	ins := pending.InteractionInsert{
		ID:              pendingID,
		CollectiveID:    collectiveID,
		AgentID:         agent.ID,
		AgentName:       agent.Name,
		CallerPartner:   callerID,
		OwnerPartner:    agent.OwnerPartner,
		EngagementLevel: req.EngagementLevel,
		RequestPayload:  reqPayload,
		AgentSnapshot:   snapshot,
	}
	if err := s.pending.Park(ctx, ins, payload); err != nil {
		return "", nil, err
	}
	s.logger.Info("interaction parked for approval", "pending_id", pendingID, "caller", callerID, "owner", agent.OwnerPartner, "agent", agent.Name)
	return pendingID, resultBody, nil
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

// approvePending claims a pending interaction, re-invokes the agent and records
// the real interaction.executed event. The claim comes first, so a stop or a
// second approval during the run is refused (ADR-0197).
func (s *server) approvePending(ctx context.Context, w http.ResponseWriter, collectiveID, collectiveSlug string, rec pending.Record) {
	var agent registryAgent
	if err := json.Unmarshal(rec.AgentSnapshot, &agent); err != nil {
		s.logger.Error("agent snapshot unmarshal failed", "err", err, "pending_id", rec.ID)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "corrupt agent snapshot"})
		return
	}

	claimed, err := s.pending.Claim(ctx, collectiveID, rec.ID, rec.OwnerPartner)
	if err != nil {
		s.logger.Error("approve claim failed", "err", err, "pending_id", rec.ID)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "approve failed"})
		return
	}
	if claimed == 0 {
		httpx.RespondJSON(w, http.StatusConflict, apitypes.InteractResponse{Status: "denied", Reason: "interaction is no longer pending"})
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

	// The run has started, so it is recorded and metered even if the owner has
	// left (ADR-0196), and metered even if it can no longer be recorded.
	recordCtx, done := recordContext(ctx)
	defer done()
	affected, err := s.pending.RecordResult(recordCtx, collectiveID, rec.ID, resultOutboxID, payload)
	if llmResp != nil {
		s.emitLLMUsage(recordCtx, collectiveID, resultOutboxID, agent, rec.CallerPartner, occurredAt, llmResp)
	}
	if err != nil {
		s.logger.Error("approved run not recorded", "err", err, "pending_id", rec.ID)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "approve failed"})
		return
	}
	if affected == 0 {
		httpx.RespondJSON(w, http.StatusConflict, apitypes.InteractResponse{Status: "denied", Reason: "interaction was closed while the agent ran"})
		return
	}
	s.logger.Info("interaction approved", "pending_id", rec.ID, "owner", rec.OwnerPartner, "status", status)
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

// invokeForApproval runs an approved interaction the same way an ungated one
// runs, returning the result payload, the interaction status, the assistant
// safeguards envelope (if any) and the usage to meter.
func (s *server) invokeForApproval(ctx context.Context, collectiveID, collectiveSlug string, rec pending.Record, agent registryAgent, resultOutboxID string) (json.RawMessage, string, *apitypes.Safeguards, *LLMResponse) {
	run := s.runAgent(ctx, agentRun{
		CollectiveID: collectiveID, CollectiveSlug: collectiveSlug, CallerID: rec.CallerPartner, RunID: resultOutboxID,
		Agent: agent,
		Req:   apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: rec.EngagementLevel, Payload: rec.RequestPayload},
	})
	return run.Result, run.Status, run.Safeguards, run.Usage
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
