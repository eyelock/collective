package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Skill versions in the editor (ADR-0186). Saving edits the working copy;
// agents keep running the live version until the owner makes a version live.

// loadVersionsIntoPage reads the `versions` block already on the skill detail
// response, then the version list and switch log for the Activity tab, and a
// one-shot result from a make-live redirect. Best-effort: a read miss leaves
// the editor working without the version surfaces.
func (s *server) loadVersionsIntoPage(r *http.Request, sess *session, skillID string, page *SkillEditorPage) {
	if v := r.URL.Query().Get("made_live"); v != "" {
		page.Flash = "v" + v + " is live — agents run it from their next request."
	}
	if r.URL.Query().Get("live_error") != "" {
		page.FlashErr = "Couldn't make that version live: " + r.URL.Query().Get("live_error")
	}

	v, ok := page.Skill["versions"].(map[string]any)
	if !ok {
		return
	}
	if live, ok := v["live"].(map[string]any); ok {
		page.LiveSeq = jsonInt(live["seq"])
	}
	page.Unpublished, _ = v["unpublished_changes"].(bool)
	page.CanPublish, _ = v["can_publish"].(bool)
	if d, ok := v["draft"].(map[string]any); ok {
		page.DraftSeq = jsonInt(d["seq"])
		if lc, ok := d["lifecycle"].(map[string]any); ok {
			page.DraftGrade, _ = lc["grade"].(string)
			page.DraftShield, _ = lc["shield"].(string)
		}
	}

	page.Versions = s.registryList(r, sess, "/v1/skills/"+url.PathEscape(skillID)+"/versions")
	page.LiveHistory = s.registryList(r, sess, "/v1/skills/"+url.PathEscape(skillID)+"/live-history")
}

// registryList reads one page of a bare-array registry list; nil on any miss.
func (s *server) registryList(r *http.Request, sess *session, path string) []map[string]any {
	body, status, err := s.registryCall(r.Context(), sess, http.MethodGet, path, nil)
	if err != nil || status >= 400 {
		return nil
	}
	var rows []map[string]any
	if json.Unmarshal(body, &rows) != nil {
		return nil
	}
	return rows
}

// jsonInt reads a JSON number decoded into any as an int (0 if absent).
func jsonInt(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return 0
}

// POST /workspaces/{slug}/skills/{id}/live
//
// Form: version_id (empty = make the working copy live; set = roll back to
// that version), plugin_id (which editor to return to).
func (s *server) handleSkillMakeLive(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	back := "/workspaces/" + url.PathEscape(slug) + "/skills/" + url.PathEscape(skillID) + "/edit"
	if pid := strings.TrimSpace(r.FormValue("plugin_id")); pid != "" {
		back = "/workspaces/" + url.PathEscape(slug) + "/plugins/" + url.PathEscape(pid) + "/skills/" + url.PathEscape(skillID) + "/edit"
	}

	reqBody, _ := json.Marshal(map[string]string{
		"version_id": strings.TrimSpace(r.FormValue("version_id")),
		"reason":     strings.TrimSpace(r.FormValue("reason")),
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/skills/"+url.PathEscape(skillID)+"/live", reqBody)
	if err != nil || status >= 400 {
		q := url.Values{"live_error": {registryError(respBody, status, err, "make live failed")}}
		http.Redirect(w, r, back+"?"+q.Encode()+"#activity", http.StatusSeeOther)
		return
	}
	var res struct {
		LiveSeq int `json:"live_seq"`
	}
	_ = json.Unmarshal(respBody, &res)
	http.Redirect(w, r, back+"?made_live="+strconv.Itoa(res.LiveSeq), http.StatusSeeOther)
}
