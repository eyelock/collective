// Gold web UI (ADR-0146, S7). Thin proxy over the gateway's /gold surface,
// same pattern as the Bronze/Silver/Security panels: this file only shapes
// gateway JSON into the Tests-tab accordion fragment. All scheduling,
// grading, and metering live in the gateway.
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
)

// gwGoldTarget mirrors the gateway's goldTarget.
type gwGoldTarget struct {
	ID           string  `json:"id"`
	Vendor       string  `json:"vendor"`
	Model        string  `json:"model"`
	NextCheckAt  string  `json:"next_check_at"`
	LastStatus   string  `json:"last_status"`
	LastPassRate float64 `json:"last_pass_rate"`
	Regressed    bool    `json:"regressed"`
}

// gwGoldStatus mirrors the gateway's goldStatus (GET /v1/skills/{id}/gold).
type gwGoldStatus struct {
	Enrollment *struct {
		CadenceDays   int  `json:"cadence_days"`
		SpendCapCents int  `json:"spend_cap_cents"`
		Paused        bool `json:"paused"`
	} `json:"enrollment"`
	Targets []gwGoldTarget `json:"targets"`
}

// loadGoldIntoPage best-effort fills the editor page's Gold fields. GoldLocked
// mirrors the gateway's own "earn Silver first" gate, read from the grade
// already loaded onto page.Skill — no extra round trip for the common case.
func (s *server) loadGoldIntoPage(r *http.Request, sess *session, skillID string, page *SkillEditorPage) {
	grade, _ := page.Skill["grade"].(string)
	page.GoldLocked = grade != "silver" && grade != "gold"
	page.GoldModels = s.fetchLLMModels(r.Context(), sess)

	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet,
		"/v1/skills/"+url.PathEscape(skillID)+"/gold", nil)
	if err != nil || status >= 400 {
		return
	}
	var gs gwGoldStatus
	if json.Unmarshal(body, &gs) != nil || gs.Enrollment == nil {
		return
	}
	page.GoldEnrolled = true
	page.GoldPaused = gs.Enrollment.Paused
	page.GoldCadenceDays = gs.Enrollment.CadenceDays
	page.GoldSpendCapCents = gs.Enrollment.SpendCapCents
	page.GoldTargets = goldTargetRows(gs.Targets)
}

func goldTargetRows(targets []gwGoldTarget) []map[string]any {
	rows := make([]map[string]any, 0, len(targets))
	for _, t := range targets {
		rows = append(rows, map[string]any{
			"ID":          t.ID,
			"Vendor":      t.Vendor,
			"Model":       t.Model,
			"NextCheckAt": evalShortDate(t.NextCheckAt),
			"LastStatus":  t.LastStatus,
			"PassPct":     pct(t.LastPassRate),
			"Regressed":   t.Regressed,
		})
	}
	return rows
}

// goldPanelData re-fetches status and shapes the panel fragment payload —
// every Gold action (enroll/patch/add/remove target/unenroll) re-renders the
// same fragment rather than a bespoke response per action.
func (s *server) goldPanelData(r *http.Request, sess *session, slug, skillID string, grade string) map[string]any {
	page := &SkillEditorPage{Skill: map[string]any{"grade": grade}}
	s.loadGoldIntoPage(r, sess, skillID, page)
	return map[string]any{
		"Slug": slug, "SkillID": skillID,
		"GoldLocked": page.GoldLocked, "GoldEnrolled": page.GoldEnrolled,
		"GoldPaused": page.GoldPaused, "GoldCadenceDays": page.GoldCadenceDays,
		"GoldSpendCapCents": page.GoldSpendCapCents, "GoldTargets": page.GoldTargets,
		"GoldModels": page.GoldModels,
	}
}

// currentGrade re-reads the skill's live grade so the panel's lock state
// stays correct after an action (e.g. Silver regressed between page load and
// a Gold action).
func (s *server) currentGrade(r *http.Request, sess *session, skillID string) string {
	skill, err := s.registryGetJSON(r.Context(), sess, "/v1/skills/"+url.PathEscape(skillID))
	if err != nil {
		return ""
	}
	grade, _ := skill["grade"].(string)
	return grade
}

// handleGoldEnrollWeb enrolls a skill in Gold with one target model (the
// panel's "+ Add model" control repeats this call to build a set).
//
// POST /workspaces/{slug}/skills/{id}/gold/enroll
func (s *server) handleGoldEnrollWeb(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		s.renderFragment(w, "fragment_gold_panel", map[string]any{"Error": "bad form"})
		return
	}
	vendor, model := splitModelPick(r.FormValue("model_pick"))
	if vendor == "" || model == "" {
		grade := s.currentGrade(r, sess, skillID)
		data := s.goldPanelData(r, sess, slug, skillID, grade)
		data["Error"] = "Choose a model from the catalogue."
		s.renderFragment(w, "fragment_gold_panel", data)
		return
	}
	cadence, _ := strconv.Atoi(r.FormValue("cadence_days"))
	cap, _ := strconv.Atoi(r.FormValue("spend_cap_cents"))
	reqBody, _ := json.Marshal(map[string]any{
		"targets":         []map[string]string{{"vendor": vendor, "model": model}},
		"cadence_days":    cadence,
		"spend_cap_cents": cap,
	})
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/skills/"+url.PathEscape(skillID)+"/gold/enroll", reqBody)
	if err != nil || status >= 400 {
		grade := s.currentGrade(r, sess, skillID)
		data := s.goldPanelData(r, sess, slug, skillID, grade)
		if err == nil {
			data["Error"] = evalErrorText(body)
		} else {
			data["Error"] = "Couldn't reach the eval engine."
		}
		s.renderFragment(w, "fragment_gold_panel", data)
		return
	}
	grade := s.currentGrade(r, sess, skillID)
	s.renderFragment(w, "fragment_gold_panel", s.goldPanelData(r, sess, slug, skillID, grade))
}

// handleGoldPatchWeb updates cadence/cap/pause on an existing enrollment.
//
// POST /workspaces/{slug}/skills/{id}/gold/patch
func (s *server) handleGoldPatchWeb(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		s.renderFragment(w, "fragment_gold_panel", map[string]any{"Error": "bad form"})
		return
	}
	patch := map[string]any{}
	if v := r.FormValue("cadence_days"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			patch["cadence_days"] = n
		}
	}
	if v := r.FormValue("spend_cap_cents"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			patch["spend_cap_cents"] = n
		}
	}
	patch["paused"] = r.FormValue("paused") == "true"
	reqBody, _ := json.Marshal(patch)
	_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPatch,
		"/v1/skills/"+url.PathEscape(skillID)+"/gold/enroll", reqBody)
	grade := s.currentGrade(r, sess, skillID)
	s.renderFragment(w, "fragment_gold_panel", s.goldPanelData(r, sess, slug, skillID, grade))
}

// handleGoldUnenrollWeb removes an enrollment entirely.
//
// POST /workspaces/{slug}/skills/{id}/gold/unenroll
func (s *server) handleGoldUnenrollWeb(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodDelete,
		"/v1/skills/"+url.PathEscape(skillID)+"/gold/enroll", nil)
	grade := s.currentGrade(r, sess, skillID)
	s.renderFragment(w, "fragment_gold_panel", s.goldPanelData(r, sess, slug, skillID, grade))
}

// handleGoldAddTargetWeb adds one model to an existing enrollment.
//
// POST /workspaces/{slug}/skills/{id}/gold/targets
func (s *server) handleGoldAddTargetWeb(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		s.renderFragment(w, "fragment_gold_panel", map[string]any{"Error": "bad form"})
		return
	}
	vendor, model := splitModelPick(r.FormValue("model_pick"))
	if vendor == "" || model == "" {
		grade := s.currentGrade(r, sess, skillID)
		data := s.goldPanelData(r, sess, slug, skillID, grade)
		data["Error"] = "Choose a model from the catalogue."
		s.renderFragment(w, "fragment_gold_panel", data)
		return
	}
	reqBody, _ := json.Marshal(map[string]string{"vendor": vendor, "model": model})
	_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/skills/"+url.PathEscape(skillID)+"/gold/targets", reqBody)
	grade := s.currentGrade(r, sess, skillID)
	s.renderFragment(w, "fragment_gold_panel", s.goldPanelData(r, sess, slug, skillID, grade))
}

// handleGoldRemoveTargetWeb removes one target model.
//
// POST /workspaces/{slug}/skills/{id}/gold/targets/{target_id}/remove
func (s *server) handleGoldRemoveTargetWeb(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	targetID := r.PathValue("target_id")
	_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodDelete,
		"/v1/skills/"+url.PathEscape(skillID)+"/gold/targets/"+url.PathEscape(targetID), nil)
	grade := s.currentGrade(r, sess, skillID)
	s.renderFragment(w, "fragment_gold_panel", s.goldPanelData(r, sess, slug, skillID, grade))
}

// handleGoldRunTargetWeb forces one target to run right now (ADR-0146
// follow-up: a Partner shouldn't need curl + a static token to prove a
// specific model works — that's the ops/e2e escape hatch, not the product
// surface). Triggers the gateway's normal-auth run-now endpoint and re-
// renders the panel; HX-Trigger tells the Eval history table below to
// refresh once the async run lands.
//
// POST /workspaces/{slug}/skills/{id}/gold/targets/{target_id}/run
func (s *server) handleGoldRunTargetWeb(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	targetID := r.PathValue("target_id")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/skills/"+url.PathEscape(skillID)+"/gold/targets/"+url.PathEscape(targetID)+"/run", estimateCodeBody(r, ""))
	grade := s.currentGrade(r, sess, skillID)
	data := s.goldPanelData(r, sess, slug, skillID, grade)
	switch {
	case err != nil:
		data["Error"] = "Couldn't reach the eval engine."
	case status == http.StatusPreconditionRequired:
		data["Error"] = estimateNotShown
	case status >= 400:
		// The panel is drawn again, so a changed estimate is asked for again.
		data["Error"] = evalErrorText(body)
	default:
		data["RunQueued"] = true
		w.Header().Set("HX-Trigger", `{"refreshHistory":true}`)
	}
	s.renderFragment(w, "fragment_gold_panel", data)
}
