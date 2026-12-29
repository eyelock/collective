// Internal collective marketplace HTTP handlers (ADR-0133 §4, S8, #349).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/skills"
)

// POST /v1/skills/{id}/list — owner opts a skill into the marketplace.
func (s *server) handleListSkill(w http.ResponseWriter, r *http.Request) {
	s.setSkillListed(w, r, true)
}

// POST /v1/skills/{id}/unlist — owner withdraws a skill from the marketplace.
// Already-pending install requests are unaffected — an owner may still decide
// them, since the requester already saw the listing before it was withdrawn.
func (s *server) handleUnlistSkill(w http.ResponseWriter, r *http.Request) {
	s.setSkillListed(w, r, false)
}

func (s *server) setSkillListed(w http.ResponseWriter, r *http.Request, listed bool) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, err := uuid.Parse(skillID); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid skill_id"))
		return
	}
	wsID, err := s.plugins.GetPluginWorkspaceIDForSkill(r.Context(), skillID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("skill not found"))
		return
	}
	if err != nil {
		s.logger.Error("get workspace for skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return
	}
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}
	if err := s.marketplace.SetSkillListed(r.Context(), skillID, listed); err != nil {
		s.logger.Error("set skill listed failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("update failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "listed": listed})
}

// GET /v1/workspaces/{slug}/marketplace/skills — browse listed skills owned
// by OTHER Partners in the same collective, each with its permission card.
func (s *server) handleBrowseMarketplace(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, r.PathValue("slug"))
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("workspace not found"))
		return
	}
	if err != nil {
		s.logger.Error("resolve workspace failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "skill:read", "workspace", wsID); !ok {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	rows, err := s.marketplace.ListMarketplaceSkills(r.Context(), cid, wsID, limit+1, offset)
	if err != nil {
		s.logger.Error("list marketplace skills failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	type item struct {
		SkillID        string   `json:"skill_id"`
		Name           string   `json:"name"`
		OwnerUsername  string   `json:"owner_username"`
		WorkspaceSlug  string   `json:"workspace_slug"`
		Grade          string   `json:"grade"`
		ShieldStatus   string   `json:"shield_status"`
		ListedAt       string   `json:"listed_at"`
		PermissionCard []string `json:"permission_card"`
		// Verified is true only once the shield has terminated clean —
		// distinguishes "nothing to flag" from "we haven't fully checked yet"
		// for the UI to render as a hard fail-closed cue (ADR-0147:88-90, #421).
		Verified bool `json:"capabilities_verified"`
	}
	out := make([]item, len(rows))
	for i, row := range rows {
		out[i] = item{
			SkillID: row.ID, Name: row.Name, OwnerUsername: row.OwnerUsername,
			WorkspaceSlug: row.WorkspaceSlug, Grade: row.Grade, ShieldStatus: row.ShieldStatus,
			ListedAt:       row.ListedAt,
			PermissionCard: permissionCard(row.Frontmatter, row.Body, row.ShieldStatus, row.Import),
			Verified:       row.ShieldStatus == "clean",
		}
	}
	respondJSON(w, http.StatusOK, out)
}

type createInstallRequestRequest struct {
	DestPluginID string `json:"dest_plugin_id"`
}

// POST /v1/marketplace/skills/{id}/install-requests — a Partner requests a
// copy of a listed skill into one of their own plugins.
func (s *server) handleCreateInstallRequest(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	sourceSkillID := r.PathValue("id")
	if _, err := uuid.Parse(sourceSkillID); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid skill_id"))
		return
	}
	var req createInstallRequestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	destPluginID := req.DestPluginID
	if _, err := uuid.Parse(destPluginID); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("dest_plugin_id is required and must be a valid id"))
		return
	}
	// The destination plugin must be the requester's own — gated the same way
	// skill creation into a plugin is gated (skill:write on the plugin's workspace).
	destWsID, err := s.plugins.GetPluginWorkspaceID(r.Context(), destPluginID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("destination plugin not found"))
		return
	}
	if err != nil {
		s.logger.Error("get plugin workspace failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return
	}
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", destWsID); !ok {
		return
	}
	id, err := s.marketplace.CreateInstallRequest(r.Context(), cid, sourceSkillID, caller, destPluginID)
	switch {
	case errors.Is(err, errAlreadyPending):
		respondJSON(w, http.StatusConflict, errBody(err.Error()))
		return
	case err != nil:
		s.logger.Error("create install request failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("request failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "request_id": id})
}

// GET /v1/skills/{id}/install-requests?status=pending — the owner's incoming
// request queue for one of their skills.
func (s *server) handleListInstallRequestsForSkill(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	skillID := r.PathValue("id")
	wsID, err := s.plugins.GetPluginWorkspaceIDForSkill(r.Context(), skillID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("skill not found"))
		return
	}
	if err != nil {
		s.logger.Error("get workspace for skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return
	}
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.marketplace.ListInstallRequestsForSkill(r.Context(), cid, skillID, r.URL.Query().Get("status"), limit+1, offset)
	if err != nil {
		s.logger.Error("list install requests failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	respondJSON(w, http.StatusOK, out)
}

// POST /v1/install-requests/{id}/approve — the source skill's owner approves,
// and the copy is performed inline: decrypt under the source workspace's key,
// re-encrypt under the destination workspace's key, insert as a new skill,
// link it into the requester's chosen plugin.
func (s *server) handleApproveInstallRequest(w http.ResponseWriter, r *http.Request) {
	s.decideInstallRequest(w, r, true)
}

// POST /v1/install-requests/{id}/decline
func (s *server) handleDeclineInstallRequest(w http.ResponseWriter, r *http.Request) {
	s.decideInstallRequest(w, r, false)
}

func (s *server) decideInstallRequest(w http.ResponseWriter, r *http.Request, approve bool) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	reqID := r.PathValue("id")
	req, err := s.marketplace.GetInstallRequest(r.Context(), cid, reqID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("install request not found"))
		return
	}
	if err != nil {
		s.logger.Error("get install request failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return
	}
	// Only the SOURCE skill's owner may decide — the requester cannot approve
	// their own request.
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", req.SourceWorkspace); !ok {
		return
	}
	if ok, reason := canDecideInstallRequest(req.Status); !ok {
		respondJSON(w, http.StatusConflict, errBody(reason))
		return
	}
	if !approve {
		if err := s.marketplace.DecideInstallRequest(r.Context(), cid, reqID, caller, "declined"); err != nil {
			s.logger.Error("decline install request failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, errBody("decline failed"))
			return
		}
		respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if err := s.marketplace.DecideInstallRequest(r.Context(), cid, reqID, caller, "approved"); err != nil {
		s.logger.Error("approve install request failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("approve failed"))
		return
	}
	newSkillID, err := s.copyInstalledSkill(r.Context(), req)
	if err != nil {
		s.logger.Error("install copy failed", "err", err, "request", reqID)
		_ = s.marketplace.MarkFailed(r.Context(), cid, reqID)
		if isSkillNameTaken(err) {
			respondJSON(w, http.StatusConflict, errBody("approved, but the copy failed and the request is now marked failed: "+errSkillNameTaken.Error()))
			return
		}
		respondJSON(w, http.StatusInternalServerError, errBody("approved, but the copy failed — the request is now marked failed"))
		return
	}
	if err := s.marketplace.MarkInstalled(r.Context(), cid, reqID, newSkillID); err != nil {
		s.logger.Error("mark installed failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("copy succeeded but recording it failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "installed_skill_id": newSkillID})
}

// copyInstalledSkill performs the actual cross-workspace copy of the source's
// live version: decrypt under the source workspace's key, re-encrypt under the
// destination's, insert as a new skill owned by the requester with the same
// evals (so the same content_hash, ADR-0186 §7), link it into their chosen
// plugin, and record the source version and its grade as "as of import"
// provenance (deliberately not a live link — the copy re-earns its own grade).
func (s *server) copyInstalledSkill(ctx context.Context, req installRequestRow) (string, error) {
	// The live version, never the owner's unpublished working copy (ADR-0186 §7).
	source, err := s.plugins.GetLiveSkillWithBody(ctx, req.SourceSkillID)
	if err != nil {
		return "", err
	}
	srcWsID, err := uuid.Parse(req.SourceWorkspace)
	if err != nil {
		return "", err
	}
	dstWsID, err := uuid.Parse(req.DestWorkspace)
	if err != nil {
		return "", err
	}
	plaintext, err := skills.Decrypt(ctx, srcWsID, source.BodyEncrypted, source.BodyIV, s.keyStore)
	if err != nil {
		return "", err
	}
	ciphertext, iv, err := skills.Encrypt(ctx, dstWsID, plaintext, s.keyStore)
	if err != nil {
		return "", err
	}
	grade, gerr := s.plugins.SkillGrade(ctx, req.SourceSkillID)
	if gerr != nil {
		grade = "" // best-effort provenance — a read miss doesn't block the install
	}
	createdID, err := s.plugins.CreateInstalledSkill(ctx, installedSkill{
		WorkspaceID: req.DestWorkspace, CollectiveID: req.CollectiveID,
		Name: source.Name, Frontmatter: source.Frontmatter,
		BodyEncrypted: ciphertext, BodyIV: iv, EvalsJSON: source.EvalsJSON,
		RuntimeMode:   source.RuntimeMode,
		SourceSkillID: req.SourceSkillID, SourceVersionID: source.VersionID, ImportedGrade: grade,
	})
	if err != nil {
		return "", err
	}
	if err := s.plugins.AddSkillToPlugin(ctx, req.DestPluginID, createdID); err != nil {
		return "", err
	}
	return createdID, nil
}
