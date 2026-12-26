package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
)

// Skill versions (ADR-0186 §4): an editor's saves change only the working
// copy; skill:publish chooses which version agents run.

// requireSkillWorkspace resolves the skill's workspace and applies the
// scope-aware gate for perm. ok=false means a response was written.
func (s *server) requireSkillWorkspace(w http.ResponseWriter, r *http.Request, perm string) (cid, caller, skillID, wsID string, ok bool) {
	if cid = s.requireCollective(w, r); cid == "" {
		return
	}
	if caller = s.requireCaller(w, r); caller == "" {
		return
	}
	skillID = r.PathValue("id")
	var err error
	if wsID, err = s.plugins.GetPluginWorkspaceIDForSkill(r.Context(), skillID); err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "skill not found"})
		return
	}
	if perm == "skill:read" {
		ok = s.requirePermission(w, r, cid, caller, perm, "workspace", wsID)
	} else {
		ok = s.requireWorkspaceSkillManage(w, r, cid, caller, perm, wsID)
	}
	return
}

// canWorkspaceSkillManage is requireWorkspaceSkillManage's question without
// the response: whether the caller could, so a read can say so.
func (s *server) canWorkspaceSkillManage(ctx context.Context, cid, caller, partnerPerm, workspaceID string) (bool, error) {
	scope, err := s.workspaces.WorkspaceOwnerScope(ctx, cid, workspaceID)
	if err != nil {
		return false, err
	}
	if scope == "collective" {
		return s.rbac.HasPermission(ctx, cid, caller, "agent:manage_collective", ScopeCollective, cid)
	}
	return s.rbac.HasPermission(ctx, cid, caller, partnerPerm, "workspace", workspaceID)
}

// skillVersionFields is the version block of GET /v1/skills/{id}: live, the
// draft beside it, whether there are unpublished changes, and whether the
// caller may publish. Best-effort, like the lifecycle beside it.
func (s *server) skillVersionFields(ctx context.Context, cid, caller, skillID, wsID string) map[string]any {
	if s.skillVersions == nil {
		return nil
	}
	st, err := s.skillVersions.SkillVersionState(ctx, skillID)
	if err != nil {
		s.logger.Warn("skill version state read failed", "err", err, "skill", skillID)
		return nil
	}
	out := map[string]any{
		"live":                map[string]any{"version_id": st.LiveVersionID, "seq": st.LiveSeq},
		"draft":               nil,
		"unpublished_changes": st.Unpublished,
	}
	if st.Unpublished {
		draft := map[string]any{"version_id": nil, "seq": nil}
		if st.DraftVersionID != "" {
			draft["version_id"], draft["seq"] = st.DraftVersionID, st.DraftSeq
		}
		lc, lerr := s.skillVersions.DraftLifecycle(ctx, skillID, st.CollectiveID, st.WorkingHash)
		if lerr != nil {
			s.logger.Warn("draft lifecycle read failed", "err", lerr, "skill", skillID)
		}
		draft["lifecycle"] = lc
		out["draft"] = draft
	}
	can, err := s.canWorkspaceSkillManage(ctx, cid, caller, "skill:publish", wsID)
	if err != nil {
		s.logger.Warn("publish permission check failed", "err", err, "skill", skillID)
	}
	out["can_publish"] = can
	return out
}

// GET /v1/skills/{id}/versions — newest first (ADR-0139 offset pages).
func (s *server) handleListSkillVersions(w http.ResponseWriter, r *http.Request) {
	_, _, skillID, _, ok := s.requireSkillWorkspace(w, r, "skill:read")
	if !ok {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.skillVersions.ListSkillVersions(r.Context(), skillID, limit+1, offset)
	if err != nil {
		s.logger.Error("list skill versions failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, pageOf(w, r, out, limit, offset))
}

// GET /v1/skills/{id}/live-history — the switch log, newest first.
func (s *server) handleListSkillLiveHistory(w http.ResponseWriter, r *http.Request) {
	_, _, skillID, _, ok := s.requireSkillWorkspace(w, r, "skill:read")
	if !ok {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.skillVersions.ListSkillLiveHistory(r.Context(), skillID, limit+1, offset)
	if err != nil {
		s.logger.Error("list skill live history failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, pageOf(w, r, out, limit, offset))
}

// pageOf trims a limit+1 read to limit and advertises the next page.
func pageOf[T any](w http.ResponseWriter, r *http.Request, rows []T, limit, offset int) []T {
	if len(rows) > limit {
		rows = rows[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	return rows
}

// POST /v1/skills/{id}/live — { version_id?, reason? }
//
// Without version_id, freezes the working copy and makes it live ("Make
// live"). With one, points live at that earlier version ("Roll back").
// Gated on skill:publish (collective admin for a collective-owned skill).
func (s *server) handleMakeSkillLive(w http.ResponseWriter, r *http.Request) {
	_, caller, skillID, _, ok := s.requireSkillWorkspace(w, r, "skill:publish")
	if !ok {
		return
	}
	var req struct {
		VersionID string `json:"version_id"`
		Reason    string `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON body"})
			return
		}
	}
	req.VersionID = strings.TrimSpace(req.VersionID)
	if req.VersionID != "" {
		if _, err := uuid.Parse(req.VersionID); err != nil {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "version_id must be a UUID"})
			return
		}
	}
	reason := strings.TrimSpace(req.Reason)
	if len(reason) > 500 {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "reason is limited to 500 characters"})
		return
	}
	if reason == "" {
		reason = "make live"
		if req.VersionID != "" {
			reason = "roll back"
		}
	}
	res, err := s.skillVersions.MakeSkillLive(r.Context(), skillID, req.VersionID, caller, reason)
	if errors.Is(err, errShieldNotClean) {
		respondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": errShieldNotClean.Error()})
		return
	}
	if isVersionNotFound(err) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "version not found"})
		return
	}
	if isSkillNameTaken(err) {
		respondSkillNameTaken(w)
		return
	}
	if err != nil {
		s.logger.Error("make skill live failed", "err", err, "skill", skillID)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	respondJSON(w, http.StatusOK, res)
}
