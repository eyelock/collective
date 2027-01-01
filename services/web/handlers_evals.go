// Silver eval UI (ADR-0140, S3). The web tier is a thin proxy over the gateway's
// /evals surface: it authors the suite (wizard + JSON editor), submits a Silver
// run, polls it, and renders the scorecard + history. All grading and metering
// live in the gateway; this file only shapes gateway JSON into fragments.
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
)

// loadEvalsIntoPage best-effort fills the editor page's Silver fields from the
// gateway. A failure leaves the fields zero (Run Silver disabled) rather than
// blocking the editor. Also detects any in-flight run so the template can
// auto-start polling on page load (covers the page-refresh case).
func (s *server) loadEvalsIntoPage(r *http.Request, sess *session, skillID string, page *SkillEditorPage) {
	m, err := s.gatewayGetJSON(r.Context(), sess, "/v1/skills/"+url.PathEscape(skillID)+"/evals")
	if err != nil {
		return
	}
	if raw, ok := m["evals"]; ok && raw != nil {
		if pretty, err := json.MarshalIndent(raw, "", "  "); err == nil {
			page.EvalsJSON = string(pretty)
			page.HasEvals = true
		}
		if doc, ok := raw.(map[string]any); ok {
			if evs, ok := doc["evals"].([]any); ok {
				page.CaseCount = len(evs)
			}
		}
	}
	page.SilverThresholdPct = pctOf(m["threshold"])
	page.CollectiveFloorPct = pctOf(m["floor"])
	page.MinCases = intOf(m["min_cases"])

	// Detect an in-flight run so the page can auto-start polling without a click.
	body, status, err2 := s.gatewayCall(r.Context(), sess, http.MethodGet,
		"/v1/skills/"+url.PathEscape(skillID)+"/evals/runs", nil)
	if err2 != nil || status >= 400 {
		return
	}
	var runs []gwRun
	_ = json.Unmarshal(body, &runs)
	for _, run := range runs {
		if !run.terminal() {
			page.ActiveRunID = run.RunID
			break
		}
	}
}

func pctOf(v any) int {
	f, _ := v.(float64)
	return int(math.Round(f * 100))
}

func intOf(v any) int {
	f, _ := v.(float64)
	return int(f)
}

// handleSkillEvalsSave validates + saves the authored suite via the gateway.
//
// POST /workspaces/{slug}/skills/{id}/evals
func (s *server) handleSkillEvalsSave(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	skillID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		s.renderFragment(w, "fragment_evals_saved", map[string]any{"Error": "bad form"})
		return
	}
	raw := strings.TrimSpace(r.FormValue("evals"))
	if raw == "" {
		s.renderFragment(w, "fragment_evals_saved", map[string]any{"Error": "Nothing to save — add at least one case."})
		return
	}
	if missing := evalChecksWithoutValue(raw); len(missing) > 0 {
		s.renderFragment(w, "fragment_evals_saved", map[string]any{
			"Error":      "Nothing was saved. Give each of these checks a value, or remove it:",
			"CaseErrors": missing,
		})
		return
	}
	// Forward the raw text verbatim so the gateway's validator owns syntax errors.
	reqBody := []byte(`{"evals":` + raw + `}`)
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPut,
		"/v1/skills/"+url.PathEscape(skillID)+"/evals", reqBody)
	if err != nil || status >= 500 {
		s.renderFragment(w, "fragment_evals_saved", map[string]any{"Error": "Couldn't reach the eval engine. Try again."})
		return
	}
	if status >= 400 {
		s.renderFragment(w, "fragment_evals_saved", map[string]any{
			"Error":      evalErrorText(body),
			"CaseErrors": evalCaseErrors(body),
		})
		return
	}
	var ok struct {
		CaseCount int `json:"case_count"`
	}
	_ = json.Unmarshal(body, &ok)
	// A changed suite changes the estimate and its code.
	w.Header().Set("HX-Trigger", `{"refreshEstimate":true}`)
	s.renderFragment(w, "fragment_evals_saved", map[string]any{"Saved": true, "CaseCount": ok.CaseCount})
}

// evalChecksWithoutValue names each contains or exact_match check that has
// nothing to look for, by the case and check position the wizard shows. Text
// that isn't a suite returns nothing: the gateway reports what is wrong with it.
func evalChecksWithoutValue(raw string) []string {
	var doc struct {
		Evals []struct {
			ID     int `json:"id"`
			Checks []struct {
				Type  string `json:"type"`
				Claim string `json:"claim"`
			} `json:"checks"`
		} `json:"evals"`
	}
	if json.Unmarshal([]byte(raw), &doc) != nil {
		return nil
	}
	var out []string
	for i, c := range doc.Evals {
		for j, ch := range c.Checks {
			if (ch.Type == "contains" || ch.Type == "exact_match") && strings.TrimSpace(ch.Claim) == "" {
				out = append(out, fmt.Sprintf("Case %d (id %d), check %d: %s needs a value", i+1, c.ID, j+1, ch.Type))
			}
		}
	}
	return out
}

// handleSkillEvalsSuggest asks the gateway to draft cases and returns a JSON
// document the editor textarea can adopt.
//
// POST /workspaces/{slug}/skills/{id}/evals/suggest
func (s *server) handleSkillEvalsSuggest(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	skillID := r.PathValue("id")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/skills/"+url.PathEscape(skillID)+"/evals/suggest", nil)
	if err != nil || status >= 400 {
		s.renderFragment(w, "fragment_evals_suggested", map[string]any{"Error": "Couldn't draft cases right now."})
		return
	}
	var resp struct {
		Cases []json.RawMessage `json:"cases"`
	}
	_ = json.Unmarshal(body, &resp)
	if len(resp.Cases) == 0 {
		s.renderFragment(w, "fragment_evals_suggested", map[string]any{"Error": "The model didn't return any usable cases."})
		return
	}
	doc, _ := json.MarshalIndent(map[string]any{"evals": resp.Cases}, "", "  ")
	s.renderFragment(w, "fragment_evals_suggested", map[string]any{"JSON": string(doc), "Count": len(resp.Cases)})
}

// handleSilverRunWeb submits a Silver run and returns the polling fragment.
// The gateway runs a free skillspec.Advise preflight and returns 400 with
// "preflight_hints" when description issues are found; a ?bypass=1 param
// forwards the bypass to the gateway to skip the gate.
//
// POST /workspaces/{slug}/skills/{id}/silver
func (s *server) handleSilverRunWeb(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")

	// Forward ?bypass=1 from the precheck "Run anyway" button to the gateway.
	gwPath := "/v1/skills/" + url.PathEscape(skillID) + "/evals/runs"
	if r.URL.Query().Get("bypass") == "1" {
		gwPath += "?bypass=1"
	}

	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, gwPath, estimateCodeBody(r, "silver"))
	if err != nil || status >= 500 {
		s.renderFragment(w, "fragment_silver_polling", map[string]any{"Error": "Couldn't reach the eval engine."})
		return
	}
	if status == http.StatusBadRequest {
		// Check for the preflight_hints key — render a warning fragment that lets
		// the user proceed with bypass=1. Any other 400 is a hard error.
		var precheck struct {
			PreflightHints []string `json:"preflight_hints"`
		}
		if json.Unmarshal(body, &precheck) == nil && len(precheck.PreflightHints) > 0 {
			s.renderFragment(w, "fragment_silver_precheck", map[string]any{
				"Slug":    slug,
				"SkillID": skillID,
				"Hints":   precheck.PreflightHints,
			})
			return
		}
		s.renderFragment(w, "fragment_silver_polling", map[string]any{"Error": evalErrorText(body)})
		return
	}
	if status == http.StatusPreconditionRequired {
		w.Header().Set("HX-Trigger", `{"refreshEstimate":true}`)
		s.renderFragment(w, "fragment_silver_polling", map[string]any{"Error": estimateNotShown})
		return
	}
	if status >= 400 {
		s.renderFragment(w, "fragment_silver_polling", map[string]any{"Error": evalErrorText(body)})
		if e, ok := changedEstimate(status, body); ok {
			s.swapEstimate(w, r, sess, e)
		}
		return
	}
	var resp struct {
		RunID string `json:"run_id"`
	}
	_ = json.Unmarshal(body, &resp)
	w.Header().Set("HX-Trigger", `{"refreshHistory":true}`)
	s.renderFragment(w, "fragment_silver_polling", map[string]any{
		"Slug": slug, "SkillID": skillID, "RunID": resp.RunID, "Polling": true,
	})
}

// handleImproveDescriptionWeb calls the gateway improve endpoint and renders
// the ranked candidate list fragment.
//
// POST /workspaces/{slug}/skills/{id}/description/improve
func (s *server) handleImproveDescriptionWeb(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	skillID := r.PathValue("id")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/skills/"+url.PathEscape(skillID)+"/description/improve", nil)
	if err != nil || status >= 500 {
		s.renderFragment(w, "fragment_improve_description", map[string]any{"Error": "Couldn't reach the eval engine."})
		return
	}
	if status >= 400 {
		s.renderFragment(w, "fragment_improve_description", map[string]any{"Error": evalErrorText(body)})
		return
	}
	var resp struct {
		Candidates []struct {
			Description string `json:"description"`
		} `json:"candidates"`
		AdviceHints []string `json:"advice_hints"`
	}
	_ = json.Unmarshal(body, &resp)
	type candidate struct{ Description string }
	cands := make([]candidate, len(resp.Candidates))
	for i, c := range resp.Candidates {
		cands[i] = candidate{Description: c.Description}
	}
	s.renderFragment(w, "fragment_improve_description", map[string]any{
		"Candidates":  cands,
		"AdviceHints": resp.AdviceHints,
	})
}

// handleSilverPoll polls one run; renders the scorecard once terminal, else keeps
// the polling fragment alive.
//
// GET /workspaces/{slug}/skills/{id}/eval-runs/{run_id}
func (s *server) handleSilverPoll(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	runID := r.PathValue("run_id")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet,
		"/v1/skills/"+url.PathEscape(skillID)+"/evals/runs/"+url.PathEscape(runID), nil)
	if err != nil || status >= 400 {
		s.renderFragment(w, "fragment_silver_polling", map[string]any{"Error": "Lost track of this run."})
		return
	}
	var run gwRun
	_ = json.Unmarshal(body, &run)
	if !run.terminal() {
		s.renderFragment(w, "fragment_silver_polling", map[string]any{
			"Slug": slug, "SkillID": skillID, "RunID": runID, "Polling": true,
		})
		return
	}
	w.Header().Set("HX-Trigger", `{"refreshHistory":true}`)
	sc := run.scorecard()
	sc["Slug"] = slug
	sc["SkillID"] = skillID
	sc["Cost"] = runCostView(slug, skillID, runID, run.Payer, run.Cost, 0)
	s.renderFragment(w, "fragment_silver_scorecard", sc)
}

// handleEvalHistory renders the run-history table.
//
// GET /workspaces/{slug}/skills/{id}/eval-history
func (s *server) handleEvalHistory(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet,
		"/v1/skills/"+url.PathEscape(skillID)+"/evals/runs", nil)
	if err != nil || status >= 400 {
		s.renderFragment(w, "fragment_eval_history", map[string]any{"Error": "Couldn't load history."})
		return
	}
	var runs []gwRun
	_ = json.Unmarshal(body, &runs)
	var hasActive bool
	rows := make([]map[string]any, 0, len(runs))
	for _, run := range runs {
		if !run.terminal() {
			hasActive = true
		}
		rows = append(rows, run.historyRow(slug, skillID))
	}
	s.renderFragment(w, "fragment_eval_history", map[string]any{"Runs": rows, "HasActiveRun": hasActive})
}

// ---------------------------------------------------------------------------
// Gateway JSON → view models.
// ---------------------------------------------------------------------------

type gwRun struct {
	RunID            string  `json:"run_id"`
	Kind             string  `json:"kind"`
	Status           string  `json:"status"`
	CreatedAt        string  `json:"created_at"`
	AppliedThreshold float64 `json:"applied_threshold"`
	// Vendor/Model (ADR-0146 §4/§11) — shown as a Model column on every
	// history row, Bronze/Silver/Gold alike.
	Vendor    string `json:"vendor,omitempty"`
	Model     string `json:"model,omitempty"`
	Benchmark struct {
		RunSummary struct {
			WithSkill    gwLeg `json:"with_skill"`
			WithoutSkill gwLeg `json:"without_skill"`
			Delta        gwLeg `json:"delta"`
		} `json:"run_summary"`
		Trigger *gwTrigger `json:"trigger,omitempty"`
	} `json:"benchmark"`
	Cases []gwCase `json:"cases"`
	// Payer is who pays for the run; Cost what it cost, once it has finished.
	Payer string  `json:"payer,omitempty"`
	Cost  *gwCost `json:"cost,omitempty"`
	// TokenName names the evals token the run was started with, if any.
	TokenName string `json:"token_name,omitempty"`
}

type gwTrigger struct {
	Score  float64 `json:"score"`
	Passed bool    `json:"passed"`
	Cases  []struct {
		Prompt   string `json:"prompt"`
		Selected bool   `json:"selected"`
		Evidence string `json:"evidence"`
	} `json:"cases"`
}

type gwLeg struct {
	PassRate    float64 `json:"pass_rate"`
	TimeSeconds float64 `json:"time_seconds"`
	Tokens      int     `json:"tokens"`
}

type gwCase struct {
	CaseID        int    `json:"case_id"`
	Prompt        string `json:"prompt"`
	WithOutput    string `json:"with_output"`
	WithoutOutput string `json:"without_output"`
	WithPasses    int    `json:"with_passes"`
	WithoutPasses int    `json:"without_passes"`
	Total         int    `json:"total"`
	Skipped       bool   `json:"skipped"`
	Results       struct {
		AssertionResults []struct {
			Text     string `json:"text"`
			Passed   bool   `json:"passed"`
			Evidence string `json:"evidence"`
		} `json:"assertion_results"`
		CheckResults []struct {
			Type     string `json:"type"`
			Claim    string `json:"claim"`
			Passed   bool   `json:"passed"`
			Evidence string `json:"evidence"`
		} `json:"check_results"`
		DispatchError string `json:"dispatch_error"`
	} `json:"results"`
}

func (run gwRun) terminal() bool {
	// "skipped" (ADR-0146 §2 — a Gold cadence tick that found nothing changed
	// and spent nothing) is terminal too: it's a completed history row, not an
	// in-flight run the page should poll for.
	return run.Status == "passed" || run.Status == "failed" || run.Status == "error" || run.Status == "skipped"
}

func pct(f float64) int { return int(math.Round(f * 100)) }

func signedPct(f float64) string {
	p := pct(f)
	if p >= 0 {
		return fmt.Sprintf("+%d%%", p)
	}
	return fmt.Sprintf("%d%%", p)
}

func (run gwRun) scorecard() map[string]any {
	rs := run.Benchmark.RunSummary
	cases := make([]map[string]any, 0, len(run.Cases))
	for _, c := range run.Cases {
		asserts := make([]map[string]any, 0, len(c.Results.AssertionResults))
		for _, a := range c.Results.AssertionResults {
			asserts = append(asserts, map[string]any{"Text": a.Text, "Passed": a.Passed, "Evidence": a.Evidence})
		}
		checks := make([]map[string]any, 0, len(c.Results.CheckResults))
		for _, ck := range c.Results.CheckResults {
			label := ck.Type
			if ck.Claim != "" {
				label = ck.Type + " · " + ck.Claim
			}
			checks = append(checks, map[string]any{"Label": label, "Passed": ck.Passed, "Evidence": ck.Evidence})
		}
		cases = append(cases, map[string]any{
			"CaseID": c.CaseID, "Prompt": c.Prompt, "Skipped": c.Skipped,
			"WithPasses": c.WithPasses, "WithoutPasses": c.WithoutPasses, "Total": c.Total,
			"Assertions": asserts, "Checks": checks, "DispatchError": c.Results.DispatchError,
		})
	}
	sc := map[string]any{
		"Status":       run.Status,
		"Passed":       run.Status == "passed",
		"Errored":      run.Status == "error",
		"ThresholdPct": pct(run.AppliedThreshold),
		"WithPct":      pct(rs.WithSkill.PassRate),
		"WithoutPct":   pct(rs.WithoutSkill.PassRate),
		"DeltaPct":     signedPct(rs.Delta.PassRate),
		"Cases":        cases,
		"RunDate":      evalShortDate(run.CreatedAt),
	}
	if t := run.Benchmark.Trigger; t != nil {
		trigCases := make([]map[string]any, 0, len(t.Cases))
		for _, tc := range t.Cases {
			trigCases = append(trigCases, map[string]any{
				"Prompt": tc.Prompt, "Selected": tc.Selected, "Evidence": tc.Evidence,
			})
		}
		sc["Trigger"] = map[string]any{
			"ScorePct": pct(t.Score),
			"Passed":   t.Passed,
			"Cases":    trigCases,
		}
	}
	return sc
}

func (run gwRun) historyRow(slug, skillID string) map[string]any {
	rs := run.Benchmark.RunSummary
	model := run.Model
	if run.Vendor != "" && run.Model != "" {
		model = run.Vendor + "/" + run.Model
	}
	row := map[string]any{
		"RunID":     run.RunID,
		"ScoreURL":  "/workspaces/" + slug + "/skills/" + skillID + "/eval-runs/" + run.RunID,
		"Kind":      run.Kind,
		"Status":    run.Status,
		"CreatedAt": evalShortDate(run.CreatedAt),
		"Model":     model,
		"WithPct":   pct(rs.WithSkill.PassRate),
		"DeltaPct":  signedPct(rs.Delta.PassRate),
		"Terminal":  run.terminal(),
		"Silver":    run.Kind == "silver",
		"Bronze":    run.Kind == "bronze",
		"Gold":      run.Kind == "gold",
		"Skipped":   run.Status == "skipped",
		"Cost":      run.Cost.text(),
		"TokenName": run.TokenName,
	}
	if t := run.Benchmark.Trigger; t != nil && !t.Passed {
		row["TriggerFailed"] = true
	}
	return row
}

// evalShortDate trims an RFC3339 timestamp to YYYY-MM-DD HH:MM for the table.
func evalShortDate(ts string) string {
	if len(ts) >= 16 {
		return strings.Replace(ts[:16], "T", " ", 1)
	}
	return ts
}

// evalErrorText pulls the gateway's {"error":…} message.
func evalErrorText(body []byte) string {
	var m struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &m) == nil && m.Error != "" {
		return m.Error
	}
	return "Save failed."
}

// evalCaseErrors pulls per-case validation messages for display.
func evalCaseErrors(body []byte) []string {
	var m struct {
		CaseErrors []struct {
			CaseID  int    `json:"case_id"`
			Message string `json:"message"`
		} `json:"case_errors"`
	}
	if json.Unmarshal(body, &m) != nil {
		return nil
	}
	out := make([]string, 0, len(m.CaseErrors))
	for _, ce := range m.CaseErrors {
		if ce.CaseID > 0 {
			out = append(out, fmt.Sprintf("case %d: %s", ce.CaseID, ce.Message))
		} else {
			out = append(out, ce.Message)
		}
	}
	return out
}
