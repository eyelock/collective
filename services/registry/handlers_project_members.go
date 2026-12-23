// handlers_project_members.go — member and agent management for collaboration projects.
// Core project CRUD lives in projects.go.
package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// POST /v1/projects/{slug}/members — add a Partner member. Requires project_admin:grant.
func (s *server) handleAddProjectMember(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	pid := s.resolveProjectOrNotFound(w, r, cid, r.PathValue("slug"))
	if pid == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "project_admin:grant", "project", pid) {
		return
	}
	var req addMemberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	req.RoleSlug = strings.TrimSpace(req.RoleSlug)
	if req.Username == "" || req.RoleSlug == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "username and role_slug required"})
		return
	}
	if !validProjectRole(req.RoleSlug) {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "role_slug must be project.owner or project.member"})
		return
	}
	partnerID, err := s.resolvePartnerByUsername(r.Context(), cid, req.Username)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "partner not found in this collective"})
		return
	}
	// Pulling an Associate into a project is the INTRODUCER's act (ADR-0099 §2)
	// — another partner's route to them is an introduction, not a member-add.
	// 'former' members (removed edge, never graduated) are not addable at all.
	standing, err := s.visibility.Standing(r.Context(), cid, partnerID)
	if err != nil {
		s.logger.Error("standing check failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "standing check failed"})
		return
	}
	switch standing {
	case "associate":
		isIntro, err := s.visibility.IsIntroducer(r.Context(), cid, caller, partnerID)
		if err != nil {
			s.logger.Error("introducer check failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "introducer check failed"})
			return
		}
		if !isIntro {
			respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only their introducer can bring an Associate into a project"})
			return
		}
	case "former":
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "partner not found in this collective"})
		return
	}
	roleID, err := s.rbac.ResolveRole(r.Context(), req.RoleSlug, cid)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "role not found: " + req.RoleSlug})
		return
	}
	if err := s.projects.AddPartnerMember(r.Context(), partnerID, roleID, pid, cid, caller); err != nil {
		s.logger.Error("add project member failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "grant failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /v1/projects/{slug}/members/{username} — remove a Partner member.
// Refuses removing the sole owner. Requires project_admin:grant.
func (s *server) handleRemoveProjectMember(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	pid := s.resolveProjectOrNotFound(w, r, cid, r.PathValue("slug"))
	if pid == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "project_admin:grant", "project", pid) {
		return
	}
	partnerID, err := s.resolvePartnerByUsername(r.Context(), cid, r.PathValue("username"))
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "partner not found in this collective"})
		return
	}
	ownerCount, err := s.projects.CountProjectOwners(r.Context(), pid)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "owner-count check failed"})
		return
	}
	if ownerCount == 1 {
		if isOwner, _ := s.projects.IsProjectOwner(r.Context(), pid, partnerID); isOwner {
			respondJSON(w, http.StatusConflict, map[string]string{
				"status": "denied",
				"reason": "cannot remove the sole project owner — add another owner first",
			})
			return
		}
	}
	removed, err := s.projects.RemovePartnerMember(r.Context(), pid, partnerID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "remove failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "removed": removed})
}

type addProjectAgentRequest struct {
	AgentID string `json:"agent_id"`
}

// POST /v1/projects/{slug}/agents — admit an agent as a member (FR49).
// Requires project_admin:grant.
func (s *server) handleAddProjectAgent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	pid := s.resolveProjectOrNotFound(w, r, cid, r.PathValue("slug"))
	if pid == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "project_admin:grant", "project", pid) {
		return
	}
	var req addProjectAgentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.AgentID = strings.TrimSpace(req.AgentID)
	if _, err := uuid.Parse(req.AgentID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "valid agent_id required"})
		return
	}
	ownerPartner, err := s.projects.ResolveAgentOwner(r.Context(), cid, req.AgentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found in this collective"})
		return
	}
	// A collective-owned agent (ADR-0094) has no partner owner to act on
	// behalf of — project sharing is built on that delegation (ADR-0077), so
	// reject explicitly until an ADR defines what sharing one would mean.
	if ownerPartner == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "a collective-owned agent cannot be shared to a project"})
		return
	}
	if err := s.projects.AddAgentMember(r.Context(), cid, pid, req.AgentID, ownerPartner, caller); err != nil {
		s.logger.Error("add project agent failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "add agent failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /v1/projects/{slug}/agents/{id} — remove an agent member.
func (s *server) handleRemoveProjectAgent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	pid := s.resolveProjectOrNotFound(w, r, cid, r.PathValue("slug"))
	if pid == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "project_admin:grant", "project", pid) {
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid agent_id"})
		return
	}
	removed, err := s.projects.RemoveAgentMember(r.Context(), pid, agentID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "remove failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "removed": removed})
}
