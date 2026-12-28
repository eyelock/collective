// Security shield UI (ADR-0145, S6). Same shape as the Silver eval UI
// (handlers_evals.go): a thin proxy over the gateway's /security surface —
// submit a scan, poll it, render the scorecard + history. Grading logic and
// the scanner adapters live in the gateway; this file only shapes gateway
// JSON into fragments. Shield is a SEPARATE axis from grade (ADR-0133) — it
// never touches the /evals surface or skill_evals.
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
)

// loadSecurityIntoPage best-effort fills the editor page's shield fields from
// the gateway. A failure leaves ShieldStatus empty ("Not yet scanned") rather
// than blocking the editor. Also detects an in-flight scan so the template can
// auto-start polling on page load (covers the page-refresh case), mirroring
// loadEvalsIntoPage's ActiveRunID handling.
func (s *server) loadSecurityIntoPage(r *http.Request, sess *session, skillID string, page *SkillEditorPage) {
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet,
		"/v1/skills/"+url.PathEscape(skillID)+"/security/runs", nil)
	if err != nil || status >= 400 {
		return
	}
	var scans []gwSecurityScan
	if json.Unmarshal(body, &scans) != nil || len(scans) == 0 {
		return
	}
	// ListScans returns newest first — the first entry is the most recent.
	latest := scans[0]
	if latest.terminal() {
		page.ShieldStatus = latest.Status
		page.ShieldSeverity = latest.Severity
	} else {
		page.ActiveSecurityScanID = latest.ScanID
	}
	// The title chip describes what agents run (ADR-0186 §5). The newest scan
	// may be of a draft, so the shield comes from the live lifecycle when the
	// registry sent one; a scan in flight still drives the polling above.
	if lc, ok := page.Skill["lifecycle"].(map[string]any); ok {
		if live, ok := lc["shield"].(string); ok && live != page.ShieldStatus {
			page.ShieldStatus, page.ShieldSeverity = live, ""
		}
	}
}

// handleSecurityScanRunWeb submits a security scan and returns the polling
// fragment.
//
// POST /workspaces/{slug}/skills/{id}/security
func (s *server) handleSecurityScanRunWeb(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")

	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/skills/"+url.PathEscape(skillID)+"/security/runs", nil)
	if err != nil || status >= 500 {
		s.renderFragment(w, "fragment_security_polling", map[string]any{"Error": "Couldn't reach the security scanner."})
		return
	}
	if status >= 400 {
		s.renderFragment(w, "fragment_security_polling", map[string]any{"Error": securityErrorText(body)})
		return
	}
	var resp struct {
		ScanID string `json:"scan_id"`
	}
	_ = json.Unmarshal(body, &resp)
	w.Header().Set("HX-Trigger", `{"refreshSecurityHistory":true}`)
	s.renderFragment(w, "fragment_security_polling", map[string]any{
		"Slug": slug, "SkillID": skillID, "ScanID": resp.ScanID, "Polling": true,
	})
}

// handleSecurityPoll polls one scan; renders the scorecard once terminal, else
// keeps the polling fragment alive.
//
// GET /workspaces/{slug}/skills/{id}/security-runs/{scan_id}
func (s *server) handleSecurityPoll(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	scanID := r.PathValue("scan_id")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet,
		"/v1/skills/"+url.PathEscape(skillID)+"/security/runs/"+url.PathEscape(scanID), nil)
	if err != nil || status >= 400 {
		s.renderFragment(w, "fragment_security_polling", map[string]any{"Error": "Lost track of this scan."})
		return
	}
	var scan gwSecurityScanDetail
	_ = json.Unmarshal(body, &scan)
	if !scan.terminal() {
		s.renderFragment(w, "fragment_security_polling", map[string]any{
			"Slug": slug, "SkillID": skillID, "ScanID": scanID, "Polling": true,
		})
		return
	}
	w.Header().Set("HX-Trigger", `{"refreshSecurityHistory":true}`)
	sc := scan.scorecard()
	sc["Slug"] = slug
	sc["SkillID"] = skillID
	s.renderFragment(w, "fragment_security_scorecard", sc)
}

// handleSkillGradeChipPoll re-renders the title chip (grade + shield badges)
// with fresh state — the self-polling counterpart to fragment_skill_grade_chip
// re-triggering itself every 2s while a shield scan is in flight. Covers the
// case a full page load can't: an external import's very first scan, which
// starts async right after the import redirect and previously left a static
// "Scanning…" badge with nothing to ever refresh it short of a manual reload.
//
// GET /workspaces/{slug}/skills/{id}/grade-chip
func (s *server) handleSkillGradeChipPoll(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")

	skill, err := s.registryGetJSON(r.Context(), sess, "/v1/skills/"+url.PathEscape(skillID))
	if err != nil {
		// Lost track of the skill (deleted mid-poll, auth hiccup) — render
		// nothing rather than loop on a broken hx-get target forever.
		s.renderFragment(w, "fragment_skill_grade_chip", map[string]any{"Slug": slug, "SkillID": skillID})
		return
	}
	page := SkillEditorPage{Slug: slug, SkillID: skillID, Skill: skill}
	loadLifecycleIntoPage(&page)
	s.loadSecurityIntoPage(r, sess, skillID, &page)
	s.renderFragment(w, "fragment_skill_grade_chip", page)
}

// handleSecurityHistory renders the scan-history table.
//
// GET /workspaces/{slug}/skills/{id}/security-history
func (s *server) handleSecurityHistory(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet,
		"/v1/skills/"+url.PathEscape(skillID)+"/security/runs", nil)
	if err != nil || status >= 400 {
		s.renderFragment(w, "fragment_security_history", map[string]any{"Error": "Couldn't load scan history."})
		return
	}
	var scans []gwSecurityScan
	_ = json.Unmarshal(body, &scans)
	var hasActive bool
	rows := make([]map[string]any, 0, len(scans))
	for _, scan := range scans {
		if !scan.terminal() {
			hasActive = true
		}
		rows = append(rows, scan.historyRow(slug, skillID))
	}
	s.renderFragment(w, "fragment_security_history", map[string]any{"Scans": rows, "HasActiveScan": hasActive})
}

// ---------------------------------------------------------------------------
// Gateway JSON → view models.
// ---------------------------------------------------------------------------

type gwSecurityScan struct {
	ScanID    string `json:"scan_id"`
	Status    string `json:"status"` // queued | running | clean | flagged | inconclusive
	Severity  string `json:"severity"`
	CreatedAt string `json:"created_at"`
}

func (scan gwSecurityScan) terminal() bool {
	return scan.Status == "clean" || scan.Status == "flagged" || scan.Status == "inconclusive"
}

func (scan gwSecurityScan) historyRow(slug, skillID string) map[string]any {
	return map[string]any{
		"ScanID":    scan.ScanID,
		"ScoreURL":  "/workspaces/" + slug + "/skills/" + skillID + "/security-runs/" + scan.ScanID,
		"Status":    scan.Status,
		"Severity":  scan.Severity,
		"CreatedAt": evalShortDate(scan.CreatedAt),
		"Terminal":  scan.terminal(),
		"Clean":     scan.Status == "clean",
		"Flagged":   scan.Status == "flagged",
	}
}

type gwSecurityFinding struct {
	Field    string `json:"field"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
}

type gwSecurityResult struct {
	Adapter   string              `json:"adapter"`
	Status    string              `json:"status"`
	RiskScore int                 `json:"risk_score"`
	Severity  string              `json:"severity"`
	Findings  []gwSecurityFinding `json:"findings"`
}

type gwSecurityScanDetail struct {
	ScanID    string             `json:"scan_id"`
	Status    string             `json:"status"`
	Severity  string             `json:"severity"`
	CreatedAt string             `json:"created_at"`
	Results   []gwSecurityResult `json:"results"`
}

func (scan gwSecurityScanDetail) terminal() bool {
	return scan.Status == "clean" || scan.Status == "flagged" || scan.Status == "inconclusive"
}

// scorecard renders the shield verdict + one card per adapter (ADR-0145 §6) —
// a second adapter landing later is automatically one more card.
func (scan gwSecurityScanDetail) scorecard() map[string]any {
	results := make([]map[string]any, 0, len(scan.Results))
	for _, res := range scan.Results {
		findings := make([]map[string]any, 0, len(res.Findings))
		for _, f := range res.Findings {
			findings = append(findings, map[string]any{"Field": f.Field, "Message": f.Message, "Severity": f.Severity})
		}
		results = append(results, map[string]any{
			"Adapter":   res.Adapter,
			"Status":    res.Status,
			"Passed":    res.Status == "passed",
			"Errored":   res.Status == "error",
			"RiskScore": res.RiskScore,
			"Severity":  res.Severity,
			"Findings":  findings,
		})
	}
	return map[string]any{
		"Status":       scan.Status,
		"Clean":        scan.Status == "clean",
		"Flagged":      scan.Status == "flagged",
		"Inconclusive": scan.Status == "inconclusive",
		"Severity":     scan.Severity,
		"RunDate":      evalShortDate(scan.CreatedAt),
		"Results":      results,
	}
}

// securityErrorText pulls the gateway's {"error":…} message.
func securityErrorText(body []byte) string {
	var m struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &m) == nil && m.Error != "" {
		return m.Error
	}
	return "Scan failed."
}
