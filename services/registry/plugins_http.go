// plugins_http.go — Plugin and Skill CRUD endpoints (ADR-0062, Slice 11 + Slice 6).
//
// Routes:
//
//	POST   /v1/workspaces/{slug}/plugins             create plugin
//	GET    /v1/workspaces/{slug}/plugins              list plugins
//	GET    /v1/workspaces/{slug}/skills               list workspace skill library
//	GET    /v1/plugins/{id}                          get plugin
//	PATCH  /v1/plugins/{id}                          update plugin (name/description/version)
//	PATCH  /v1/plugins/{id}/primary_agent            set primary agent
//	POST   /v1/plugins/{id}/skills                   create skill (body encrypted server-side)
//	GET    /v1/plugins/{id}/skills                   list skills (frontmatter only)
//	GET    /v1/skills/{id}                           get skill with decrypted body
//	PATCH  /v1/skills/{id}                           update skill
//	DELETE /v1/skills/{id}                           delete skill
//	POST   /v1/agents/{id}/skills                    attach skill to agent
//	DELETE /v1/agents/{id}/skills/{skill_id}         detach skill from agent
//	GET    /v1/agents/{id}/skills                    list agent skills (with enabled flag)
//	PATCH  /v1/agents/{id}/skills/{skill_id}         toggle enabled flag
//	GET    /v1/agents/{id}/bundle/members            list co-agents in bundle
//	POST   /v1/agents/{id}/bundle/members            add agent to bundle
//	DELETE /v1/agents/{id}/bundle/{other_id}         remove agent from bundle
//	POST   /v1/agents/{id}/plugin/ensure             ensure agent has a plugin (idempotent)
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/skills"
	"github.com/eyelock/collective/libs/skillspec"
)

// validateSkill runs the agentskills.io conformance set (ADR-0081) against a
// skill's decomposed parts. It mechanically kebab-cases a fixable name in place
// and re-validates, so a Partner who types "Property Law" is corrected rather
// than rejected. Returns the (possibly corrected) name, the result, and whether
// the name was auto-corrected.
func validateSkill(name string, frontmatter json.RawMessage, body []byte) (string, skillspec.Result, bool) {
	var fm map[string]any
	if len(frontmatter) > 0 {
		_ = json.Unmarshal(frontmatter, &fm) // invalid JSON → nil map → flagged below
	}
	// The slug and the frontmatter name are the same value in this system, so
	// pass name as the slug; R5 (name-matches-directory) cannot fail here.
	res := skillspec.ValidateParts(name, fm, body, name)
	if res.NormalizedName != "" {
		corrected := res.NormalizedName
		res = skillspec.ValidateParts(corrected, fm, body, corrected)
		return corrected, res, true
	}
	return name, res, false
}

// validRuntimeMode reports whether m is an acceptable ADR-0138 runtime mode.
// "" is accepted (the column default 'sovereign' applies at the store).
func validRuntimeMode(m string) bool {
	return m == "" || m == "sovereign" || m == "native"
}

// findingsResponse renders validation errors as an honest, field-keyed envelope:
// `reason` is a one-line summary (surfaced by the web editor), `findings` is the
// structured list (consumed by the CLI / API).
func findingsResponse(res skillspec.Result) map[string]any {
	return map[string]any{
		"status":   "error",
		"reason":   res.Summary(),
		"findings": res.Errors(),
	}
}

// POST /v1/workspaces/{slug}/plugins
func (s *server) handleCreatePlugin(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")
	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, slug)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "workspace not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "plugin:write", "workspace", wsID); !ok {
		return
	}

	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Version     string `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if req.Name == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "name is required"})
		return
	}
	if req.Version == "" {
		req.Version = "0.1.0"
	}

	plugin, err := s.plugins.CreatePlugin(r.Context(), cid, wsID, req.Name, req.Description, req.Version)
	if err != nil {
		s.logger.Error("create plugin failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	respondJSON(w, http.StatusCreated, map[string]any{
		"id":          plugin.ID,
		"name":        plugin.Name,
		"description": plugin.Description,
		"version":     plugin.Version,
	})
}

// GET /v1/workspaces/{slug}/plugins
func (s *server) handleListPlugins(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")
	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, slug)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "workspace not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "plugin:read", "workspace", wsID); !ok {
		return
	}

	rows, err := s.plugins.ListPluginsForWorkspace(r.Context(), wsID)
	if err != nil {
		s.logger.Error("list plugins failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	type item struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Version     string `json:"version"`
	}
	out := make([]item, len(rows))
	for i, p := range rows {
		out[i] = item{p.ID, p.Name, p.Description, p.Version}
	}
	respondJSON(w, http.StatusOK, map[string]any{"plugins": out})
}

// POST /v1/plugins/{id}/skills
// Request: {"name": "...", "frontmatter": {...}, "body": "markdown text"}
// Body is encrypted server-side with the workspace's AES-256-GCM key.
func (s *server) handleCreateSkill(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	pluginID := r.PathValue("id")

	wsID, err := s.plugins.GetPluginWorkspaceID(r.Context(), pluginID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "plugin not found"})
		return
	}
	// Scope-aware gate (ADR-0134): a partner workspace uses skill:write on the
	// workspace; the collective workspace uses agent:manage_collective.
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}

	var req struct {
		Name        string          `json:"name"`
		Frontmatter json.RawMessage `json:"frontmatter"`
		Body        string          `json:"body"`
		RuntimeMode string          `json:"runtime_mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if len(req.Frontmatter) == 0 {
		req.Frontmatter = json.RawMessage(`{}`)
	}
	if !validRuntimeMode(req.RuntimeMode) {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "runtime_mode must be 'sovereign' or 'native'"})
		return
	}

	// Spec conformance (ADR-0081): auto-correct a mechanically-fixable name;
	// reject error-level findings by field; carry warnings to the response.
	name, res, _ := validateSkill(req.Name, req.Frontmatter, []byte(req.Body))
	if !res.OK() {
		respondJSON(w, http.StatusBadRequest, findingsResponse(res))
		return
	}
	req.Name = name

	wsUUID, err := uuid.Parse(wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "invalid workspace id"})
		return
	}
	ct, iv, err := skills.Encrypt(r.Context(), wsUUID, []byte(req.Body), s.keyStore)
	if err != nil {
		s.logger.Error("skill encrypt failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "encryption failed"})
		return
	}

	sk, err := s.plugins.CreateSkill(r.Context(), wsID, cid, req.Name, req.Frontmatter, ct, iv, req.RuntimeMode)
	if err != nil {
		if isSkillNameTaken(err) {
			respondSkillNameTaken(w)
			return
		}
		s.logger.Error("create skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}
	if err := s.plugins.AddSkillToPlugin(r.Context(), pluginID, sk.ID); err != nil {
		s.logger.Error("add skill to plugin failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}
	respondJSON(w, http.StatusCreated, map[string]any{
		"id":          sk.ID,
		"name":        sk.Name,
		"frontmatter": sk.Frontmatter,
		"warnings":    res.Warnings(),
	})
}

// GET /v1/plugins/{id}/skills
func (s *server) handleListSkills(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	pluginID := r.PathValue("id")

	wsID, err := s.plugins.GetPluginWorkspaceID(r.Context(), pluginID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "plugin not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "skill:read", "workspace", wsID); !ok {
		return
	}

	rows, err := s.plugins.ListSkillsForPlugin(r.Context(), pluginID)
	if err != nil {
		s.logger.Error("list skills failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	type item struct {
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		Frontmatter json.RawMessage `json:"frontmatter"`
	}
	out := make([]item, len(rows))
	for i, sk := range rows {
		out[i] = item{sk.ID, sk.Name, sk.Frontmatter}
	}
	respondJSON(w, http.StatusOK, map[string]any{"skills": out})
}

// GET /v1/plugins/{id}/agent-skills
// Returns the enabled skills contributed by the plugin's agents (read-only):
// these ship in the bundle but are edited on the agent, not the plugin.
func (s *server) handleListPluginAgentSkills(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	pluginID := r.PathValue("id")

	wsID, err := s.plugins.GetPluginWorkspaceID(r.Context(), pluginID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "plugin not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "skill:read", "workspace", wsID); !ok {
		return
	}

	rows, err := s.plugins.ListAgentSkillsForPlugin(r.Context(), pluginID)
	if err != nil {
		s.logger.Error("list plugin agent skills failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"skills": rows})
}

// POST /v1/agents/{id}/skills
// Request: {"skill_id": "..."}
func (s *server) handleAttachSkill(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")

	wsID, err := s.workspaces.WorkspaceOfAgent(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	// Scope-aware gate (ADR-0134): attaching a skill to a collective-workspace
	// agent is an admin act (agent:manage_collective); partner agents keep
	// skill:write on their workspace.
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}

	var req struct {
		SkillID string `json:"skill_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if req.SkillID == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "skill_id is required"})
		return
	}

	attached, err := s.plugins.AttachSkillToAgent(r.Context(), agentID, req.SkillID)
	if err != nil {
		s.logger.Error("attach skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	if !attached {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "skill not found"})
		return
	}
	respondJSON(w, http.StatusCreated, map[string]string{"status": "ok"})
}

// DELETE /v1/agents/{id}/skills/{skill_id}
func (s *server) handleDetachSkill(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")

	wsID, err := s.workspaces.WorkspaceOfAgent(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	// Scope-aware gate (ADR-0134): collective-workspace agent → admin act.
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}

	skillID := r.PathValue("skill_id")
	n, err := s.plugins.DetachSkillFromAgent(r.Context(), agentID, skillID)
	if err != nil {
		s.logger.Error("detach skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	if n == 0 {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "skill not attached"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- Slice 6 handlers -------------------------------------------------------

// GET /v1/plugins/{id}
func (s *server) handleGetPlugin(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	pluginID := r.PathValue("id")

	wsID, err := s.plugins.GetPluginWorkspaceID(r.Context(), pluginID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "plugin not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "plugin:read", "workspace", wsID); !ok {
		return
	}

	p, err := s.plugins.GetPlugin(r.Context(), pluginID)
	if err != nil {
		s.logger.Error("get plugin failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"id":               p.ID,
		"name":             p.Name,
		"description":      p.Description,
		"version":          p.Version,
		"primary_agent_id": p.PrimaryAgentID,
	})
}

// PATCH /v1/plugins/{id}
// Request: {"name": "...", "description": "...", "version": "..."}
func (s *server) handleUpdatePlugin(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	pluginID := r.PathValue("id")

	wsID, err := s.plugins.GetPluginWorkspaceID(r.Context(), pluginID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "plugin not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "plugin:write", "workspace", wsID); !ok {
		return
	}

	// Read current values to support partial patch.
	current, err := s.plugins.GetPlugin(r.Context(), pluginID)
	if err != nil {
		s.logger.Error("get plugin failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}

	var req struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
		Version     *string `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	name := current.Name
	desc := current.Description
	ver := current.Version
	if req.Name != nil {
		name = *req.Name
	}
	if req.Description != nil {
		desc = *req.Description
	}
	if req.Version != nil {
		ver = *req.Version
	}
	if name == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "name is required"})
		return
	}

	if err := s.plugins.UpdatePlugin(r.Context(), pluginID, name, desc, ver); err != nil {
		s.logger.Error("update plugin failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// PATCH /v1/plugins/{id}/primary_agent
// Request: {"agent_id": "..."}
func (s *server) handleSetPrimaryAgent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	pluginID := r.PathValue("id")

	wsID, err := s.plugins.GetPluginWorkspaceID(r.Context(), pluginID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "plugin not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "plugin:write", "workspace", wsID); !ok {
		return
	}

	var req struct {
		AgentID string `json:"agent_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if req.AgentID == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "agent_id is required"})
		return
	}

	if !s.requireAgentInWorkspace(w, r, cid, req.AgentID, wsID) {
		return
	}

	if err := s.plugins.SetPrimaryAgent(r.Context(), pluginID, req.AgentID); err != nil {
		s.logger.Error("set primary agent failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	// Also set agents.plugin_id so the agent is included in bundle assembly.
	if _, err := s.plugins.SetAgentPlugin(r.Context(), req.AgentID, pluginID); err != nil {
		s.logger.Error("set agent plugin_id failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GET /v1/skills/{id}
// Returns the skill with its decrypted body.
func (s *server) handleGetSkillWithBody(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	skillID := r.PathValue("id")

	sk, err := s.plugins.GetSkillWithBody(r.Context(), skillID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "skill not found"})
		return
	}

	// Need the workspace ID for the encryption key — look it up via the plugin.
	// GetSkillWithBody already fetched the skill; we need the plugin's workspace.
	// We re-derive via the skill's plugin: look up via a skills→plugin→workspace query.
	// For now we use GetPluginWorkspaceID with the plugin ID embedded in the skill.
	// Since skillRow doesn't carry plugin_id, we look up from plugins table via skill.
	// Use a helper: skills always belong to a plugin which belongs to a workspace.
	wsID, err := s.plugins.GetPluginWorkspaceIDForSkill(r.Context(), skillID)
	if err != nil {
		s.logger.Error("get workspace for skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "workspace lookup failed"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "skill:read", "workspace", wsID); !ok {
		return
	}

	wsUUID, err := uuid.Parse(wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "invalid workspace id"})
		return
	}
	plaintext, err := skills.Decrypt(r.Context(), wsUUID, sk.BodyEncrypted, sk.BodyIV, s.keyStore)
	if err != nil {
		s.logger.Error("skill decrypt failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "decryption failed"})
		return
	}
	// Derived Medallion grade + shield, each with a staleness flag (ADR-0148
	// §1/§3) — best-effort; a read miss just shows Ungraded rather than
	// failing the editor load. `grade` stays for back-compat with existing
	// callers of this response shape; `lifecycle` is the new first-class read.
	lifecycle, lerr := s.plugins.SkillLifecycle(r.Context(), skillID)
	if lerr != nil {
		s.logger.Warn("skill lifecycle read failed", "err", lerr, "skill", skillID)
	}

	// Import provenance (ADR-0152) — loud on the skill's own detail view, not
	// just the marketplace browse card (ADR-0161). nil for a native skill.
	resp := map[string]any{
		"id":           sk.ID,
		"name":         sk.Name,
		"frontmatter":  sk.Frontmatter,
		"body":         string(plaintext),
		"runtime_mode": sk.RuntimeMode,
		"revision":     skillRevision(sk),
		"lifecycle":    lifecycle,
		"grade":        lifecycle.Grade,
	}
	// The editor shows the working copy; this says how it relates to what
	// agents run (ADR-0186 §2/§5).
	if versions := s.skillVersionFields(r.Context(), cid, caller, skillID, wsID); versions != nil {
		resp["versions"] = versions
	}
	if status, serr := s.plugins.GetSkillImportStatus(r.Context(), skillID); serr == nil {
		resp["import_status"] = status
	}
	if imp, ok, ierr := s.plugins.GetExternalImport(r.Context(), skillID); ierr == nil && ok {
		shortCommit := imp.ResolvedCommit
		if len(shortCommit) > 7 {
			shortCommit = shortCommit[:7]
		}
		importObj := map[string]any{
			"source_url":            imp.SourceURL,
			"source_ref":            imp.SourceRef,
			"resolved_commit":       imp.ResolvedCommit,
			"resolved_commit_short": shortCommit,
			"skill_path":            imp.SkillPath,
			"imported_at":           imp.ImportedAt,
		}
		// Drift state (ADR-0181 §Slice 2): a pinned SHA is a labeled opt-out of
		// monitoring; everything else carries the last check + any known drift
		// so the detail view can badge "update available" honestly.
		if isPinnedRef(imp.SourceRef) {
			importObj["monitored"] = false
			importObj["monitor_note"] = "pinned @ " + shortCommit + " — updates not monitored by design; re-import with a branch ref to enable monitoring"
		} else {
			importObj["monitored"] = true
			importObj["update_available"] = imp.DriftCommit != ""
			if imp.LastCheckedAt != nil {
				importObj["last_checked_at"] = imp.LastCheckedAt.UTC().Format(time.RFC3339)
			}
			if imp.DriftCommit != "" {
				importObj["drift_commit"] = imp.DriftCommit
				importObj["drift_commit_short"] = shortSHA(imp.DriftCommit)
				if imp.DriftDetectedAt != nil {
					importObj["drift_detected_at"] = imp.DriftDetectedAt.UTC().Format(time.RFC3339)
				}
			}
		}
		resp["import"] = importObj
		// Rejection findings only matter, and only exist, once the shield has
		// rejected an import (ADR-0152 honesty amendment) — name what failed
		// rather than leaving a rejected skill's surface silent.
		if findings, ferr := s.plugins.GetRejectionFindings(r.Context(), skillID); ferr == nil && len(findings) > 0 {
			resp["rejection_findings"] = findings
		}
	}
	respondJSON(w, http.StatusOK, resp)
}

// PATCH /v1/skills/{id}
// Request: {"name": "...", "frontmatter": {...}, "body": "markdown text"}
func (s *server) handleUpdateSkill(w http.ResponseWriter, r *http.Request) {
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
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "skill not found"})
		return
	}
	// Scope-aware gate (ADR-0134): collective-workspace skill → admin act.
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}

	// Read current values to support partial patch.
	current, err := s.plugins.GetSkillWithBody(r.Context(), skillID)
	if err != nil {
		s.logger.Error("get skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}

	wsUUID, err := uuid.Parse(wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "invalid workspace id"})
		return
	}

	var req struct {
		Name        *string          `json:"name"`
		Frontmatter *json.RawMessage `json:"frontmatter"`
		Body        *string          `json:"body"`
		RuntimeMode *string          `json:"runtime_mode"`
		// Revision, when sent, is the revision the caller read.
		Revision *string `json:"revision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if req.Revision != nil && *req.Revision != skillRevision(current) {
		respondJSON(w, http.StatusConflict, map[string]string{"status": "stale", "reason": skillStaleReason})
		return
	}
	// Partial patch: keep the stored mode unless the caller supplies a valid one.
	runtimeMode := current.RuntimeMode
	if req.RuntimeMode != nil {
		if !validRuntimeMode(*req.RuntimeMode) {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "runtime_mode must be 'sovereign' or 'native'"})
			return
		}
		runtimeMode = *req.RuntimeMode
	}

	name := current.Name
	fm := current.Frontmatter
	if req.Name != nil {
		name = *req.Name
	}
	if req.Frontmatter != nil {
		fm = *req.Frontmatter
	}
	if len(fm) == 0 {
		fm = json.RawMessage(`{}`)
	}

	// The effective body is the patched value if supplied, otherwise the current
	// (decrypted) body — both create and update validate the whole skill so an
	// edit can never leave a non-conformant skill behind.
	effBody := []byte(nil)
	if req.Body != nil {
		effBody = []byte(*req.Body)
	} else {
		effBody, err = skills.Decrypt(r.Context(), wsUUID, current.BodyEncrypted, current.BodyIV, s.keyStore)
		if err != nil {
			s.logger.Error("skill decrypt failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "decryption failed"})
			return
		}
	}

	// Spec conformance (ADR-0081): same gate as create, on the merged values.
	validatedName, res, _ := validateSkill(name, fm, effBody)
	if !res.OK() {
		respondJSON(w, http.StatusBadRequest, findingsResponse(res))
		return
	}
	name = validatedName

	// Re-encrypt the body if provided; otherwise keep existing ciphertext.
	ct := current.BodyEncrypted
	iv := current.BodyIV
	if req.Body != nil {
		ct, iv, err = skills.Encrypt(r.Context(), wsUUID, []byte(*req.Body), s.keyStore)
		if err != nil {
			s.logger.Error("skill encrypt failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "encryption failed"})
			return
		}
	}

	save := func() error {
		if req.Revision != nil {
			return s.plugins.UpdateSkillAtRevision(r.Context(), skillID, *req.Revision, name, fm, ct, iv, runtimeMode)
		}
		return s.plugins.UpdateSkill(r.Context(), skillID, name, fm, ct, iv, runtimeMode)
	}
	if err := save(); err != nil {
		if errors.Is(err, errSkillRevisionStale) {
			respondJSON(w, http.StatusConflict, map[string]string{"status": "stale", "reason": skillStaleReason})
			return
		}
		if isSkillNameTaken(err) {
			respondSkillNameTaken(w)
			return
		}
		s.logger.Error("update skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "warnings": res.Warnings()})
}

// DELETE /v1/skills/{id}
func (s *server) handleDeleteSkill(w http.ResponseWriter, r *http.Request) {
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
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "skill not found"})
		return
	}
	// Scope-aware gate (ADR-0134): collective-workspace skill → admin act.
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}

	n, err := s.plugins.DeleteSkill(r.Context(), skillID)
	if err != nil {
		s.logger.Error("delete skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	if n == 0 {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "skill not found"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GET /v1/agents/{id}/skills
func (s *server) handleListAgentSkills(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")

	wsID, err := s.workspaces.WorkspaceOfAgent(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "skill:read", "workspace", wsID); !ok {
		return
	}

	rows, err := s.plugins.ListAgentSkills(r.Context(), agentID, wsID)
	if err != nil {
		s.logger.Error("list agent skills failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	type item struct {
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		Frontmatter json.RawMessage `json:"frontmatter"`
		Enabled     bool            `json:"enabled"`
	}
	out := make([]item, len(rows))
	for i, sk := range rows {
		out[i] = item(sk)
	}
	respondJSON(w, http.StatusOK, map[string]any{"skills": out})
}

// PATCH /v1/agents/{id}/skills/{skill_id}
// Request: {"enabled": bool}
func (s *server) handleToggleAgentSkill(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")

	wsID, err := s.workspaces.WorkspaceOfAgent(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	// Scope-aware gate (ADR-0134): collective-workspace agent → admin act.
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}

	skillID := r.PathValue("skill_id")
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}

	n, err := s.plugins.ToggleAgentSkill(r.Context(), agentID, skillID, req.Enabled)
	if err != nil {
		s.logger.Error("toggle agent skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	if n == 0 {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "skill not attached to agent"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// POST /v1/workspaces/{slug}/skills
// Creates a skill in the workspace skill library without attaching it to a plugin.
func (s *server) handleCreateWorkspaceSkill(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")

	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, slug)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "workspace not found"})
		return
	}
	// Scope-aware gate (ADR-0134): a skill in the collective workspace is an
	// admin act (agent:manage_collective); partner workspaces keep skill:write.
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}

	var req struct {
		Name        string          `json:"name"`
		Frontmatter json.RawMessage `json:"frontmatter"`
		Body        string          `json:"body"`
		RuntimeMode string          `json:"runtime_mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if len(req.Frontmatter) == 0 {
		req.Frontmatter = json.RawMessage(`{}`)
	}
	if !validRuntimeMode(req.RuntimeMode) {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "runtime_mode must be 'sovereign' or 'native'"})
		return
	}

	// Spec conformance (ADR-0081): auto-correct a mechanically-fixable name;
	// reject error-level findings by field; carry warnings to the response.
	name, res, _ := validateSkill(req.Name, req.Frontmatter, []byte(req.Body))
	if !res.OK() {
		respondJSON(w, http.StatusBadRequest, findingsResponse(res))
		return
	}
	req.Name = name

	wsUUID, err := uuid.Parse(wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "invalid workspace id"})
		return
	}
	ct, iv, err := skills.Encrypt(r.Context(), wsUUID, []byte(req.Body), s.keyStore)
	if err != nil {
		s.logger.Error("skill encrypt failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "encryption failed"})
		return
	}

	sk, err := s.plugins.CreateSkill(r.Context(), wsID, cid, req.Name, req.Frontmatter, ct, iv, req.RuntimeMode)
	if err != nil {
		if isSkillNameTaken(err) {
			respondSkillNameTaken(w)
			return
		}
		s.logger.Error("create workspace skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}
	respondJSON(w, http.StatusCreated, map[string]any{
		"id":          sk.ID,
		"name":        sk.Name,
		"frontmatter": sk.Frontmatter,
		"warnings":    res.Warnings(),
	})
}

// GET /v1/workspaces/{slug}/skills
// Returns all skills in the workspace skill library, with plugin membership context.
func (s *server) handleListWorkspaceSkills(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")

	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, slug)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "workspace not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "skill:read", "workspace", wsID); !ok {
		return
	}

	rows, err := s.plugins.ListWorkspaceSkills(r.Context(), cid, slug)
	if err != nil {
		s.logger.Error("list workspace skills failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	type skillOut struct {
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		Frontmatter json.RawMessage `json:"frontmatter"`
		PluginID    string          `json:"plugin_id,omitempty"`
		PluginName  string          `json:"plugin_name,omitempty"`
		Listed      bool            `json:"listed"`
	}
	out := make([]skillOut, len(rows))
	for i, r := range rows {
		out[i] = skillOut{
			ID:          r.ID,
			Name:        r.Name,
			Frontmatter: r.Frontmatter,
			PluginID:    r.PluginID,
			PluginName:  r.PluginName,
			Listed:      r.Listed,
		}
	}
	respondJSON(w, http.StatusOK, map[string]any{"skills": out})
}

// GET /v1/agents/{id}/bundle
// Returns other agents bundled with this agent (sharing the same plugin).
func (s *server) handleGetAgentBundle(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")

	wsID, err := s.workspaces.WorkspaceOfAgent(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "plugin:read", "workspace", wsID); !ok {
		return
	}

	agents, err := s.plugins.GetAgentBundleAgents(r.Context(), agentID)
	if err != nil {
		s.logger.Error("get agent bundle failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"agents": agents})
}

// POST /v1/agents/{id}/bundle/members
// Adds another agent to this agent's plugin bundle.
func (s *server) handleAgentBundleAdd(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")

	wsID, err := s.workspaces.WorkspaceOfAgent(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "plugin:write", "workspace", wsID); !ok {
		return
	}

	var req struct {
		AgentID string `json:"agent_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if req.AgentID == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "agent_id required"})
		return
	}
	if req.AgentID == agentID {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "cannot bundle agent with itself"})
		return
	}

	if !s.requireAgentInWorkspace(w, r, cid, req.AgentID, wsID) {
		return
	}

	// Ensure the primary agent has a plugin, then assign it to the other agent.
	pluginID, err := s.plugins.EnsureAgentPlugin(r.Context(), cid, wsID, agentID)
	if err != nil {
		s.logger.Error("ensure agent plugin failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	if _, err := s.plugins.SetAgentPlugin(r.Context(), req.AgentID, pluginID); err != nil {
		s.logger.Error("set agent plugin failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /v1/agents/{id}/bundle/members/{other_id}
// Removes another agent from this agent's plugin bundle. It gets a plugin of
// its own the next time one is ensured.
func (s *server) handleAgentBundleRemove(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")
	otherID := r.PathValue("other_id")

	wsID, err := s.workspaces.WorkspaceOfAgent(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "plugin:write", "workspace", wsID); !ok {
		return
	}

	detached, err := s.plugins.DetachAgentFromBundle(r.Context(), agentID, otherID)
	if err != nil {
		s.logger.Error("detach agent from bundle failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	if !detached {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found in this bundle"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// requireAgentInWorkspace answers 404 unless the agent belongs to workspace
// wsID of collective cid.
func (s *server) requireAgentInWorkspace(w http.ResponseWriter, r *http.Request, cid, agentID, wsID string) bool {
	agentWS, err := s.workspaces.WorkspaceOfAgent(r.Context(), cid, agentID)
	if err != nil || agentWS != wsID {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return false
	}
	return true
}

// POST /v1/agents/{id}/plugin/ensure
// Ensures the agent has a plugin so its bundle (and the "ynh install" command)
// is installable, even when the agent was wizard-built and never joined a plugin.
// Idempotent: returns the existing plugin_id if one is already set, otherwise
// creates a plugin named after the agent (EnsureAgentPlugin). Owner-only:
// requires plugin:write on the agent's workspace, mirroring other plugin writes.
//
// The git bundle assembly walks each plugin agent's enabled agent_skills
// (ListEnabledSkillsForAgent in loadBundle), so no plugin_skills sync is needed
// here — the agent's enabled skills are already surfaced by assembly.
func (s *server) handleEnsureAgentPlugin(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")

	wsID, err := s.workspaces.WorkspaceOfAgent(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "plugin:write", "workspace", wsID); !ok {
		return
	}

	pluginID, err := s.plugins.EnsureAgentPlugin(r.Context(), cid, wsID, agentID)
	if err != nil {
		s.logger.Error("ensure agent plugin failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "plugin_id": pluginID})
}

// GET /v1/skills/{id}/agents
// Returns all agents in the skill's workspace with their enabled status for this skill.
func (s *server) handleGetSkillAgents(w http.ResponseWriter, r *http.Request) {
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
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "skill not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "skill:read", "workspace", wsID); !ok {
		return
	}

	agents, err := s.plugins.GetWorkspaceAgentsForSkill(r.Context(), skillID, cid)
	if err != nil {
		s.logger.Error("get skill agents failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"agents": agents})
}
