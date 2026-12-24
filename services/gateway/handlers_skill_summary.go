package main

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// skillSummaryResponse is one enabled skill's classifier-safe listing — id,
// name, description. Never the body: that's the injected expertise itself
// and stays inside the gateway (ADR-0062).
type skillSummaryResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// handleAgentEnabledSkills serves GET /v1/agents/{id}/skills — the read the
// concierge broker uses to classify a request against an agent's enabled
// skills before proposing a primary_skill_id hint (ADR-0159 slice 2, #504).
// Same ACL boundary as every other agent-scoped read (handleAgentSafeguards):
// the caller must already be allowed to interact with the agent — a skill's
// name+description is part of the agent's own listing, not a public catalogue
// separate from agent access.
func (s *server) handleAgentEnabledSkills(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity in context"})
		return
	}
	if _, err := uuid.Parse(callerID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "partner_id claim is not a valid UUID"})
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "agent_id is not a valid UUID"})
		return
	}
	collectiveSlug := authctx.CollectiveSlug(r.Context())

	ar, err := s.registry.ResolveAccess(r.Context(), collectiveSlug, agentID, callerID)
	if err != nil {
		if errors.Is(err, errAgentNotFound) {
			httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "agent not found"})
			return
		}
		s.logger.Error("registry resolve failed", "err", err)
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "registry unreachable"})
		return
	}
	if !ar.Access.Allowed {
		// NFR10: denial is indistinguishable from non-existence.
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "agent not found"})
		return
	}
	// The listing serves a caller about to run the agent, so it takes the same
	// level rule as a run.
	if !levelAllows(ar.Access.Level, "assistant") {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": reasonBoundedOnly})
		return
	}

	if s.skillRuntime == nil {
		httpx.RespondJSON(w, http.StatusOK, []skillSummaryResponse{})
		return
	}
	rows, err := s.skillRuntime.EnabledSkillSummariesForAgent(r.Context(), agentID)
	if err != nil {
		s.logger.Error("enabled skill summaries lookup failed", "err", err, "agent_id", agentID)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "skill lookup failed"})
		return
	}
	out := make([]skillSummaryResponse, len(rows))
	for i, r := range rows {
		out[i] = skillSummaryResponse(r)
	}
	httpx.RespondJSON(w, http.StatusOK, out)
}
