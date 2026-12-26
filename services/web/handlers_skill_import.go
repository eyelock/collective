// External skill import UI (ADR-0152, S8b slice 1) — a thin two-hop proxy:
// registry does the fetch/validate/quarantine-insert, then this handler
// immediately follows up with the existing gateway security-scan endpoint to
// start the scan. Neither service calls the other directly (registry has no
// River client to enqueue a gateway-owned job) — this orchestration lives here
// because services/web already talks to both for other multi-step flows
// (e.g. the Gold panel).
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// GET /workspaces/{slug}/skills/import
func (s *server) handleWorkspaceSkillImportNew(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := SkillImportPage{
		basePage: basePage{Title: "Import skill", Me: sess, Section: "skills"},
		Slug:     slug,
	}
	s.render(w, "skill_import.html", page)
}

// POST /workspaces/{slug}/skills/import
func (s *server) handleWorkspaceSkillImport(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	page := SkillImportPage{
		basePage:  basePage{Title: "Import skill", Me: sess, Section: "skills"},
		Slug:      slug,
		SourceURL: strings.TrimSpace(r.FormValue("source_url")),
		SourceRef: strings.TrimSpace(r.FormValue("source_ref")),
		SkillPath: strings.TrimSpace(r.FormValue("skill_path")),
	}
	if page.SourceURL == "" {
		page.Error = "Git URL is required"
		s.render(w, "skill_import.html", page)
		return
	}

	body, _ := json.Marshal(map[string]string{
		"source_url": page.SourceURL,
		"source_ref": page.SourceRef,
		"skill_path": page.SkillPath,
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/skills/import", body)
	if err != nil || status >= 400 {
		page.Error = registryError(respBody, status, err, "import failed")
		s.render(w, "skill_import.html", page)
		return
	}

	var created struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(respBody, &created) != nil || created.ID == "" {
		page.Error = "import succeeded but the response was unreadable — check the skills list"
		s.render(w, "skill_import.html", page)
		return
	}

	// Kick the security scan gateway owns (ADR-0145) — the quarantine gate
	// this import relies on to ever become usable (ADR-0152 §3). A failure
	// here is surfaced but does not roll back the import: the skill row
	// exists, quarantined, and a Partner can retry the scan from its editor
	// page (the same "Run security scan" action every skill already has).
	if _, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/skills/"+url.PathEscape(created.ID)+"/security/runs", nil); err != nil || status >= 400 {
		s.logger.Error("import: failed to start security scan", "skill", created.ID, "err", err, "status", status)
	}

	// ?imported=1 drives the editor page's loud "imported from X — not
	// monitored for upstream changes" flash (ADR-0152 honesty amendment).
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills/"+url.PathEscape(created.ID)+"/edit?imported=1", http.StatusSeeOther)
}

// POST /workspaces/{slug}/skills/{id}/reimport — re-fetch an already-imported
// skill from its recorded source (ADR-0152 honesty amendment: a manual,
// Partner-triggered re-fetch of the same git source, re-resolving HEAD/ref).
// Same two-hop shape as a fresh import: registry does the fetch/validate and
// writes a draft (or, for a rejected import, re-quarantines), this handler
// follows up with the gateway scan trigger, which scans the draft.
func (s *server) handleWorkspaceSkillReimport(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")

	// replace_draft is set by the editor's confirm when the working copy has
	// unpublished changes the re-import will replace (ADR-0186 §7).
	var reqBody []byte
	if r.FormValue("replace_draft") == "1" {
		reqBody = []byte(`{"replace_draft":true}`)
	}
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/skills/"+url.PathEscape(skillID)+"/reimport", reqBody)
	if err != nil || status >= 400 {
		page := SkillEditorPage{
			basePage: basePage{Title: "Edit skill", Me: sess, Section: "skills"},
			Slug:     slug,
			SkillID:  skillID,
			Error:    registryError(respBody, status, err, "re-import failed"),
		}
		s.renderSkillEditor(w, r, page)
		return
	}

	// A promoted response (ADR-0181 §Slice 3) took a shadow-scanned-clean
	// candidate into a draft with that scan attached — no scan to trigger.
	var result struct {
		Promoted bool `json:"promoted"`
	}
	_ = json.Unmarshal(respBody, &result)
	if result.Promoted {
		http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills/"+url.PathEscape(skillID)+"/edit?promoted=1", http.StatusSeeOther)
		return
	}

	if _, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/skills/"+url.PathEscape(skillID)+"/security/runs", nil); err != nil || status >= 400 {
		s.logger.Error("reimport: failed to start security scan", "skill", skillID, "err", err, "status", status)
	}

	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills/"+url.PathEscape(skillID)+"/edit?reimported=1", http.StatusSeeOther)
}

// POST /workspaces/{slug}/skills/{id}/check-update — on-demand upstream drift
// check (ADR-0181 §Slice 2). One registry hop, no gateway involvement: this
// only observes upstream, it never fetches content or triggers a scan. The
// result lands on the editor page via the skill's own import.drift fields on
// the follow-up render.
func (s *server) handleWorkspaceSkillCheckUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")

	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/skills/"+url.PathEscape(skillID)+"/check-update", nil)
	if err != nil || status >= 400 {
		page := SkillEditorPage{
			basePage: basePage{Title: "Edit skill", Me: sess, Section: "skills"},
			Slug:     slug,
			SkillID:  skillID,
			Error:    registryError(respBody, status, err, "update check failed"),
		}
		s.renderSkillEditor(w, r, page)
		return
	}

	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills/"+url.PathEscape(skillID)+"/edit?checked=1", http.StatusSeeOther)
}
