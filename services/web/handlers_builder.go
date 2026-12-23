// Agent builder wizard — Wave 2 C4.
//
// 5 steps: identify → engagement → behaviour → access → confirm. State
// persists in the registry's agent_drafts table (not session), so the
// Partner can resume across browser restart.
//
// Routing:
//
//	GET  /workspaces/{slug}/agents/new                            — start (creates draft) or resume latest
//	GET  /workspaces/{slug}/agents/new/{draft_id}/step/{step}     — render step N
//	POST /workspaces/{slug}/agents/new/{draft_id}/step/{step}     — save step inputs, advance
//	POST /workspaces/{slug}/agents/new/{draft_id}/save            — atomic save (creates agent)
//	POST /workspaces/{slug}/agents/new/{draft_id}/discard         — discard draft
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type BuilderPage struct {
	basePage
	Slug        string
	DraftID     string
	CurrentStep int
	Draft       map[string]any
	Error       string
	Notice      string
	// ACLOptions backs the step-4 subject <select> (name picker, value =
	// canonical subject). ACLDisplay maps a canonical subject back to its
	// label for the step-5 confirm read-back. Populated only on steps 4–5.
	ACLOptions []NameOption
	ACLDisplay map[string]string
	// Models backs the step-3 vendor/model picker (ADR-0119) — the enabled
	// catalogue rows. Populated only on step 3.
	Models []map[string]any
	// PreferredModelDisplay/Retired/Replacement enrich the raw preferred_model
	// pin (ADR-0149) for the step-5 review read-back. Populated only on step 5.
	PreferredModelDisplay     string
	PreferredModelRetired     bool
	PreferredModelReplacement string
}

// handleBuilderStart is the entry point — POST in disguise:
// if no current partner draft, create one; redirect to its step.
// If the partner has an existing draft in this workspace, resume the most
// recent one.
func (s *server) handleBuilderStart(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")

	// Look for an existing draft first (resume semantics)
	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/agent-drafts")
	if err == nil {
		if list := listFromMap(resp, "drafts"); len(list) > 0 {
			d := list[0]
			draftID, _ := d["draft_id"].(string)
			step := intFromAny(d["current_step"], 1)
			http.Redirect(w, r, builderStepPath(slug, draftID, step), http.StatusSeeOther)
			return
		}
	}

	// Otherwise create a new draft
	body, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/agent-drafts", []byte(`{}`))
	if err != nil || status != http.StatusOK {
		http.Error(w, "could not start a new agent draft", http.StatusBadGateway)
		return
	}
	var created map[string]any
	_ = json.Unmarshal(body, &created)
	draftID, _ := created["draft_id"].(string)
	if draftID == "" {
		http.Error(w, "could not start a new agent draft", http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, builderStepPath(slug, draftID, 1), http.StatusSeeOther)
}

// handleBuilderStep renders step N of the wizard.
func (s *server) handleBuilderStep(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	draftID := r.PathValue("draft_id")
	step, _ := strconv.Atoi(r.PathValue("step"))
	if step < 1 || step > 5 {
		step = 1
	}

	d, err := s.loadDraft(r, sess, draftID)
	if err != nil {
		http.Error(w, "draft not found", http.StatusNotFound)
		return
	}
	page := BuilderPage{
		basePage:    basePage{Title: "New agent", Me: sess, Section: "agents"},
		Slug:        slug,
		DraftID:     draftID,
		CurrentStep: step,
		Draft:       d,
	}
	if step == 3 {
		page.Models = s.fetchLLMModels(r.Context(), sess)
	}
	if step >= 4 {
		page.ACLOptions, page.ACLDisplay = s.aclSubjectChoices(r.Context(), sess)
	}
	if step == 5 {
		if model, _ := d["preferred_model"].(string); model != "" {
			vendor, _ := d["preferred_vendor"].(string)
			page.PreferredModelDisplay, page.PreferredModelRetired, page.PreferredModelReplacement =
				s.resolvePreferredModel(r.Context(), sess, vendor, model)
		}
	}
	s.render(w, "builder.html", page)
}

// handleBuilderStepSave validates the inputs for the current step, merges
// them into the draft JSONB, and redirects to the next step (or the same
// step on validation error).
func (s *server) handleBuilderStepSave(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	draftID := r.PathValue("draft_id")
	step, _ := strconv.Atoi(r.PathValue("step"))

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	patch := map[string]any{}
	switch step {
	case 1:
		name := strings.TrimSpace(r.FormValue("name"))
		desc := strings.TrimSpace(r.FormValue("description"))
		if name == "" {
			s.renderBuilderErr(w, r, sess, slug, draftID, step, "Name is required.")
			return
		}
		patch["name"] = name
		patch["description"] = desc
	case 2:
		levels := r.Form["engagement_levels"]
		if len(levels) == 0 {
			s.renderBuilderErr(w, r, sess, slug, draftID, step, "Select at least one engagement level.")
			return
		}
		patch["engagement_levels"] = levels
	case 3:
		patch["system_prompt"] = r.FormValue("system_prompt")
		rf := strings.TrimSpace(r.FormValue("response_field"))
		if rf == "" {
			rf = "answer"
		}
		patch["response_field"] = rf
		patch["risk_level"] = strings.TrimSpace(r.FormValue("risk_level"))
		// ADR-0119: the picker submits "vendor|model"; store both typed fields.
		pv, pm := splitModelPick(r.FormValue("model_pick"))
		patch["preferred_vendor"] = pv
		patch["preferred_model"] = pm
	case 4:
		// ACL editor — parallel arrays of subjects + levels. Subjects arrive as
		// canonical values from the name picker ("open", "collective", or
		// "partner:<uuid>"). Validate each so a stale or crafted value can't slip
		// a non-resolving subject (e.g. a free-typed "partner:<username>") into
		// the draft — that was the silent-no-op trap the picker replaces.
		subjects := r.Form["acl_subject"]
		levels := r.Form["acl_level"]
		acls := []map[string]string{}
		for i := range subjects {
			subj := strings.TrimSpace(subjects[i])
			if subj == "" {
				continue
			}
			if !isCanonicalACLSubject(subj) {
				s.renderBuilderErr(w, r, sess, slug, draftID, step,
					"Pick a member, open, or collective for each access row.")
				return
			}
			lvl := "full"
			if i < len(levels) {
				lvl = levels[i]
			}
			acls = append(acls, map[string]string{"subject": subj, "level": lvl})
		}
		patch["acls"] = acls
	case 5:
		// Confirm step has no inputs — fall through to save
		s.handleBuilderSaveInner(w, r, sess, slug, draftID)
		return
	}

	// Persist the patch + advance
	next := step + 1
	if next > 5 {
		next = 5
	}
	body, _ := json.Marshal(map[string]any{
		"draft":        patch,
		"current_step": next,
	})
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPatch,
		"/v1/agent-drafts/"+url.PathEscape(draftID), body)
	if err != nil || status != http.StatusOK {
		http.Error(w, "save step failed", http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, builderStepPath(slug, draftID, next), http.StatusSeeOther)
}

// handleBuilderSave performs the atomic save (step 5 confirm button).
func (s *server) handleBuilderSave(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	draftID := r.PathValue("draft_id")
	s.handleBuilderSaveInner(w, r, sess, slug, draftID)
}

func (s *server) handleBuilderSaveInner(w http.ResponseWriter, r *http.Request, sess *session, slug, draftID string) {
	body, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/agent-drafts/"+url.PathEscape(draftID)+"/save", nil)
	if err != nil || status != http.StatusOK {
		// Re-render step 5 with the upstream message
		msg := "Save failed."
		var parsed map[string]any
		if err := json.Unmarshal(body, &parsed); err == nil {
			if reason, ok := parsed["reason"].(string); ok && reason != "" {
				msg = reason
			}
		}
		s.renderBuilderErr(w, r, sess, slug, draftID, 5, msg)
		return
	}
	var parsed map[string]any
	_ = json.Unmarshal(body, &parsed)
	agentID, _ := parsed["agent_id"].(string)
	if agentID == "" {
		http.Redirect(w, r, "/workspace/agents", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/workspace/agents/"+agentID, http.StatusSeeOther)
}

// handleBuilderDiscard deletes the draft and bounces back to the agents list.
func (s *server) handleBuilderDiscard(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	draftID := r.PathValue("draft_id")
	_, _, _ = s.registryCall(r.Context(), sess, http.MethodDelete,
		"/v1/agent-drafts/"+url.PathEscape(draftID), nil)
	http.Redirect(w, r, "/workspace/agents", http.StatusSeeOther)
}

// renderBuilderErr re-renders the current step with an error banner.
func (s *server) renderBuilderErr(w http.ResponseWriter, r *http.Request, sess *session, slug, draftID string, step int, msg string) {
	d, _ := s.loadDraft(r, sess, draftID)
	page := BuilderPage{
		basePage:    basePage{Title: "New agent", Me: sess, Section: "agents"},
		Slug:        slug,
		DraftID:     draftID,
		CurrentStep: step,
		Draft:       d,
		Error:       msg,
	}
	if step == 3 {
		page.Models = s.fetchLLMModels(r.Context(), sess)
	}
	if step >= 4 {
		page.ACLOptions, page.ACLDisplay = s.aclSubjectChoices(r.Context(), sess)
	}
	if step == 5 {
		if model, _ := d["preferred_model"].(string); model != "" {
			vendor, _ := d["preferred_vendor"].(string)
			page.PreferredModelDisplay, page.PreferredModelRetired, page.PreferredModelReplacement =
				s.resolvePreferredModel(r.Context(), sess, vendor, model)
		}
	}
	s.render(w, "builder.html", page)
}

func (s *server) loadDraft(r *http.Request, sess *session, draftID string) (map[string]any, error) {
	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agent-drafts/"+url.PathEscape(draftID))
	if err != nil {
		return nil, err
	}
	if rawDraft, ok := resp["draft"].(map[string]any); ok {
		return rawDraft, nil
	}
	// Some pgx encodings give json.RawMessage as a string; unwrap.
	if s, ok := resp["draft"].(string); ok {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err == nil {
			return m, nil
		}
	}
	return map[string]any{}, nil
}

func builderStepPath(_ string, draftID string, step int) string {
	return "/workspace/agents/new/" + url.PathEscape(draftID) + "/step/" + strconv.Itoa(step)
}

// isCanonicalACLSubject reports whether s is a subject the registry accepts:
// "open", "collective", or "partner:<uuid>". uuidRE lives in handlers_agent_acl.go.
func isCanonicalACLSubject(s string) bool {
	switch s {
	case "open", "collective":
		return true
	}
	return strings.HasPrefix(s, "partner:") && uuidRE.MatchString(strings.TrimPrefix(s, "partner:"))
}

func intFromAny(v any, def int) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case json.Number:
		i, err := x.Int64()
		if err == nil {
			return int(i)
		}
	}
	return def
}
