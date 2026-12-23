// Collaboration projects — Phase 3 #3 (FR23/FR48/FR49/FR50, ADR-0045).
//
// File layout:
//
//	projects.go                   types, core CRUD (list/create/get/update/archive)
//	handlers_project_members.go   Partner + agent member management
//
// Structured work (tasks) lives in the gateway tickets table now (ADR-0072);
// the registry's task/deliverable tables and their endpoints are gone.
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Project struct {
	ID           string    `json:"project_id"`
	CollectiveID string    `json:"collective_id"`
	Slug         string    `json:"slug"`
	DisplayName  string    `json:"display_name"`
	Description  string    `json:"description"`
	Status       string    `json:"status"`
	CreatedBy    string    `json:"created_by_partner"`
	CreatedAt    time.Time `json:"created_at"`
}

type ProjectListItem struct {
	Project
	MyRole string `json:"my_role,omitempty"`
}

// ProjectAgent is an agent member view (FR49).
type ProjectAgent struct {
	AgentID       string `json:"agent_id"`
	Name          string `json:"name"`
	OwnerPartner  string `json:"owner_partner"`
	OwnerUsername string `json:"owner_username"`
	AddedBy       string `json:"added_by"`
}

// ProjectOverview is the composed read for a single project. Structured work
// (tasks) now lives in the gateway tickets table (ADR-0072), so the overview is
// project + members + agents only.
type ProjectOverview struct {
	Project        Project        `json:"project"`
	PartnerMembers []memberView   `json:"partner_members"`
	AgentMembers   []ProjectAgent `json:"agent_members"`
}

// resolveProjectOrNotFound resolves (collective, slug) → project id.
func (s *server) resolveProjectOrNotFound(w http.ResponseWriter, r *http.Request, collectiveID, slug string) string {
	id, err := s.projects.ResolveProject(r.Context(), collectiveID, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "project not found"})
		return ""
	}
	if err != nil {
		s.logger.Error("resolve project failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return ""
	}
	return id
}

// GET /v1/projects — projects the caller is a member of.
func (s *server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	out, err := s.projects.ListProjects(r.Context(), caller, cid)
	if err != nil {
		s.logger.Error("list projects failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"projects": out})
}

type createProjectRequest struct {
	Slug        string `json:"slug"`
	DisplayName string `json:"display_name"`
	Description string `json:"description,omitempty"`
}

// POST /v1/projects — create a project (ADR-0045 bootstrap exception).
func (s *server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	// Containers are partner-minted (ADR-0099 §2): an Associate is pulled into
	// projects by their introducer, never creates one. Fail-closed.
	standing, err := s.visibility.Standing(r.Context(), cid, caller)
	if err != nil {
		s.logger.Error("standing check failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "standing check failed"})
		return
	}
	if standing != "partner" {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only Partners can create projects"})
		return
	}
	var req createProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.Slug = strings.TrimSpace(req.Slug)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if req.Slug == "" || req.DisplayName == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "slug and display_name required"})
		return
	}
	if !validSlug(req.Slug) {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error",
			"reason": "slug must be lowercase letters, digits, and hyphens (length 1..64)",
		})
		return
	}

	projectID, err := s.projects.CreateProjectWithOwner(r.Context(), cid, req.Slug, req.DisplayName, req.Description, caller)
	if err != nil {
		if strings.Contains(err.Error(), "projects_collective_id_slug_key") || strings.Contains(err.Error(), "duplicate") {
			respondJSON(w, http.StatusConflict, map[string]string{
				"status": "denied",
				"reason": "project slug already in use in this collective",
			})
			return
		}
		s.logger.Error("project create failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "project_id": projectID, "slug": req.Slug})
}

// GET /v1/projects/{slug} — the composed overview. Requires project:read.
func (s *server) handleGetProject(w http.ResponseWriter, r *http.Request) {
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

	project, err := s.projects.LoadProject(r.Context(), pid)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "load failed"})
		return
	}
	overview := ProjectOverview{Project: project}
	if overview.PartnerMembers, err = s.projects.ListPartnerMembers(r.Context(), pid); err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "members query failed"})
		return
	}
	// Deactivated members are frozen collective-wide (ADR-0144); only
	// collective:admin sees them here (with the timestamp, for the badge).
	overview.PartnerMembers = filterDeactivated(overview.PartnerMembers,
		func(m memberView) *time.Time { return m.DeactivatedAt },
		isAdminInCollective(r, s, cid, caller))
	if overview.AgentMembers, err = s.projects.ListAgentMembers(r.Context(), pid); err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "agents query failed"})
		return
	}
	respondJSON(w, http.StatusOK, overview)
}

type updateProjectRequest struct {
	DisplayName *string `json:"display_name,omitempty"`
	Description *string `json:"description,omitempty"`
}

// PATCH /v1/projects/{slug} — edit metadata. Requires project:edit_meta.
func (s *server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "project:edit_meta", "project", pid) {
		return
	}
	var req updateProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	setClause, args, hasFields := buildProjectUpdate(req, pid)
	if !hasFields {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "no fields to update"})
		return
	}
	if err := s.projects.UpdateProject(r.Context(), setClause, args); err != nil {
		s.logger.Error("update project failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// POST /v1/projects/{slug}/archive — close a project. Requires project:archive.
func (s *server) handleArchiveProject(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "project:archive", "project", pid) {
		return
	}
	// Closing the project is the terminal lifecycle transition (ADR-0045 status
	// active→archived). It cascade-revokes exactly this project's shares in one
	// audited transaction (ADR-0077 §3 / FR77, re-anchored).
	revoked, err := s.projects.ArchiveProjectCascade(r.Context(), cid, pid, caller)
	if err != nil {
		s.logger.Error("archive project failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "archive failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "revoked_shares": revoked})
}
