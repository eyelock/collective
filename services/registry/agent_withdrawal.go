// Agent withdrawal — FR74, ADR-0055.
//
// POST /v1/agents/{id}/withdraw?collective_id=<slug>&caller=<uuid>
//
// Requires agent:delete on the agent's workspace. Delegates DB work to
// withdrawalStore (pgx impl is E2E-owned seam in agent_withdrawal_store.go).
package main

import (
	"net/http"
	"time"
)

// handleWithdrawAgent implements POST /v1/agents/{id}/withdraw.
func (s *server) handleWithdrawAgent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")

	ownerPartner, _, err := s.acl.AgentMeta(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	// Scope-aware gate (ADR-0094): partner agents → agent:delete on their
	// workspace; collective agents → agent:manage_collective at collective scope.
	if !s.requireAgentManage(w, r, cid, caller, "agent:delete", agentID) {
		return
	}

	agentName, err := s.withdrawal.IsAgentActive(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": "agent already withdrawn or not found"})
		return
	}

	// The store transaction also deletes the agent_publications row (ADR-0055:
	// the marketplace bundle 404s atomically with the withdrawal).
	withdrawnAt, err := s.withdrawal.Withdraw(r.Context(), cid, agentID, agentName, ownerPartner)
	if err != nil {
		s.logger.Error("agent withdrawal failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "withdrawal failed"})
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":       "ok",
		"agent_id":     agentID,
		"withdrawn_at": withdrawnAt.UTC().Format(time.RFC3339),
	})
}
