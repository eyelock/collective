// Template-agent endpoints — ADR-0095.
//
//	POST /v1/agents/{id}/hide      — set the partner-side soft-hide on a copy
//	POST /v1/agents/{id}/unhide    — clear it (hide is reversible; hide ≠ delete)
//	POST /v1/partners/{username}/seed-templates
//	                               — admin escape hatch: run the copy-on-create
//	                                 for a chosen partner on demand
//
// Hide rides the partner's existing agent:edit gate (ADR-0015): it is a soft
// visibility mark on THEIR copy, not a deletion — CRUD is never removed.
// Seeding is a collective-curation act, gated by agent:manage_collective at
// collective scope (the ADR-0094 gate).
package main

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (s *server) handleHideAgent(w http.ResponseWriter, r *http.Request) {
	s.setAgentHidden(w, r, true)
}

func (s *server) handleUnhideAgent(w http.ResponseWriter, r *http.Request) {
	s.setAgentHidden(w, r, false)
}

func (s *server) setAgentHidden(w http.ResponseWriter, r *http.Request, hidden bool) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid agent_id"})
		return
	}
	scope, wsID, err := s.workspaces.AgentScope(r.Context(), cid, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if err != nil {
		s.logger.Error("agent scope lookup failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	// Hide is the partner-copy affordance (ADR-0095): a collective-owned agent
	// has no personal surface to hide from — templates render in admin only.
	if scope == "collective" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "only partner-owned agents can be hidden"})
		return
	}
	if !s.requirePermission(w, r, cid, caller, "agent:edit", "workspace", wsID) {
		return
	}
	n, err := s.workspaces.SetAgentHidden(r.Context(), cid, agentID, hidden)
	if err != nil {
		s.logger.Error("agent hide update failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	if n == 0 {
		// Lost a race with a delete between AgentScope and the UPDATE.
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "agent_id": agentID, "hidden": hidden})
}

// handleSeedTemplates implements POST /v1/partners/{username}/seed-templates —
// the durable escape hatch beside the one-time backfill (ADR-0095 §5):
// re-seed a partner who deleted their copies, or seed one who predates the
// feature. Idempotent — already-present names are skipped, never overwritten.
func (s *server) handleSeedTemplates(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "agent:manage_collective", ScopeCollective, cid) {
		return
	}
	username := r.PathValue("username")
	partnerID, err := s.workspaces.ResolvePartnerByUsername(r.Context(), cid, username)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "partner not found"})
		return
	}
	if err != nil {
		s.logger.Error("partner resolve failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	// One workspace per Partner, slug = username (ADR-0017). An associate has
	// no workspace to seed into — that's a 409, not a crash.
	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, username)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": "partner has no workspace to seed into"})
		return
	}
	if err != nil {
		s.logger.Error("workspace resolve failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	seeded, skipped, err := s.templates.SeedTemplatesToPartner(r.Context(), cid, partnerID, wsID)
	if err != nil {
		s.logger.Error("seed templates failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "seed failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "username": username, "seeded": seeded, "skipped": skipped})
}
