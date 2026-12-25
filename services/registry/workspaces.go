// Workspaces — Wave 1 C1.
//
// CRUD for the workspaces table + transfer flow. Membership management
// (workspace_members) lives in workspace_members.go. Agents within a
// workspace + ACL management live in workspace_agents.go and agent_acls.go.
//
// All routes JWT-mediated via gateway/concierge; the caller arrives as a
// ?caller=<uuid> query param. collective_id is the slug from JWT, resolved
// to a UUID via the collectiveCache.
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Workspace struct {
	ID                     string    `json:"workspace_id"`
	CollectiveID           string    `json:"collective_id"`
	Slug                   string    `json:"slug"`
	DisplayName            string    `json:"display_name"`
	Description            string    `json:"description"`
	Public                 bool      `json:"public"`
	CreatedAt              time.Time `json:"created_at"`
	OwnerUsername          string    `json:"owner_username"`
	Timezone               string    `json:"timezone,omitempty"`
	DefaultEngagementLevel string    `json:"default_engagement_level"`
}

type WorkspaceListItem struct {
	Workspace
	MyRole string `json:"my_role,omitempty"` // role slug the caller holds at this workspace, if any
}

// GET /v1/workspaces?collective_id=<slug>&caller=<uuid>
// Lists workspaces visible to the caller — any workspace they hold a role on,
// plus any public workspace in the same collective.
func (s *server) handleListWorkspaces(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	out, err := s.workspaces.ListWorkspaces(r.Context(), caller, cid)
	if err != nil {
		s.logger.Error("list workspaces failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"workspaces": out})
}

type createWorkspaceRequest struct {
	Slug        string `json:"slug"`
	DisplayName string `json:"display_name"`
	Description string `json:"description,omitempty"`
}

// POST /v1/workspaces?collective_id=<slug>&caller=<uuid>
// Caller becomes workspace.owner. Phase 2 enforces at most one workspace per
// Partner — refuses if the caller already owns a workspace in this collective.
func (s *server) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	var req createWorkspaceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.Slug = strings.TrimSpace(req.Slug)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if req.Slug == "" || req.DisplayName == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error", "reason": "slug and display_name required",
		})
		return
	}
	if !validSlug(req.Slug) {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error",
			"reason": "slug must be lowercase letters, digits, and hyphens (length 1..64)",
		})
		return
	}

	// Phase 2: one workspace per Partner. Refuse if caller already owns one.
	existingSlug, err := s.workspaces.OwnedWorkspaceSlug(r.Context(), cid, caller)
	if err == nil {
		respondJSON(w, http.StatusConflict, map[string]string{
			"status": "denied",
			"reason": "you already own a workspace in this collective: " + existingSlug,
		})
		return
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.logger.Error("ownership precheck failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "precheck failed"})
		return
	}

	// Atomic: create workspace + assign caller as owner.
	workspaceID, err := s.workspaces.CreateWorkspaceWithOwner(r.Context(), cid, req.Slug, req.DisplayName, req.Description, caller)
	if err != nil {
		// 23505 = unique violation → slug already in use within this collective
		if strings.Contains(err.Error(), "workspaces_collective_id_slug_key") || strings.Contains(err.Error(), "duplicate") {
			respondJSON(w, http.StatusConflict, map[string]string{
				"status": "denied",
				"reason": "workspace slug already in use in this collective",
			})
			return
		}
		s.logger.Error("workspace create failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{
		"status":       "ok",
		"workspace_id": workspaceID,
		"slug":         req.Slug,
	})
}

// GET /v1/workspaces/{slug}?collective_id=<slug>&caller=<uuid>
// Requires workspace:read (or workspace.public=true).
func (s *server) handleGetWorkspace(w http.ResponseWriter, r *http.Request) {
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

	// Load the workspace.
	ws, err := s.workspaces.LoadWorkspace(r.Context(), wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "load failed"})
		return
	}

	// Public workspaces are readable without permission. Private ones require
	// workspace:read (which every workspace member's role grants).
	if !ws.Public {
		if !s.requirePermission(w, r, cid, caller, "workspace:read", "workspace", wsID) {
			return
		}
	}
	respondJSON(w, http.StatusOK, ws)
}

type updateWorkspaceRequest struct {
	DisplayName            *string `json:"display_name,omitempty"`
	Description            *string `json:"description,omitempty"`
	Public                 *bool   `json:"public,omitempty"`
	Timezone               *string `json:"timezone,omitempty"`
	DefaultEngagementLevel *string `json:"default_engagement_level,omitempty"`
}

// validEngagementLevels are the /v1/interactions engagement levels a workspace
// may declare as its default (collective-dev skill). 'consultancy' is
// deliberately excluded — it is not a valid /v1/interactions value; it is
// reached only via a depth-transition out of 'review' (ADR-0044/0030).
var validEngagementLevels = map[string]bool{
	"assistant": true,
	"probe":     true,
	"question":  true,
	"review":    true,
}

// PATCH /v1/workspaces/{slug}?collective_id=<slug>&caller=<uuid>
func (s *server) handleUpdateWorkspace(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "workspace:edit_meta", "workspace", wsID) {
		return
	}
	var req updateWorkspaceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if req.DefaultEngagementLevel != nil && !validEngagementLevels[*req.DefaultEngagementLevel] {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error",
			"reason": "default_engagement_level must be one of: assistant, probe, question, review",
		})
		return
	}
	// Build the UPDATE dynamically — only set fields that were sent.
	setClause, args, hasFields := buildWorkspaceUpdate(req, wsID)
	if !hasFields {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "no fields to update"})
		return
	}
	if err := s.workspaces.UpdateWorkspace(r.Context(), setClause, args); err != nil {
		s.logger.Error("update workspace failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /v1/workspaces/{slug}?collective_id=<slug>&caller=<uuid>[&force=true]
// Refuses if any agent in this workspace has interactions in the last N days
// (configurable; default 30). `?force=true` bypasses that safety only.
// Removes the workspace's role_assignments (scope_id has no FK). Agents do not
// cascade: a workspace that still has them is refused with a 409.
func (s *server) handleDeleteWorkspace(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "workspace:delete", "workspace", wsID) {
		return
	}
	force := r.URL.Query().Get("force") == "true"
	if !force {
		recent, err := s.workspaces.CountRecentActivity(r.Context(), wsID)
		if err != nil {
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "activity check failed"})
			return
		}
		if recent > 0 {
			respondJSON(w, http.StatusConflict, map[string]string{
				"status": "denied",
				"reason": "workspace has activity in the last 30 days; pass ?force=true to override",
			})
			return
		}
	}

	if err := s.workspaces.DeleteWorkspace(r.Context(), wsID); err != nil {
		var inUse *workspaceInUseError
		if errors.As(err, &inUse) {
			respondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": inUse.reason()})
			return
		}
		s.logger.Error("workspace delete failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type transferRequest struct {
	NewOwnerUsername string `json:"new_owner_username"`
}

// POST /v1/workspaces/{slug}/transfer?collective_id=<slug>&caller=<uuid>
// Atomic: revoke current workspace.owner (caller), grant to new partner,
// demote caller to workspace.co_admin.
func (s *server) handleTransferWorkspace(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "workspace:transfer", "workspace", wsID) {
		return
	}
	var req transferRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.NewOwnerUsername = strings.TrimSpace(req.NewOwnerUsername)
	if req.NewOwnerUsername == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "new_owner_username required"})
		return
	}
	newOwnerID, err := s.resolvePartnerByUsername(r.Context(), cid, req.NewOwnerUsername)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "new owner not found in this collective"})
		return
	}
	if newOwnerID == caller {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "cannot transfer to yourself"})
		return
	}

	if err := s.workspaces.TransferOwnership(r.Context(), wsID, cid, caller, newOwnerID); err != nil {
		s.logger.Error("workspace transfer failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "transfer failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// buildWorkspaceUpdate turns a partial update request into a parameterised SET
// clause + args for `UPDATE workspaces SET <clause> WHERE id = $1`. args[0] is
// always the workspace id; only fields that were sent (non-nil pointers) are
// included. hasFields is false when nothing was sent, so the caller can return
// 400 instead of issuing a no-op UPDATE. Pure — unit-tested in workspaces_test.go.
func buildWorkspaceUpdate(req updateWorkspaceRequest, workspaceID string) (setClause string, args []any, hasFields bool) {
	sets := []string{}
	args = []any{workspaceID}
	if req.DisplayName != nil {
		args = append(args, strings.TrimSpace(*req.DisplayName))
		sets = append(sets, "display_name = $"+itoa(len(args)))
	}
	if req.Description != nil {
		args = append(args, *req.Description)
		sets = append(sets, "description = NULLIF($"+itoa(len(args))+", '')")
	}
	if req.Public != nil {
		args = append(args, *req.Public)
		sets = append(sets, "public = $"+itoa(len(args)))
	}
	if req.Timezone != nil {
		args = append(args, strings.TrimSpace(*req.Timezone))
		sets = append(sets, "timezone = NULLIF($"+itoa(len(args))+", '')")
	}
	if req.DefaultEngagementLevel != nil {
		args = append(args, *req.DefaultEngagementLevel)
		sets = append(sets, "default_engagement_level = $"+itoa(len(args)))
	}
	return strings.Join(sets, ", "), args, len(sets) > 0
}

// validSlug enforces a simple slug grammar so workspace slugs are safe in
// URLs and marketplace endpoints. Lowercase letters, digits, hyphens; 1..64.
// reservedCollectiveSlug is the slug of a collective's own workspace (ADR-0134).
// It is never a valid partner-facing slug: validSlug rejects the underscores and
// the invitee-username guard rejects it outright, so it cannot be minted via any
// partner path and only the migration / provisioning creates it.
const reservedCollectiveSlug = "__collective__"

func validSlug(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	if s == reservedCollectiveSlug {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-':
		default:
			return false
		}
	}
	return true
}

// itoa is a tiny stdlib-free helper used by dynamic SQL builders.
// (meter has its own; duplicating here so the registry doesn't import meter.)
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
