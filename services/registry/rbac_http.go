// HTTP surface for Wave 0 RBAC management.
//
// Internal endpoints — the gateway/concierge mediate JWT auth. These let
// other services (and the W0 E2E tests) grant/revoke roles and check
// permissions without touching SQL directly.
package main

import (
	"encoding/json"
	"net/http"
	"strings"
)

type permissionCheckResponse struct {
	Allowed bool `json:"allowed"`
}

// GET /v1/permissions/check?collective_id=<slug>&partner_id=<uuid>
//
//	&permission=<slug>&scope_type=<workspace|collective>
//	&scope_id=<uuid>
func (s *server) handlePermissionCheck(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	q := r.URL.Query()
	partnerID := strings.TrimSpace(q.Get("partner_id"))
	permission := strings.TrimSpace(q.Get("permission"))
	scopeType := strings.TrimSpace(q.Get("scope_type"))
	scopeID := strings.TrimSpace(q.Get("scope_id"))
	if partnerID == "" || permission == "" || scopeType == "" || scopeID == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error",
			"reason": "partner_id, permission, scope_type, scope_id all required",
		})
		return
	}
	allowed, err := s.rbac.HasPermission(r.Context(), cid, partnerID, permission, scopeType, scopeID)
	if err != nil {
		s.logger.Error("permission check failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "check failed"})
		return
	}
	respondJSON(w, http.StatusOK, permissionCheckResponse{Allowed: allowed})
}

// GET /v1/collectives/skills-native-allowed
// The live collective cap read (ADR-0138): does this collective permit Native
// runtime mode? Resolved from RBAC each call (never stored). Collective derived
// from the verified JWT — no body. Readable by any member of the collective; it
// is configuration state, not a secret.
func (s *server) handleGetSkillsNativeAllowed(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	allowed, err := s.rbac.CollectiveAllowsNative(r.Context(), cid)
	if err != nil {
		s.logger.Error("native-allowed check failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "check failed"})
		return
	}
	respondJSON(w, http.StatusOK, permissionCheckResponse{Allowed: allowed})
}

type skillsNativeAllowedRequest struct {
	Allowed bool `json:"allowed"`
}

// PUT /v1/collectives/skills-native-allowed
// The Sovereign-only switch (ADR-0138), gated on collective:admin. Installs or
// removes the collective-scoped workspace.owner override that caps Native — pure
// RBAC, no policy table. Takes effect on the very next run (live resolution).
func (s *server) handleSetSkillsNativeAllowed(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "collective:admin", ScopeCollective, cid) {
		return
	}
	var req skillsNativeAllowedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if err := s.rbac.SetCollectiveNativeAllowed(r.Context(), cid, req.Allowed); err != nil {
		s.logger.Error("set native-allowed failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "save failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "allowed": req.Allowed})
}

type partnerRoleRequest struct {
	RoleSlug  string `json:"role_slug"`            // e.g. "workspace.co_admin"
	ScopeType string `json:"scope_type"`           // "workspace" | "collective"
	ScopeID   string `json:"scope_id,omitempty"`   // required for workspace scope; derived from the JWT for collective scope
	GrantedBy string `json:"granted_by,omitempty"` // optional audit field
}

// requireRoleTarget resolves the {username} path key (username or raw partner
// UUID) and writes the 404 on an unknown username. Shared by the three
// partner-role handlers.
func (s *server) requireRoleTarget(w http.ResponseWriter, r *http.Request, cid string) string {
	target, err := s.resolvePartnerRef(r.Context(), cid, r.PathValue("username"))
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "unknown partner"})
		return ""
	}
	return target
}

// POST /v1/partners/{username}/roles
// Body: partnerRoleRequest. Grants the role to the partner at the given scope.
func (s *server) handleAssignPartnerRole(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	target := s.requireRoleTarget(w, r, cid)
	if target == "" {
		return
	}
	var req partnerRoleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if req.RoleSlug == "" || req.ScopeType == "" || (req.ScopeType != ScopeCollective && req.ScopeID == "") {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error", "reason": "role_slug and scope_type required (+ scope_id for non-collective scopes)",
		})
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	// A collective-scoped grant always targets the caller's own collective —
	// derive the scope_id from the token, never trust the request (ADR-0021/0043).
	scopeID := req.ScopeID
	if req.ScopeType == ScopeCollective {
		scopeID = cid
	}
	if !s.requireRoleMgmtAuth(w, r, cid, caller, req.ScopeType, scopeID) {
		return
	}
	// Collective-scoped privileged roles are Partner-only: an associate-tier
	// member (ADR-0077) keeps the collective.member baseline and nothing
	// above it. Enforced here — the UI hiding a button is not authorization.
	if req.ScopeType == ScopeCollective && req.RoleSlug != "collective.member" {
		isAssoc, err := s.acl.IsAssociateTier(r.Context(), cid, target)
		if err != nil {
			s.logger.Error("tier check failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "tier check failed"})
			return
		}
		if isAssoc {
			respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "Associates can't hold collective-wide roles — only full Partners can"})
			return
		}
	}
	// Resolve role_slug → role_id. System roles (collective_id NULL) take
	// precedence over custom collective-scoped roles with the same slug.
	roleID, err := s.rbac.ResolveRole(r.Context(), req.RoleSlug, cid)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "role not found: " + req.RoleSlug})
		return
	}
	if err := s.rbac.AssignRole(r.Context(), target, roleID, req.ScopeType, scopeID, cid, req.GrantedBy); err != nil {
		s.logger.Error("role assign failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "assign failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /v1/partners/{username}/roles/{slug}?scope_type=&scope_id=
// Revokes the exact assignment. scope_id is derived from the JWT for
// collective scope (same rule as assign); required otherwise.
func (s *server) handleRevokePartnerRole(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	target := s.requireRoleTarget(w, r, cid)
	if target == "" {
		return
	}
	roleSlug := r.PathValue("slug")
	scopeType := strings.TrimSpace(r.URL.Query().Get("scope_type"))
	scopeID := strings.TrimSpace(r.URL.Query().Get("scope_id"))
	if roleSlug == "" || scopeType == "" || (scopeType != ScopeCollective && scopeID == "") {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error", "reason": "role slug and scope_type required (+ scope_id for non-collective scopes)",
		})
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	// Collective-scoped revoke always targets the caller's own collective —
	// derive the scope_id from the token, never trust the request (ADR-0021/0043).
	if scopeType == ScopeCollective {
		scopeID = cid
	}
	if !s.requireRoleMgmtAuth(w, r, cid, caller, scopeType, scopeID) {
		return
	}
	removed, err := s.rbac.RevokeRole(r.Context(), target, roleSlug, scopeType, scopeID, cid)
	if err != nil {
		s.logger.Error("role revoke failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "revoke failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "removed": removed})
}

// GET /v1/partners/{username}/roles — the partner's role assignments.
// Self-readable; anyone else needs role-management authority at the
// collective (fail closed — role holdings imply reach).
func (s *server) handleListPartnerRoles(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	target := s.requireRoleTarget(w, r, cid)
	if target == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if caller != target && !s.requirePermission(w, r, cid, caller, "collective_admin:grant", ScopeCollective, cid) {
		return
	}
	out, err := s.rbac.ListAssignments(r.Context(), cid, target)
	if err != nil {
		s.logger.Error("role list failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, out)
}

// requireRoleMgmtAuth gates a role assign/revoke on the caller's authority over
// the target scope (ADR-0043). Without it, /v1/roles/{assign,revoke} would let
// any authenticated Partner grant themselves any role — including
// collective.admin. Rules:
//
//   - collective-scoped grant → caller needs collective_admin:grant at the
//     collective (held only by collective.admin).
//   - workspace-scoped grant → caller needs workspace_admin:grant on that
//     workspace, OR is a collective.admin (a role-management superuser across
//     its own collective).
//
// Writes the 403 (or 400 for an unknown scope_type) and returns false on
// denial; returns true when the caller may proceed.
func (s *server) requireRoleMgmtAuth(w http.ResponseWriter, r *http.Request, cid, caller, scopeType, scopeID string) bool {
	switch scopeType {
	case ScopeCollective:
		return s.requirePermission(w, r, cid, caller, "collective_admin:grant", ScopeCollective, cid)
	case ScopeWorkspace:
		// A collective.admin can manage roles anywhere in its collective.
		if ok, err := s.rbac.HasPermission(r.Context(), cid, caller, "collective_admin:grant", ScopeCollective, cid); err == nil && ok {
			return true
		}
		return s.requirePermission(w, r, cid, caller, "workspace_admin:grant", ScopeWorkspace, scopeID)
	default:
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error", "reason": "scope_type must be 'workspace' or 'collective'",
		})
		return false
	}
}
