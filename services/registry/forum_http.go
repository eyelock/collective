// RBAC-gated forum administration (Phase 3 #4 / ADR-0050 §2).
//
//	POST /v1/forums                 — create a forum   (channel:create)
//	POST /v1/forums/{id}/slack-bind  — bind a Slack ch.  (channel:manage)
//
// Both are collective-scoped: only collective.admin holds channel:* by default
// (postgres-init seeds the grant). RBAC is enforced here in the registry, never
// in web/CLI (ADR-0037); collective_id comes from the forwarded JWT (ADR-0021).
package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

type createForumRequest struct {
	Slug                  string `json:"slug"`
	Name                  string `json:"name"`
	Description           string `json:"description"`
	DiscussionsRestricted bool   `json:"discussions_restricted"`
	IsAnnouncement        bool   `json:"is_announcement"`
}

// POST /v1/forums
func (s *server) handleCreateForum(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "channel:create", ScopeCollective, cid) {
		return
	}
	var req createForumRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	req.Slug = strings.TrimSpace(req.Slug)
	req.Name = strings.TrimSpace(req.Name)
	if req.Slug == "" || req.Name == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "slug and name are required"})
		return
	}
	id := uuid.New().String()
	if err := s.forums.CreateForum(r.Context(), forumInsert{
		ID:                    id,
		CollectiveID:          cid,
		ScopeType:             "collective",
		ScopeID:               cid,
		Slug:                  req.Slug,
		Name:                  req.Name,
		Description:           req.Description,
		DiscussionsRestricted: req.DiscussionsRestricted,
		IsAnnouncement:        req.IsAnnouncement,
		CreatedBy:             caller,
	}); err != nil {
		s.logger.Error("create forum failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "forum_id": id})
}

type bindForumSlackRequest struct {
	SlackChannelID string `json:"slack_channel_id"`
}

// POST /v1/forums/{id}/slack-bind
func (s *server) handleBindForumSlack(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "channel:manage", ScopeCollective, cid) {
		return
	}
	forumID := r.PathValue("id")
	if _, err := uuid.Parse(forumID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid forum id"})
		return
	}
	var req bindForumSlackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	affected, err := s.forums.BindForumSlack(r.Context(), cid, forumID, strings.TrimSpace(req.SlackChannelID))
	if err != nil {
		s.logger.Error("bind forum slack failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "bind failed"})
		return
	}
	if affected == 0 {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "forum not found"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// POST /v1/forums/{id}/archive — soft-delete (archived_at flag; the row stays
// for audit + the future retention sweep, never a hard DELETE). Requires
// channel:manage at the forum's scope (channel.owner, granted to the creator
// at mint) or at collective scope (admins). Idempotent on an archived forum.
func (s *server) handleArchiveForum(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	forumID := r.PathValue("id")
	if _, err := uuid.Parse(forumID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid forum id"})
		return
	}
	_, archived, found, err := s.forums.ForumOwnership(r.Context(), cid, forumID)
	if err != nil {
		s.logger.Error("forum lookup failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if !found {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "forum not found"})
		return
	}
	// channel:manage at the forum's own scope (channel.owner, granted at mint)
	// or at collective scope (admins). Pure RBAC — created_by is audit data.
	allowed, err := s.rbac.HasPermission(r.Context(), cid, caller, "channel:manage", ScopeChannel, forumID)
	if err == nil && !allowed {
		allowed, err = s.rbac.HasPermission(r.Context(), cid, caller, "channel:manage", ScopeCollective, cid)
	}
	if err != nil {
		s.logger.Error("permission check failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return
	}
	if !allowed {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only the forum's owner or a collective admin can archive it"})
		return
	}
	if archived {
		respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if err := s.forums.ArchiveForum(r.Context(), cid, forumID, caller); err != nil {
		s.logger.Error("archive forum failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "archive failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
