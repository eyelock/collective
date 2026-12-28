// Workspace-scoped agent management (list + create).
//
// Agent ACL routes (GET/PUT /v1/agents/{id}/acls) live in agent_acls.go.
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// validRuntimeURL accepts an empty string (local/concierge path) or a
// well-formed absolute http(s) URL (a Partner-hosted runtime, ADR-0026/0038).
// Pure — unit-tested in workspace_agents_test.go.
func validRuntimeURL(s string) bool {
	if s == "" {
		return true
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

type createAgentRequest struct {
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	Classification string `json:"classification,omitempty"` // default "assistant"
	SystemPrompt   string `json:"system_prompt,omitempty"`
	ResponseField  string `json:"response_field,omitempty"` // default "answer"
	RuntimeURL     string `json:"runtime_url,omitempty"`    // ADR-0026/0038; empty → local path
	// FR31, ADR-0054 — gate inbound interactions behind owner approval.
	RequiresApproval bool `json:"requires_approval,omitempty"`
	// FR15: optional risk level classification.
	RiskLevel string `json:"risk_level,omitempty"`
	// FR66: optional preferred model (empty = platform decides).
	PreferredModel string `json:"preferred_model,omitempty"`
	// ADR-0119: optional preferred vendor, typed beside the model.
	PreferredVendor string `json:"preferred_vendor,omitempty"`
}

// GET /v1/workspaces/{slug}/agents?collective_id=<slug>&caller=<uuid>
func (s *server) handleListWorkspaceAgents(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")
	wsID := s.resolveWorkspaceOrNotFound(w, r, cid, slug)
	if wsID == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "workspace:read", "workspace", wsID) {
		return
	}
	out, err := s.workspaces.ListWorkspaceAgents(r.Context(), wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"agents": out})
}

// POST /v1/workspaces/{slug}/agents?collective_id=<slug>&caller=<uuid>
// Creates an agent owned by the caller, scoped to this workspace. No ACL
// rows are seeded — fail-closed per Wave 0; subsequent PUT /acls opens access.
func (s *server) handleCreateAgentInWorkspace(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")
	wsID := s.resolveWorkspaceOrNotFound(w, r, cid, slug)
	if wsID == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "agent:create", "workspace", wsID) {
		return
	}
	var req createAgentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "name required"})
		return
	}
	if req.Classification == "" {
		req.Classification = "assistant"
	}
	if req.Classification != "assistant" && req.Classification != "consultant" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "classification must be 'assistant' or 'consultant'"})
		return
	}
	if req.ResponseField == "" {
		req.ResponseField = "answer"
	}
	req.RuntimeURL = strings.TrimSpace(req.RuntimeURL)
	if !validRuntimeURL(req.RuntimeURL) {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "runtime_url must be an http(s) URL"})
		return
	}
	if req.RiskLevel != "" && req.RiskLevel != "low" && req.RiskLevel != "medium" && req.RiskLevel != "high" && req.RiskLevel != "critical" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "risk_level must be 'low', 'medium', 'high', or 'critical'"})
		return
	}

	agentID, err := s.workspaces.CreateAgent(r.Context(), cid, wsID, caller, req)
	if err != nil {
		if strings.Contains(err.Error(), "agents_collective_owner_name") || strings.Contains(err.Error(), "duplicate") {
			respondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "agent name already in use for this owner"})
			return
		}
		s.logger.Error("agent create failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "insert failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "agent_id": agentID})
}

type updateRuntimeRequest struct {
	RuntimeURL string `json:"runtime_url"`
}

// PUT /v1/agents/{id}/runtime?collective_id=<slug>&caller=<uuid>
//
// Updates an existing agent's Partner-hosted runtime URL — the dispatch fork
// ADR-0038 declared "owner-settable metadata, not an ACL". The gate is therefore
// ownership (caller == owner_partner), NOT a workspace permission: an admin who
// can edit a workspace's ACLs must not be able to repoint another Partner's agent
// at infrastructure they control. Empty string clears it (revert to the local /
// concierge path). runtime_url was creation-only before this; nothing else about
// the agent record is mutable yet.
func (s *server) handleUpdateAgentRuntime(w http.ResponseWriter, r *http.Request) {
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
	owner, _, err := s.agentMeta(r, cid, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	// Ownership is the gate for partner agents (ADR-0038); a collective-owned
	// agent (ADR-0094) has no personal owner, so its runtime is an admin act —
	// agent:manage_collective at collective scope.
	if owner == "" {
		if !s.requirePermission(w, r, cid, caller, "agent:manage_collective", ScopeCollective, cid) {
			return
		}
	} else if owner != caller {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only the agent's owner can change its runtime"})
		return
	}
	var req updateRuntimeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.RuntimeURL = strings.TrimSpace(req.RuntimeURL)
	if !validRuntimeURL(req.RuntimeURL) {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "runtime_url must be an http(s) URL"})
		return
	}
	n, err := s.workspaces.UpdateAgentRuntimeURL(r.Context(), cid, agentID, req.RuntimeURL)
	if err != nil {
		s.logger.Error("agent runtime update failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	if n == 0 {
		// Lost a race with a delete between agentMeta and the UPDATE.
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "agent_id": agentID, "runtime_url": req.RuntimeURL})
}

type updateAgentRequest struct {
	// FR31, ADR-0054. Pointer so an omitted field is "no change" rather than
	// "set false" — keeps the PATCH extensible to other mutable fields later.
	RequiresApproval *bool   `json:"requires_approval,omitempty"`
	SystemPrompt     *string `json:"system_prompt,omitempty"`
	// ADR-0095: the admin agent-detail page (and a partner's copy) can re-describe
	// an agent. Empty string clears the description.
	Description *string `json:"description,omitempty"`
	// ADR-0119: the per-agent vendor/model pin (FR66). Set as a pair from the
	// catalogue picker (by display_name); empty strings clear the pin (inherit).
	PreferredVendor *string `json:"preferred_vendor,omitempty"`
	PreferredModel  *string `json:"preferred_model,omitempty"`
}

// PATCH /v1/agents/{id}?collective_id=<slug>&caller=<uuid>
// Updates mutable agent metadata: the FR31 approval gate toggle, the agent's
// system prompt, and/or its description. Gated by agent:edit on the agent's
// workspace (collective agents: agent:manage_collective — ADR-0094).
func (s *server) handleUpdateAgent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")
	// Scope-aware gate (ADR-0094): partner agents → agent:edit on their
	// workspace; collective agents → agent:manage_collective at collective scope.
	if !s.requireAgentManage(w, r, cid, caller, "agent:edit", agentID) {
		return
	}
	var req updateAgentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if req.RequiresApproval == nil && req.SystemPrompt == nil && req.Description == nil &&
		req.PreferredVendor == nil && req.PreferredModel == nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "nothing to update"})
		return
	}
	result := map[string]any{"status": "ok", "agent_id": agentID}
	if req.RequiresApproval != nil {
		if _, err := s.workspaces.SetAgentRequiresApproval(r.Context(), cid, agentID, *req.RequiresApproval); err != nil {
			s.logger.Error("agent update failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
			return
		}
		result["requires_approval"] = *req.RequiresApproval
	}
	if req.SystemPrompt != nil {
		if _, err := s.workspaces.SetAgentSystemPrompt(r.Context(), cid, agentID, *req.SystemPrompt); err != nil {
			s.logger.Error("agent system_prompt update failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
			return
		}
		result["system_prompt"] = *req.SystemPrompt
	}
	if req.Description != nil {
		if _, err := s.workspaces.SetAgentDescription(r.Context(), cid, agentID, *req.Description); err != nil {
			s.logger.Error("agent description update failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
			return
		}
		result["description"] = *req.Description
	}
	// Vendor + model are pinned as a pair (ADR-0119). Resolve each independently
	// so a caller can patch just one; the other keeps its stored value.
	if req.PreferredVendor != nil || req.PreferredModel != nil {
		vendor, model := "", ""
		if req.PreferredVendor != nil {
			vendor = *req.PreferredVendor
		}
		if req.PreferredModel != nil {
			model = *req.PreferredModel
		}
		if _, err := s.workspaces.SetAgentModel(r.Context(), cid, agentID, vendor, model); err != nil {
			s.logger.Error("agent model update failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
			return
		}
		result["preferred_vendor"] = vendor
		result["preferred_model"] = model
	}
	respondJSON(w, http.StatusOK, result)
}

// DELETE /v1/agents/{id}?collective_id=<slug>&caller=<uuid>
// Cascades to agent_acls (FK ON DELETE CASCADE) and would cascade to
// interactions if they had an FK — they don't (intentional, so audit
// history survives agent deletion). Records that do reference the agent without
// cascading (questions, reviews and the like) refuse the delete with a 409;
// withdraw takes such an agent out of use. A scheduling front desk is also
// refused, until the schedule's confirmation mode is changed. Requires
// agent:delete on the agent's workspace.
func (s *server) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")
	// Scope-aware gate (ADR-0094): partner agents → agent:delete on their
	// workspace; collective agents → agent:manage_collective at collective scope.
	if !s.requireAgentManage(w, r, cid, caller, "agent:delete", agentID) {
		return
	}
	removed, err := s.workspaces.DeleteAgent(r.Context(), cid, agentID)
	if errors.Is(err, errAgentIsFrontDesk) {
		respondJSON(w, http.StatusConflict, map[string]string{
			"status": "denied",
			"reason": `agent is the scheduling front desk (schedule confirmation_mode "agent"); change the confirmation mode to "human" or "auto", then delete`,
		})
		return
	}
	if errors.Is(err, errAgentInUse) {
		respondJSON(w, http.StatusConflict, map[string]string{
			"status": "denied",
			"reason": "agent has history (such as questions, reviews or discussions) and cannot be deleted; withdraw it instead",
		})
		return
	}
	if err != nil {
		s.logger.Error("agent delete failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "removed": removed})
}
