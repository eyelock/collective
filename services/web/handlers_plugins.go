// Plugin/skill/token web handlers (ADR-0062, Slice 5 + Slice 6).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// --- Slice 5: install address ------------------------------------------------

// bundleURL is the address that installs one plugin: the only place it is built.
// The collective and workspace parts must be the slugs the plugin lives under;
// the registry answers 404 otherwise.
func (s *server) bundleURL(sess *session, slug, pluginID string) string {
	return strings.TrimRight(s.gitBaseURL, "/") + "/git/" + url.PathEscape(sess.CollectiveID) +
		"/" + url.PathEscape(slug) + "/" + url.PathEscape(pluginID)
}

// credentialURL shows where a username and token would go in a git URL. It
// keeps the URL's own scheme, host, port and path, and replaces any user info
// already there. It returns "" for a URL with no "scheme://".
func credentialURL(gitURL string) string {
	scheme, rest, ok := strings.Cut(gitURL, "://")
	if !ok {
		return ""
	}
	host, path := rest, ""
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		host, path = rest[:i], rest[i:]
	}
	host = host[strings.LastIndex(host, "@")+1:]
	return scheme + "://<username>:<pat>@" + host + path
}

// --- Slice 6: plugin list + detail ------------------------------------------

// GET /workspaces/{slug}/plugins
func (s *server) handlePluginList(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := PluginListPage{
		basePage: basePage{Title: slug + " — bundles", Me: sess, Section: "agents"},
		Slug:     slug,
	}

	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/plugins")
	if err != nil {
		page.Error = "Could not load plugins: " + err.Error()
		s.render(w, "plugins_list.html", page)
		return
	}
	if rows, ok := resp["plugins"].([]any); ok {
		for _, row := range rows {
			if m, ok := row.(map[string]any); ok {
				page.Plugins = append(page.Plugins, m)
			}
		}
	}
	s.render(w, "plugins_list.html", page)
}

// POST /workspaces/{slug}/plugins
func (s *server) handlePluginCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	description := r.FormValue("description")
	version := strings.TrimSpace(r.FormValue("version"))
	if version == "" {
		version = "0.1.0"
	}

	body, _ := json.Marshal(map[string]any{"name": name, "description": description, "version": version})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/plugins", body)
	if err != nil || status >= 400 {
		page := PluginListPage{
			basePage: basePage{Title: slug + " — bundles", Me: sess, Section: "agents"},
			Slug:     slug,
			Error:    registryError(respBody, status, err, "create plugin failed"),
		}
		s.render(w, "plugins_list.html", page)
		return
	}
	var created map[string]any
	_ = json.Unmarshal(respBody, &created)
	id, _ := created["id"].(string)
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/plugins/"+url.PathEscape(id), http.StatusSeeOther)
}

// GET /workspaces/{slug}/plugins/{plugin_id}
func (s *server) handlePluginDetail(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	pluginID := r.PathValue("plugin_id")

	page := PluginDetailPage{
		basePage: basePage{Title: slug + " — plugin", Me: sess, Section: "agents"},
		Slug:     slug,
		PluginID: pluginID,
		Notice:   s.pageMessage(w, r, "notice"),
	}

	plugin, err := s.registryGetJSON(r.Context(), sess, "/v1/plugins/"+url.PathEscape(pluginID))
	if err != nil {
		page.Error = "Could not load plugin: " + err.Error()
		s.render(w, "plugin_detail.html", page)
		return
	}
	page.Plugin = plugin

	// Agents for primary-agent picker
	agentsResp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/agents")
	if err == nil {
		if rows, ok := agentsResp["agents"].([]any); ok {
			for _, row := range rows {
				m, ok := row.(map[string]any)
				if !ok {
					continue
				}
				if why := leftOutOfBundles(m); why != "" {
					// The current primary stays, so the list still says who it
					// is, but it cannot be picked again.
					if str(m["agent_id"]) != str(plugin["primary_agent_id"]) {
						continue
					}
					m["left_out"] = why
				}
				page.Agents = append(page.Agents, m)
			}
		}
	}

	// Skills list (frontmatter only) — the editable "extra" plugin_skills layer.
	skillsResp, err := s.registryGetJSON(r.Context(), sess, "/v1/plugins/"+url.PathEscape(pluginID)+"/skills")
	if err == nil {
		if rows, ok := skillsResp["skills"].([]any); ok {
			for _, row := range rows {
				if m, ok := row.(map[string]any); ok {
					// Surface the frontmatter as its key names, not the raw
					// map[...] Go literal — the value arrives decoded.
					m["frontmatter_keys"] = frontmatterKeys(m["frontmatter"])
					page.Skills = append(page.Skills, m)
				}
			}
		}
	}

	// Agent-contributed skills (read-only) — what the plugin's agents ship.
	agentSkillsResp, err := s.registryGetJSON(r.Context(), sess, "/v1/plugins/"+url.PathEscape(pluginID)+"/agent-skills")
	if err == nil {
		if rows, ok := agentSkillsResp["skills"].([]any); ok {
			for _, row := range rows {
				if m, ok := row.(map[string]any); ok {
					page.AgentSkills = append(page.AgentSkills, m)
				}
			}
		}
	}

	page.GitURL = s.bundleURL(sess, slug, pluginID)
	page.ZipURL = page.GitURL + "?format=zip"
	page.PatURL = "/workspaces/" + url.PathEscape(slug) + "/tokens"

	s.render(w, "plugin_detail.html", page)
}

// POST /workspaces/{slug}/plugins/{plugin_id}
func (s *server) handlePluginUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	pluginID := r.PathValue("plugin_id")

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]any{
		"name":        strings.TrimSpace(r.FormValue("name")),
		"description": r.FormValue("description"),
		"version":     strings.TrimSpace(r.FormValue("version")),
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPut,
		"/v1/plugins/"+url.PathEscape(pluginID), body)
	if err != nil || status >= 400 {
		page := PluginDetailPage{
			basePage: basePage{Title: slug + " — plugin", Me: sess, Section: "agents"},
			Slug:     slug,
			PluginID: pluginID,
			Error:    registryError(respBody, status, err, "update plugin failed"),
		}
		s.render(w, "plugin_detail.html", page)
		return
	}
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/plugins/"+url.PathEscape(pluginID), http.StatusSeeOther)
}

// POST /workspaces/{slug}/plugins/{plugin_id}/primary-agent
func (s *server) handleSetPrimaryAgentWeb(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	pluginID := r.PathValue("plugin_id")

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]string{"agent_id": r.FormValue("agent_id")})
	_, _, _ = s.registryCall(r.Context(), sess, http.MethodPatch,
		"/v1/plugins/"+url.PathEscape(pluginID)+"/primary-agent", body)
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/plugins/"+url.PathEscape(pluginID), http.StatusSeeOther)
}

// leftOutOfBundles says why a plugin bundle does not hold this workspace agent
// row ("withdrawn" or "hidden"), and returns "" for one it does hold.
func leftOutOfBundles(a map[string]any) string {
	switch {
	case str(a["withdrawn_at"]) != "":
		return "withdrawn"
	case str(a["hidden_at"]) != "":
		return "hidden"
	}
	return ""
}

// --- Slice 6: skill editor --------------------------------------------------

// renderSkillEditor renders the skill editor with the per-user "auto-check as I
// type" toggle resolved from the preferences store (ADR-0133, default ON). One
// funnel so every editor render — GETs and error re-renders alike — carries the
// toggle's saved state.
func (s *server) renderSkillEditor(w http.ResponseWriter, r *http.Request, page SkillEditorPage) {
	sess := sessionFrom(r.Context())
	page.AutoCheck = s.skillsAutocheck(r.Context(), sess)
	page.DefaultRuntimeMode = s.skillsDefaultRuntimeMode(r.Context(), sess)
	page.NativeAllowed = s.collectiveNativeAllowed(r.Context(), sess)
	s.render(w, "skill_editor.html", page)
}

// collectiveNativeAllowed reports whether the collective permits Native runtime
// mode (ADR-0138) — used only to hide the Native option in the editor where it's
// forbidden. Best-effort: a registry blip defaults to false (hide it), the safe
// read. Enforcement is the run-prep resolution, not this UX hint.
func (s *server) collectiveNativeAllowed(ctx context.Context, sess *session) bool {
	resp, err := s.registryGetJSON(ctx, sess, "/v1/collectives/skills-native-allowed")
	if err != nil {
		return false
	}
	allowed, _ := resp["allowed"].(bool)
	return allowed
}

// GET /workspaces/{slug}/plugins/{plugin_id}/skills/new
func (s *server) handleSkillEditorNew(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	pluginID := r.PathValue("plugin_id")
	page := SkillEditorPage{
		basePage: basePage{Title: "New skill", Me: sess, Section: "agents"},
		Slug:     slug,
		PluginID: pluginID,
	}
	s.renderSkillEditor(w, r, page)
}

// POST /workspaces/{slug}/plugins/{plugin_id}/skills
func (s *server) handleSkillCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	pluginID := r.PathValue("plugin_id")

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	fmRaw := strings.TrimSpace(r.FormValue("frontmatter"))
	if fmRaw == "" {
		fmRaw = "{}"
	}
	body, _ := json.Marshal(map[string]any{
		"name":         strings.TrimSpace(r.FormValue("name")),
		"frontmatter":  json.RawMessage(fmRaw),
		"body":         r.FormValue("body"),
		"runtime_mode": r.FormValue("runtime_mode"),
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/plugins/"+url.PathEscape(pluginID)+"/skills", body)
	if err != nil || status >= 400 {
		page := SkillEditorPage{
			basePage: basePage{Title: "New skill", Me: sess, Section: "agents"},
			Slug:     slug,
			PluginID: pluginID,
			Error:    registryError(respBody, status, err, "create skill failed"),
		}
		s.renderSkillEditor(w, r, page)
		return
	}
	dest := "/workspaces/" + url.PathEscape(slug) + "/plugins/" + url.PathEscape(pluginID)
	if notice := skillWarningsNotice(respBody); notice != "" {
		dest = s.messageURL(w, r, dest, "notice", notice)
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

// skillWarningsNotice renders a registry create/update response's spec warnings
// as one human line for the plugin-detail notice banner. Empty when none.
func skillWarningsNotice(body []byte) string {
	var resp struct {
		Warnings []struct {
			Field   string `json:"field"`
			Message string `json:"message"`
		} `json:"warnings"`
	}
	if json.Unmarshal(body, &resp) != nil || len(resp.Warnings) == 0 {
		return ""
	}
	parts := make([]string, len(resp.Warnings))
	for i, wn := range resp.Warnings {
		parts[i] = wn.Field + ": " + wn.Message
	}
	return "Skill saved with warnings — " + strings.Join(parts, "; ")
}

// GET /workspaces/{slug}/plugins/{plugin_id}/skills/{skill_id}/edit
func (s *server) handleSkillEditorEdit(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	pluginID := r.PathValue("plugin_id")
	skillID := r.PathValue("skill_id")

	page := SkillEditorPage{
		basePage: basePage{Title: "Edit skill", Me: sess, Section: "agents"},
		Slug:     slug,
		PluginID: pluginID,
		SkillID:  skillID,
	}

	skill, err := s.registryGetJSON(r.Context(), sess,
		"/v1/skills/"+url.PathEscape(skillID))
	if err != nil {
		page.Error = "Could not load skill: " + err.Error()
		s.renderSkillEditor(w, r, page)
		return
	}
	page.Skill = skill
	loadLifecycleIntoPage(&page)
	s.loadEvalsIntoPage(r, sess, skillID, &page)
	s.loadSecurityIntoPage(r, sess, skillID, &page)
	s.loadGoldIntoPage(r, sess, skillID, &page)
	s.loadVersionsIntoPage(r, sess, skillID, &page)
	s.renderSkillEditor(w, r, page)
}

// loadLifecycleIntoPage reads the `lifecycle` field already present on the
// skill detail response (ADR-0148 §3) into typed page fields — no extra
// round trip, since the registry computes staleness alongside grade/shield
// on the same read that populated page.Skill.
func loadLifecycleIntoPage(page *SkillEditorPage) {
	lc, ok := page.Skill["lifecycle"].(map[string]any)
	if !ok {
		return
	}
	page.GradeStale, _ = lc["grade_stale"].(bool)
	page.GradeStaleReason, _ = lc["grade_stale_reason"].(string)
	page.ShieldStale, _ = lc["shield_stale"].(bool)
}

// POST /workspaces/{slug}/plugins/{plugin_id}/skills/{skill_id}
func (s *server) handleSkillUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	pluginID := r.PathValue("plugin_id")
	skillID := r.PathValue("skill_id")

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	fmRaw := strings.TrimSpace(r.FormValue("frontmatter"))
	if fmRaw == "" {
		fmRaw = "{}"
	}
	name := strings.TrimSpace(r.FormValue("name"))
	bodyText := r.FormValue("body")
	reqBody, _ := json.Marshal(map[string]any{
		"name":         name,
		"frontmatter":  json.RawMessage(fmRaw),
		"body":         bodyText,
		"runtime_mode": r.FormValue("runtime_mode"),
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPut,
		"/v1/skills/"+url.PathEscape(skillID), reqBody)
	if err != nil || status >= 400 {
		page := SkillEditorPage{
			basePage: basePage{Title: "Edit skill", Me: sess, Section: "agents"},
			Slug:     slug,
			PluginID: pluginID,
			SkillID:  skillID,
			Error:    registryError(respBody, status, err, "update skill failed"),
		}
		s.renderSkillEditor(w, r, page)
		return
	}
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/plugins/"+url.PathEscape(pluginID), http.StatusSeeOther)
}

// POST /workspaces/{slug}/plugins/{plugin_id}/skills/{skill_id}/delete
func (s *server) handleSkillDelete(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	pluginID := r.PathValue("plugin_id")
	skillID := r.PathValue("skill_id")
	_, _, _ = s.registryCall(r.Context(), sess, http.MethodDelete,
		"/v1/skills/"+url.PathEscape(skillID), nil)
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/plugins/"+url.PathEscape(pluginID), http.StatusSeeOther)
}

// --- Slice 6: workspace tokens (PATs) ----------------------------------------

// GET /workspaces/{slug}/tokens
func (s *server) handleTokenList(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := TokenListPage{
		basePage: basePage{Title: slug + " — API tokens", Me: sess, Section: "tokens"},
		Slug:     slug,
		NewToken: s.takeSecret(w, &sess.NewToken),
	}

	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/tokens")
	if err != nil {
		page.Error = "Could not load tokens: " + err.Error()
		s.render(w, "workspace_tokens.html", page)
		return
	}
	if rows, ok := resp["tokens"].([]any); ok {
		for _, row := range rows {
			if m, ok := row.(map[string]any); ok {
				page.Tokens = append(page.Tokens, m)
			}
		}
	}
	s.render(w, "workspace_tokens.html", page)
}

// POST /workspaces/{slug}/tokens
func (s *server) handleTokenCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	req := map[string]any{
		"name":  strings.TrimSpace(r.FormValue("name")),
		"scope": r.FormValue("scope"),
	}
	if exp := strings.TrimSpace(r.FormValue("expires_at")); exp != "" {
		// The form uses <input type="datetime-local"> → "2006-01-02T15:04" (no
		// zone). Normalise to RFC3339 for the registry; pass through if it's
		// already a full timestamp (older clients / direct RFC3339 input).
		if t, err := time.Parse("2006-01-02T15:04", exp); err == nil {
			exp = t.UTC().Format(time.RFC3339)
		}
		req["expires_at"] = exp
	}
	body, _ := json.Marshal(req)
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/tokens", body)
	if err != nil || status >= 400 {
		page := TokenListPage{
			basePage: basePage{Title: slug + " — API tokens", Me: sess, Section: "tokens"},
			Slug:     slug,
			Error:    registryError(respBody, status, err, "create token failed"),
		}
		s.render(w, "workspace_tokens.html", page)
		return
	}
	var created map[string]any
	_ = json.Unmarshal(respBody, &created)
	tok, _ := created["token"].(string)
	back := strings.TrimSpace(r.FormValue("back"))
	if !isLocalURL(back) {
		back = "/workspaces/" + url.PathEscape(slug) + "/tokens"
	}
	if tok != "" {
		s.stashSecret(&sess.NewToken, tok)
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// POST /workspaces/{slug}/tokens/{id}/revoke
func (s *server) handleTokenRevoke(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	tokenID := r.PathValue("id")
	_ = r.ParseForm()
	_, _, _ = s.registryCall(r.Context(), sess, http.MethodDelete,
		"/v1/workspaces/"+url.PathEscape(slug)+"/tokens/"+url.PathEscape(tokenID), nil)
	back := strings.TrimSpace(r.FormValue("back"))
	if !isLocalURL(back) {
		back = "/workspaces/" + url.PathEscape(slug) + "/tokens"
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// --- Slice 6: per-agent skills fragment (htmx) -------------------------------

// GET /workspaces/{slug}/agents/{id}/skills
// Returns an htmx fragment listing the agent's attached skills with toggle controls.
func (s *server) handleAgentSkillsList(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	agentID := r.PathValue("id")

	var agentSkills []map[string]any
	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+url.PathEscape(agentID)+"/skills")
	if err == nil {
		if rows, ok := resp["skills"].([]any); ok {
			for _, row := range rows {
				if m, ok := row.(map[string]any); ok {
					agentSkills = append(agentSkills, m)
				}
			}
		}
	}

	s.renderFragment(w, "fragment_agent_skills", map[string]any{
		"Me":          sess,
		"Slug":        slug,
		"AgentID":     agentID,
		"AgentSkills": agentSkills,
	})
}

// POST /workspaces/{slug}/agents/{id}/skill-toggle
// Toggles the enabled flag on an agent skill and re-renders the skills fragment.
func (s *server) handleAgentSkillToggle(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	agentID := r.PathValue("id")

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	skillID := r.FormValue("skill_id")
	enabled := r.FormValue("enabled") == "true"
	if enabled {
		body, _ := json.Marshal(map[string]string{"skill_id": skillID})
		_, _, _ = s.registryCall(r.Context(), sess, http.MethodPost,
			"/v1/agents/"+url.PathEscape(agentID)+"/skills", body)
	} else {
		_, _, _ = s.registryCall(r.Context(), sess, http.MethodDelete,
			"/v1/agents/"+url.PathEscape(agentID)+"/skills/"+url.PathEscape(skillID), nil)
	}

	// Re-render the fragment after toggle.
	var agentSkills []map[string]any
	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+url.PathEscape(agentID)+"/skills")
	if err == nil {
		if rows, ok := resp["skills"].([]any); ok {
			for _, row := range rows {
				if m, ok := row.(map[string]any); ok {
					agentSkills = append(agentSkills, m)
				}
			}
		}
	}
	s.renderFragment(w, "fragment_agent_skills", map[string]any{
		"Me":          sess,
		"Slug":        slug,
		"AgentID":     agentID,
		"AgentSkills": agentSkills,
	})
}

// --- Slice 6: workspace skill library -----------------------------------------

// SkillLibraryPage holds data for the workspace-level skills list page.
type SkillLibraryPage struct {
	basePage
	Slug   string
	Error  string
	Skills []map[string]any
}

// GET /workspaces/{slug}/skills
func (s *server) handleWorkspaceSkillsList(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := SkillLibraryPage{
		basePage: basePage{Title: slug + " — skills", Me: sess, Section: "skills"},
		Slug:     slug,
	}

	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/skills")
	if err == nil {
		if rows, ok := resp["skills"].([]any); ok {
			for _, row := range rows {
				if m, ok := row.(map[string]any); ok {
					// The registry list returns description inside frontmatter; lift
					// it to a top-level key so the list template can render it as a
					// column (mirrors the agents list's Description column).
					if _, has := m["description"]; !has {
						m["description"] = frontmatterDescription(m["frontmatter"])
					}
					page.Skills = append(page.Skills, m)
				}
			}
		}
	}
	s.render(w, "skills_list.html", page)
}

// frontmatterDescription pulls the "description" field out of a skill's
// frontmatter, which arrives either as a JSON-encoded string or as a decoded
// map depending on the pgx/json round-trip. Returns "" when absent.
func frontmatterDescription(fm any) string {
	switch v := fm.(type) {
	case map[string]any:
		if d, ok := v["description"].(string); ok {
			return d
		}
	case string:
		if v == "" {
			return ""
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(v), &m); err == nil {
			if d, ok := m["description"].(string); ok {
				return d
			}
		}
	}
	return ""
}

// frontmatterKeys returns the skill's frontmatter key names, sorted and
// comma-joined for display ("description, name") — never the raw map[...] Go
// literal. Handles fm as a decoded map or a JSON-encoded string (the same
// pgx/json round-trip ambiguity as frontmatterDescription). "" when absent.
func frontmatterKeys(fm any) string {
	var m map[string]any
	switch v := fm.(type) {
	case map[string]any:
		m = v
	case string:
		if v != "" {
			_ = json.Unmarshal([]byte(v), &m)
		}
	}
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

// frontmatterJSON returns the skill's frontmatter as a compact JSON string for
// round-tripping through a form field — never the raw map[...] Go literal. The
// value arrives as a decoded map (re-marshal it) or an already-JSON string
// (pass through). Returns "{}" when absent so the editor's parser always gets
// valid JSON to load and re-submit.
func frontmatterJSON(fm any) string {
	switch v := fm.(type) {
	case nil:
		return "{}"
	case string:
		if strings.TrimSpace(v) == "" {
			return "{}"
		}
		return v
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return "{}"
		}
		return string(b)
	}
}

// GET /workspaces/{slug}/skills/new
func (s *server) handleWorkspaceSkillNew(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := SkillEditorPage{
		basePage: basePage{Title: "New skill", Me: sess, Section: "skills"},
		Slug:     slug,
	}
	s.renderSkillEditor(w, r, page)
}

// POST /workspaces/{slug}/skills
func (s *server) handleWorkspaceSkillCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	fmRaw := strings.TrimSpace(r.FormValue("frontmatter"))
	if fmRaw == "" {
		fmRaw = "{}"
	}
	body, _ := json.Marshal(map[string]any{
		"name":         strings.TrimSpace(r.FormValue("name")),
		"frontmatter":  json.RawMessage(fmRaw),
		"body":         r.FormValue("body"),
		"runtime_mode": r.FormValue("runtime_mode"),
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/skills", body)
	if err != nil || status >= 400 {
		page := SkillEditorPage{
			basePage: basePage{Title: "New skill", Me: sess, Section: "skills"},
			Slug:     slug,
			Error:    registryError(respBody, status, err, "create skill failed"),
		}
		s.renderSkillEditor(w, r, page)
		return
	}
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills", http.StatusSeeOther)
}

// GET /workspaces/{slug}/skills/{id}/edit
func (s *server) handleWorkspaceSkillEdit(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")

	page := SkillEditorPage{
		basePage:   basePage{Title: "Edit skill", Me: sess, Section: "skills"},
		Slug:       slug,
		SkillID:    skillID,
		Imported:   r.URL.Query().Get("imported") == "1",
		Reimported: r.URL.Query().Get("reimported") == "1",
		Checked:    r.URL.Query().Get("checked") == "1",
		Promoted:   r.URL.Query().Get("promoted") == "1",
	}
	skill, err := s.registryGetJSON(r.Context(), sess, "/v1/skills/"+url.PathEscape(skillID))
	if err != nil {
		page.Error = "Could not load skill: " + err.Error()
		s.renderSkillEditor(w, r, page)
		return
	}
	page.Skill = skill
	// Capture-from-use "append" (ADR-0158, S5): if a drafted addendum is stashed
	// for this skill, pre-load the appended body into the textarea UNSAVED and
	// tell the Partner to review + Save. One-shot — a plain refresh reverts.
	if body, ok := s.takeCapturedBody(sess, skillID); ok {
		page.Skill["body"] = body
		page.Notice = "A drafted addition from your conversation is loaded below — review it and click Save to keep it. Nothing is saved until you do."
	}
	loadLifecycleIntoPage(&page)
	s.loadEvalsIntoPage(r, sess, skillID, &page)
	s.loadSecurityIntoPage(r, sess, skillID, &page)
	s.loadGoldIntoPage(r, sess, skillID, &page)
	s.loadVersionsIntoPage(r, sess, skillID, &page)
	s.renderSkillEditor(w, r, page)
}

// POST /workspaces/{slug}/skills/{id}
func (s *server) handleWorkspaceSkillUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	fmRaw := strings.TrimSpace(r.FormValue("frontmatter"))
	if fmRaw == "" {
		fmRaw = "{}"
	}
	name := strings.TrimSpace(r.FormValue("name"))
	reqBody, _ := json.Marshal(map[string]any{
		"name":         name,
		"frontmatter":  json.RawMessage(fmRaw),
		"body":         r.FormValue("body"),
		"runtime_mode": r.FormValue("runtime_mode"),
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPut,
		"/v1/skills/"+url.PathEscape(skillID), reqBody)
	if err != nil || status >= 400 {
		page := SkillEditorPage{
			basePage: basePage{Title: "Edit skill", Me: sess, Section: "skills"},
			Slug:     slug,
			SkillID:  skillID,
			Error:    registryError(respBody, status, err, "update skill failed"),
		}
		s.renderSkillEditor(w, r, page)
		return
	}
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills", http.StatusSeeOther)
}

// POST /workspaces/{slug}/skills/{id}/bronze — run an on-demand Bronze smoke run
// (ADR-0138). Proxies to the gateway (which owns the metered runtime) and swaps
// the result fragment into the editor. Who pays for the run is the collective's
// eval payer setting (ADR-0156 §4).
func (s *server) handleSkillBronzeRun(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	skillID := r.PathValue("id")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/skills/"+url.PathEscape(skillID)+"/evals/runs", estimateCodeBody(r, "bronze"))
	if err != nil || status >= 500 {
		s.renderFragment(w, "fragment_bronze_result", map[string]any{
			"Status": "error",
			"Detail": "Couldn't reach the eval engine. Try again in a moment.",
		})
		return
	}
	var res map[string]any
	if json.Unmarshal(body, &res) != nil {
		s.renderFragment(w, "fragment_bronze_result", map[string]any{
			"Status": "error", "Detail": "The eval engine returned an unreadable result.",
		})
		return
	}
	if status == http.StatusPreconditionRequired {
		res["detail"] = estimateNotShown
		w.Header().Set("HX-Trigger", `{"refreshEstimate":true}`)
	}
	// Normalise the gateway's snake_case BronzeResult into the fragment's fields.
	view := map[string]any{
		"Status":      res["status"],
		"SkillLoaded": res["skill_loaded"],
		"Prompt":      res["prompt"],
		"Output":      res["output"],
		"Detail":      res["detail"],
		"Model":       res["model"],
		"TotalTokens": res["total_tokens"],
		"KeySource":   res["key_source"],
	}
	if runID, _ := res["eval_id"].(string); runID != "" {
		view["CostPath"] = "/workspaces/" + url.PathEscape(r.PathValue("slug")) + "/skills/" +
			url.PathEscape(skillID) + "/eval-runs/" + url.PathEscape(runID) + "/cost"
		w.Header().Set("HX-Trigger", `{"refreshHistory":true}`)
	}
	s.renderFragment(w, "fragment_bronze_result", view)
	if e, ok := changedEstimate(status, body); ok {
		s.swapEstimate(w, r, sess, e)
	}
}

// POST /workspaces/{slug}/skills/{id}/delete
func (s *server) handleWorkspaceSkillDelete(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	_, _, _ = s.registryCall(r.Context(), sess, http.MethodDelete,
		"/v1/skills/"+url.PathEscape(skillID), nil)
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills", http.StatusSeeOther)
}

// POST /workspaces/{slug}/skills/{id}/frontmatter — saves name + frontmatter only.
func (s *server) handleWorkspaceSkillUpdateFrontmatter(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	fmRaw := strings.TrimSpace(r.FormValue("frontmatter"))
	if fmRaw == "" {
		fmRaw = "{}"
	}
	name := strings.TrimSpace(r.FormValue("name"))
	patch := map[string]any{
		"name":        name,
		"frontmatter": json.RawMessage(fmRaw),
	}
	// runtime_mode (ADR-0138) rides the metadata save. Only sent when present, so
	// a save from a context without the control leaves the stored mode untouched.
	if rm := r.FormValue("runtime_mode"); rm != "" {
		patch["runtime_mode"] = rm
	}
	reqBody, _ := json.Marshal(patch)
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPut,
		"/v1/skills/"+url.PathEscape(skillID), reqBody)
	if err != nil || status >= 400 {
		skill, _ := s.registryGetJSON(r.Context(), sess, "/v1/skills/"+url.PathEscape(skillID))
		s.renderSkillEditor(w, r, SkillEditorPage{
			basePage: basePage{Title: "Edit skill", Me: sess, Section: "skills"},
			Slug:     slug, SkillID: skillID, Skill: skill,
			Error: registryError(respBody, status, err, "save failed"),
		})
		return
	}
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills/"+url.PathEscape(skillID)+"/edit#frontmatter", http.StatusSeeOther)
}

// POST /workspaces/{slug}/skills/{id}/body — saves body only.
func (s *server) handleWorkspaceSkillUpdateBody(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	body := r.FormValue("body")
	reqBody, _ := json.Marshal(map[string]any{"body": body})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPut,
		"/v1/skills/"+url.PathEscape(skillID), reqBody)
	if err != nil || status >= 400 {
		skill, _ := s.registryGetJSON(r.Context(), sess, "/v1/skills/"+url.PathEscape(skillID))
		s.renderSkillEditor(w, r, SkillEditorPage{
			basePage: basePage{Title: "Edit skill", Me: sess, Section: "skills"},
			Slug:     slug, SkillID: skillID, Skill: skill,
			Error: registryError(respBody, status, err, "save failed"),
		})
		return
	}
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills/"+url.PathEscape(skillID)+"/edit#contents", http.StatusSeeOther)
}

// GET /workspaces/{slug}/skills/{id}/agents — htmx fragment listing agents with this skill.
func (s *server) handleSkillAgentsFragment(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")

	var agents []map[string]any
	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/skills/"+url.PathEscape(skillID)+"/agents")
	if err == nil {
		if rows, ok := resp["agents"].([]any); ok {
			for _, row := range rows {
				if m, ok := row.(map[string]any); ok {
					agents = append(agents, m)
				}
			}
		}
	}
	s.renderFragment(w, "fragment_skill_agents", map[string]any{
		"Me":          sess,
		"Slug":        slug,
		"SkillID":     skillID,
		"SkillAgents": agents,
	})
}

// POST /workspaces/{slug}/skills/{id}/agent-toggle — enable/disable a skill on an agent.
func (s *server) handleSkillAgentToggle(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	skillID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	agentID := r.FormValue("agent_id")
	enabled := r.FormValue("enabled") == "true"
	if enabled {
		body, _ := json.Marshal(map[string]string{"skill_id": skillID})
		_, _, _ = s.registryCall(r.Context(), sess, http.MethodPost,
			"/v1/agents/"+url.PathEscape(agentID)+"/skills", body)
	} else {
		_, _, _ = s.registryCall(r.Context(), sess, http.MethodDelete,
			"/v1/agents/"+url.PathEscape(agentID)+"/skills/"+url.PathEscape(skillID), nil)
	}
	s.handleSkillAgentsFragment(w, r)
}

// --- Slice 6: per-agent bundle fragment (htmx) --------------------------------

// GET /workspaces/{slug}/agents/{id}/bundle
// Returns an htmx fragment listing the agents bundled with this agent AND the
// "Get this agent locally" install block (ynh command + PAT link + ZIP).
//
// P1a: the install command must surface for ANY agent — including wizard-built
// ones that never joined a plugin. We idempotently ensure the agent has a plugin
// (owner-only on the registry side) so the workspace git bundle resolves and the
// ynh install command works. The git bundle assembly walks each plugin agent's
// enabled agent_skills, so the agent's enabled skills are already included.
func (s *server) handleAgentBundleFragment(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	agentID := r.PathValue("id")

	// Idempotently ensure the agent has a plugin so the bundle is installable.
	// Best-effort: a failure (e.g. non-owner) just omits the install block.
	ensureBody, ensureStatus, ensureErr := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/agents/"+url.PathEscape(agentID)+"/plugin/ensure", nil)
	var ensured struct {
		PluginID string `json:"plugin_id"`
	}
	_ = json.Unmarshal(ensureBody, &ensured)
	// The address names the plugin, so without its id there is nothing to show.
	canInstall := ensureErr == nil && ensureStatus < 400 && ensured.PluginID != ""

	var bundleAgents []map[string]any
	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+url.PathEscape(agentID)+"/bundle/members")
	if err == nil {
		if rows, ok := resp["agents"].([]any); ok {
			for _, row := range rows {
				if m, ok := row.(map[string]any); ok {
					bundleAgents = append(bundleAgents, m)
				}
			}
		}
	}

	// The "add" dropdown offers the workspace's agents, less this one, those
	// already bundled with it and those a bundle would leave out.
	bundled := map[string]bool{agentID: true}
	for _, m := range bundleAgents {
		bundled[str(m["id"])] = true
	}
	var workspaceAgents []map[string]any
	var hidden bool // this agent, which the bundle then leaves out
	wresp, werr := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/agents")
	if werr == nil {
		if rows, ok := wresp["agents"].([]any); ok {
			for _, row := range rows {
				if m, ok := row.(map[string]any); ok {
					if !bundled[str(m["agent_id"])] && leftOutOfBundles(m) == "" {
						workspaceAgents = append(workspaceAgents, m)
					}
					if at, _ := m["hidden_at"].(string); at != "" && m["agent_id"] == agentID {
						hidden = true
					}
				}
			}
		}
	}

	// "Get this agent locally" installs the plugin the agent is in, so name it.
	var gitURL, pluginName string
	if canInstall {
		gitURL = s.bundleURL(sess, slug, ensured.PluginID)
		if plugin, err := s.registryGetJSON(r.Context(), sess, "/v1/plugins/"+url.PathEscape(ensured.PluginID)); err == nil {
			pluginName, _ = plugin["name"].(string)
		}
	}

	s.renderFragment(w, "fragment_agent_bundle", map[string]any{
		"Me":              sess,
		"Slug":            slug,
		"AgentID":         agentID,
		"BundleAgents":    bundleAgents,
		"Hidden":          hidden,
		"WorkspaceAgents": workspaceAgents,
		"CanInstall":      canInstall,
		"PluginID":        ensured.PluginID,
		"PluginName":      pluginName,
		"GitURL":          gitURL,
		"ZipURL":          gitURL + "?format=zip",
		"PatURL":          "/workspaces/" + url.PathEscape(slug) + "/tokens",
	})
}

// POST /workspaces/{slug}/agents/{id}/bundle/add
// Adds an agent to this agent's plugin bundle.
func (s *server) handleAgentBundleAdd(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	otherID := r.FormValue("agent_id")
	body, _ := json.Marshal(map[string]string{"agent_id": otherID})
	_, _, _ = s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/agents/"+url.PathEscape(agentID)+"/bundle/members", body)

	s.handleAgentBundleFragment(w, r)
}

// POST /workspaces/{slug}/agents/{id}/bundle/remove/{other_id}
// Removes an agent from this agent's plugin bundle.
func (s *server) handleAgentBundleRemove(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	otherID := r.PathValue("other_id")

	_, _, _ = s.registryCall(r.Context(), sess, http.MethodDelete,
		"/v1/agents/"+url.PathEscape(agentID)+"/bundle/members/"+url.PathEscape(otherID), nil)

	s.handleAgentBundleFragment(w, r)
}

// registryError formats a human-readable error from a failed registry call.
func registryError(body []byte, status int, err error, fallback string) string {
	if err != nil {
		return fmt.Sprintf("%s: %v", fallback, err)
	}
	var envelope struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal(body, &envelope) == nil && envelope.Reason != "" {
		return envelope.Reason
	}
	return fmt.Sprintf("%s (HTTP %d)", fallback, status)
}
