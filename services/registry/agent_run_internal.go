// The internal agent read the gateway runs an agent from.
//
//	GET /v1/internal/agents/{id}/access → {"agent": …, "access": …}
//
// The public reads give a caller only what they may see; running an agent needs
// its prompt and runtime address whoever asks, so the gateway reads them here by
// proving it is the gateway. Auth is call-token only, as for the other internal
// reads (party_internal.go): the collective and the calling member both come
// from the verified token.
package main

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// internalAgentRunAudience is the call-token `aud` for this read.
const internalAgentRunAudience = "collective:internal/agent-run"

func (s *server) handleInternalAgentAccess(w http.ResponseWriter, r *http.Request) {
	if s.callTokens == nil {
		respondJSON(w, http.StatusUnauthorized, map[string]string{"status": "denied", "reason": "internal auth unavailable"})
		return
	}
	raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, ok := s.callTokens.VerifyCallToken(r, raw, internalAgentRunAudience)
	if !ok {
		respondJSON(w, http.StatusUnauthorized, map[string]string{"status": "denied", "reason": "internal service auth failed"})
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid agent_id"})
		return
	}
	if _, err := uuid.Parse(claims.CallerPartnerID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "caller not named in call-token"})
		return
	}
	a, err := s.loadAgent(r.Context(), claims.CollectiveID, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	decision := s.resolveAccess(r.Context(), claims.CollectiveID, agentID, claims.CallerPartnerID, a.OwnerPartner)
	// The gateway asks ?editor=1 where only a member who can edit the agent may
	// act (its evals). Other reads skip the extra lookups.
	manages := r.URL.Query().Get("editor") == "1" &&
		s.managesAgent(r.Context(), claims.CollectiveID, claims.CallerPartnerID, a)
	view := accessView{Agent: viewAgent(a, decision.Allowed || manages), Access: decision, Manages: manages}
	if manages {
		// Told beside the right to edit; a failed read only leaves it unsaid.
		if acls, err := s.agentACLRows(r.Context(), claims.CollectiveID, agentID); err != nil {
			s.logger.Error("acl query failed", "err", err)
		} else {
			view.MemberAccess = memberAccess(acls, a.OwnerPartner)
		}
	}
	respondJSON(w, http.StatusOK, view)
}
