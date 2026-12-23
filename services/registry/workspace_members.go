// Workspace membership — grant / revoke / list roles at a workspace scope.
//
// Membership is a role_assignments row with scope_type='workspace'. The two
// seeded roles (workspace.owner, workspace.co_admin) are what Phase 2
// exposes; custom roles per-collective are schema-ready but not built into
// the UI.
package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

type memberView struct {
	PartnerID     string     `json:"partner_id"`
	Username      string     `json:"username"`
	DisplayName   string     `json:"display_name"`
	RoleSlug      string     `json:"role_slug"`
	RoleName      string     `json:"role_name"`
	DeactivatedAt *time.Time `json:"deactivated_at,omitempty"`
}

// GET /v1/workspaces/{slug}/members?collective_id=<slug>&caller=<uuid>
func (s *server) handleListWorkspaceMembers(w http.ResponseWriter, r *http.Request) {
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
	out, err := s.workspaces.ListMembers(r.Context(), wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	// Deactivated members are frozen collective-wide (ADR-0144); only
	// collective:admin sees them (with the timestamp, for the badge) in this
	// roster, everyone else gets the shared predicate applied.
	out = filterDeactivated(out, func(m memberView) *time.Time { return m.DeactivatedAt },
		isAdminInCollective(r, s, cid, caller))
	respondJSON(w, http.StatusOK, map[string]any{"members": out})
}

type addMemberRequest struct {
	Username string `json:"username"`
	RoleSlug string `json:"role_slug"`
}

// POST /v1/workspaces/{slug}/members?collective_id=<slug>&caller=<uuid>
func (s *server) handleAddWorkspaceMember(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "workspace_admin:grant", "workspace", wsID) {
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
	partnerID, err := s.resolvePartnerByUsername(r.Context(), cid, req.Username)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "partner not found in this collective"})
		return
	}
	// Resolve role: system role (collective_id NULL) takes precedence. Same
	// lookup as role assignment, so reuse the rbacStore seam.
	roleID, err := s.rbac.ResolveRole(r.Context(), req.RoleSlug, cid)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "role not found: " + req.RoleSlug})
		return
	}
	if err := s.workspaces.AddMember(r.Context(), partnerID, roleID, wsID, cid, caller); err != nil {
		s.logger.Error("add member failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "grant failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /v1/workspaces/{slug}/members/{username}?collective_id=<slug>&caller=<uuid>
// Removes the partner from this workspace entirely (drops all their role
// assignments at this scope). Refuses if the target is the sole owner —
// transfer ownership first.
func (s *server) handleRemoveWorkspaceMember(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "workspace_admin:grant", "workspace", wsID) {
		return
	}
	username := r.PathValue("username")
	partnerID, err := s.resolvePartnerByUsername(r.Context(), cid, username)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "partner not found in this collective"})
		return
	}

	// Sole-owner check: if the target holds workspace.owner and is the only
	// owner, refuse the removal — transfer first.
	ownerCount, err := s.workspaces.CountWorkspaceOwners(r.Context(), wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "owner-count check failed"})
		return
	}
	if ownerCount == 1 {
		// Is the target the owner?
		isOwner, _ := s.workspaces.IsWorkspaceOwner(r.Context(), wsID, partnerID)
		if isOwner {
			respondJSON(w, http.StatusConflict, map[string]string{
				"status": "denied",
				"reason": "cannot remove the sole workspace owner — transfer ownership first",
			})
			return
		}
	}

	removed, err := s.workspaces.RemoveMember(r.Context(), wsID, partnerID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "remove failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "removed": removed})
}
