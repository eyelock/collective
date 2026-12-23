// Live, save-free skill validation for the Skills IDE authoring surface
// (ADR-0133, S1). The headline of the IDE: the editor calls the SAME server-side
// validator the registry enforces on save (libs/skillspec) — there is no second
// JavaScript validator — and layers a sibling advisory pass on top.
package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/eyelock/collective/libs/skillspec"
)

// skillFindingsData is the field-keyed payload the live-validation fragment
// renders: spec errors and warnings split out from advisory suggestions, plus
// the kebab-cased name the validator would auto-apply (NormalizedName).
type skillFindingsData struct {
	Errors         []skillspec.Finding
	Warnings       []skillspec.Finding
	Suggestions    []skillspec.Finding
	NormalizedName string
	OK             bool
	// Evaluated is true once the draft carries any content, so the fragment can
	// tell "clean and ready" apart from "nothing typed yet" (no success badge on
	// an untouched form).
	Evaluated bool
}

// handleSkillValidate runs live validation for the editor.
//
// POST /workspaces/{slug}/skills/validate
//
// It reads the draft {name, frontmatter(JSON), body} straight off the form and
// runs skillspec.ValidateParts — the exact conformance set the registry runs on
// save — so the findings match what a save would report. Unlike the registry's
// create path it does NOT silently auto-correct a fixable name: it surfaces the
// name finding plus the suggested kebab-case, so the author learns the rule.
// A sibling advisory pass (skillspec.Advise) adds best-practice coaching.
// This handler never writes anything.
func (s *server) handleSkillValidate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	body := []byte(r.FormValue("body"))

	var fm map[string]any
	if raw := strings.TrimSpace(r.FormValue("frontmatter")); raw != "" {
		// Invalid JSON → nil map → the validator flags the absent description,
		// which is the honest thing to show while the draft is malformed.
		_ = json.Unmarshal([]byte(raw), &fm)
	}

	// Empty slug skips R5 (name-matches-directory): the saved slug isn't fixed
	// while drafting, and the registry passes name==slug which can never trip R5
	// either — so the two paths yield the same findings.
	res := skillspec.ValidateParts(name, fm, body, "")

	// An explicit Validate click (force=1) always evaluates, so a blank form
	// reports its required-field errors instead of rendering silently. Auto-check
	// omits force and stays quiet until the draft carries some content (it only
	// fires on input anyway), so it never nags an untouched form.
	force := r.FormValue("force") == "1"
	data := skillFindingsData{
		Errors:         res.Errors(),
		Warnings:       res.Warnings(),
		Suggestions:    skillspec.Advise(name, fm, body),
		NormalizedName: res.NormalizedName,
		OK:             res.OK(),
		Evaluated:      force || name != "" || len(body) > 0 || len(fm) > 0,
	}
	s.renderFragment(w, "fragment_skill_findings", data)
}

// handleSkillsAutocheckPref persists the "auto-check as I type" toggle to the
// partner preferences store (ADR-0080) so it follows the user across devices.
//
// POST /skills/autocheck   (form: enabled=true|false)
//
// Self-scoped via the session; best-effort write-through. Returns 204 — the
// client already reflects the new state, this just makes it durable.
func (s *server) handleSkillsAutocheckPref(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	s.writePref(r.Context(), sess, prefSkillsAutocheck, r.FormValue("enabled") == "true")
	w.WriteHeader(http.StatusNoContent)
}

// handleSkillsDefaultModePref persists the Partner's default runtime mode for new
// skills (ADR-0138) to the preferences store (ADR-0080). Invalid values are
// ignored (the default stays 'sovereign'). PRG back to the settings details tab.
//
// POST /skills/default-mode   (form: mode=sovereign|native)
func (s *server) handleSkillsDefaultModePref(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	mode := r.FormValue("mode")
	if mode == "sovereign" || mode == "native" {
		s.writePref(r.Context(), sess, prefSkillsDefaultMode, mode)
	}
	http.Redirect(w, r, "/workspace/settings?flash=Default+skill+mode+saved.&tab=details", http.StatusSeeOther)
}
