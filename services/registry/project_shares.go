// Project agent shares (ADR-0077 §3) — sharing one of the caller's agents with
// a project member, scoped to (and revocable with) the project. Each share is a
// real agent_acls grant + a project_shares mirror + an ADR-0019 audit snapshot,
// the same mechanism the retired engagement_shares used, re-anchored to projects.
// Authority: the caller must OWN the agent, and the subject must be a project
// member. Closing the project cascade-revokes exactly its shares (projects.go).
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

// GET /v1/projects/{slug}/shares — list the project's agent shares.
func (s *server) handleListProjectShares(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "project:read", "project", pid) {
		return
	}
	out, err := s.projects.ListShares(r.Context(), pid)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"shares": out})
}

type projectShareRequest struct {
	AgentID        string `json:"agent_id"`
	MemberUsername string `json:"member_username"`
	Level          string `json:"level"`
}

// POST /v1/projects/{slug}/shares — share an owned agent with a project member.
func (s *server) handleCreateProjectShare(w http.ResponseWriter, r *http.Request) {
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
	// project:contribute — the caller is a project member doing work in it
	// (sharing their agent), not administering membership.
	if !s.requirePermission(w, r, cid, caller, "project:contribute", "project", pid) {
		return
	}
	var req projectShareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	level, err := validateShareLevel(req.Level)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	memberID, err := s.resolvePartnerByUsername(r.Context(), cid, strings.TrimSpace(req.MemberUsername))
	if err != nil {
		respondJSON(w, http.StatusNotFound, errBody("member not found in this collective"))
		return
	}
	// Authority 1: the caller must OWN the agent being shared.
	owner, _, err := s.acl.AgentMeta(r.Context(), cid, strings.TrimSpace(req.AgentID))
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("agent not found"))
		return
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("agent lookup failed"))
		return
	}
	if owner != caller {
		respondJSON(w, http.StatusForbidden, errBody("you can only share an agent you own"))
		return
	}
	// Authority 2: the subject must be a member of the project.
	isMember, err := s.projects.IsProjectMember(r.Context(), pid, memberID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("membership check failed"))
		return
	}
	if !isMember {
		respondJSON(w, http.StatusConflict, errBody("subject is not a member of this project"))
		return
	}
	if err := s.projects.ShareAgent(r.Context(), cid, pid, strings.TrimSpace(req.AgentID), memberID, level, caller); err != nil {
		s.logger.Error("project share failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("share failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "level": level})
}

type deleteProjectShareRequest struct {
	AgentID        string `json:"agent_id"`
	MemberUsername string `json:"member_username"`
}

// DELETE /v1/projects/{slug}/shares — revoke one share. Authority mirrors create:
// the caller must own the agent.
func (s *server) handleDeleteProjectShare(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "project:contribute", "project", pid) {
		return
	}
	var req deleteProjectShareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	memberID, err := s.resolvePartnerByUsername(r.Context(), cid, strings.TrimSpace(req.MemberUsername))
	if err != nil {
		respondJSON(w, http.StatusNotFound, errBody("member not found in this collective"))
		return
	}
	owner, _, err := s.acl.AgentMeta(r.Context(), cid, strings.TrimSpace(req.AgentID))
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("agent not found"))
		return
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("agent lookup failed"))
		return
	}
	if owner != caller {
		respondJSON(w, http.StatusForbidden, errBody("you can only revoke an agent you own"))
		return
	}
	if err := s.projects.RevokeShare(r.Context(), cid, pid, strings.TrimSpace(req.AgentID), memberID, caller); err != nil {
		s.logger.Error("project share revoke failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("revoke failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// shareLevels a project share may carry. "denied" is excluded — sharing grants;
// to remove access you revoke (the audited delete path), not a denied ACL row.
func validateShareLevel(level string) (string, error) {
	switch strings.TrimSpace(level) {
	case "":
		return "bounded", nil // default to the safer level
	case "full", "bounded":
		return strings.TrimSpace(level), nil
	default:
		return "", errors.New("share level must be 'full' or 'bounded', got " + level)
	}
}
