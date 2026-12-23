// Capture-from-use (ADR-0158, S5) — the web half of turning a live concierge
// conversation into skill knowledge. The transcript is assembled server-side
// from the session's concierge turns (the same source the drawer renders), so a
// plain navigation to this page keeps it — no client-side transcript plumbing.
// The Partner picks a workspace and a mode:
//   - "new"    → the gateway drafts a full SKILL.md; we parse it and create the
//     skill, then land on its editor (the S8b import pattern).
//   - "append" → the gateway drafts a short addendum; we append it to the skill's
//     current body and land on its editor with the result pre-loaded
//     UNSAVED — an LLM edit to existing content never auto-persists.
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/eyelock/collective/libs/skillspec"
)

// GET /concierge/capture
func (s *server) handleConciergeCapture(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	page := CapturePage{
		basePage:   basePage{Title: "Turn this into a skill", Me: sess, Section: "skills", HideConcierge: true},
		Transcript: conciergeTranscriptMarkdown(sess.Concierge),
		Workspaces: s.captureWorkspaces(r, sess),
	}
	s.render(w, "concierge_capture.html", page)
}

// GET /concierge/capture/skills?slug=<slug>
// Dependent picker: the skills a chosen workspace offers for the "append" mode.
func (s *server) handleConciergeCaptureSkills(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := strings.TrimSpace(r.URL.Query().Get("slug"))
	page := CapturePage{Slug: slug}
	if slug != "" {
		page.Skills = s.captureSkills(r, sess, slug)
	}
	s.renderFragment(w, "fragment_capture_skills", page)
}

// POST /concierge/capture
func (s *server) handleConciergeCapturePost(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	transcript := strings.TrimSpace(r.FormValue("transcript"))
	slug := strings.TrimSpace(r.FormValue("slug"))
	mode := strings.TrimSpace(r.FormValue("mode"))
	skillID := strings.TrimSpace(r.FormValue("skill_id"))

	if transcript == "" {
		s.renderCaptureError(w, r, sess, "There's no conversation to capture yet — ask the Concierge something first.")
		return
	}
	if slug == "" {
		s.renderCaptureError(w, r, sess, "Choose a workspace to hold the skill.")
		return
	}
	if mode != "new" && mode != "append" {
		s.renderCaptureError(w, r, sess, "Choose whether to create a new skill or add to an existing one.")
		return
	}
	if mode == "append" && skillID == "" {
		s.renderCaptureError(w, r, sess, "Choose the skill to add the correction to.")
		return
	}

	// One metered draft call (ADR-0158) — nothing is saved by the gateway.
	reqBody, _ := json.Marshal(map[string]string{"transcript": transcript, "mode": mode, "skill_id": skillID})
	respBody, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/skills/draft-from-transcript", reqBody)
	if err != nil || status >= 400 {
		s.renderCaptureError(w, r, sess, registryError(respBody, status, err, "couldn't draft from the transcript"))
		return
	}
	var drafted struct {
		Content string `json:"content"`
	}
	if json.Unmarshal(respBody, &drafted) != nil || strings.TrimSpace(drafted.Content) == "" {
		s.renderCaptureError(w, r, sess, "The draft came back empty — try again.")
		return
	}

	if mode == "append" {
		s.captureAppend(w, r, sess, slug, skillID, drafted.Content)
		return
	}
	s.captureNew(w, r, sess, slug, drafted.Content)
}

// captureNew parses the drafted SKILL.md, creates the skill, and lands on its
// editor — the exact create-and-redirect shape S8b import uses.
func (s *server) captureNew(w http.ResponseWriter, r *http.Request, sess *session, slug, content string) {
	name, fmJSON, body, err := parseSkillMarkdown(content)
	if err != nil {
		s.renderCaptureError(w, r, sess, "The draft wasn't a valid SKILL.md ("+err.Error()+") — try again.")
		return
	}
	createBody, _ := json.Marshal(map[string]any{
		"name":         name,
		"frontmatter":  fmJSON,
		"body":         body,
		"runtime_mode": "",
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/skills", createBody)
	if err != nil || status >= 400 {
		s.renderCaptureError(w, r, sess, registryError(respBody, status, err, "couldn't create the skill"))
		return
	}
	var created struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(respBody, &created) != nil || created.ID == "" {
		s.renderCaptureError(w, r, sess, "The skill was created but its id was unreadable — check the skills list.")
		return
	}
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills/"+url.PathEscape(created.ID)+"/edit#contents", http.StatusSeeOther)
}

// captureAppend reads the target skill's current body, appends the drafted
// addendum, and stashes the result for the editor to pre-load UNSAVED (ADR-0158:
// an LLM edit to existing content needs a human-reviewed Save, never a silent PUT).
func (s *server) captureAppend(w http.ResponseWriter, r *http.Request, sess *session, slug, skillID, addendum string) {
	skill, err := s.registryGetJSON(r.Context(), sess, "/v1/skills/"+url.PathEscape(skillID))
	if err != nil {
		s.renderCaptureError(w, r, sess, "Couldn't load that skill: "+err.Error())
		return
	}
	current, _ := skill["body"].(string)
	appended := strings.TrimRight(current, "\n") + "\n\n" + strings.TrimSpace(addendum) + "\n"
	s.stashCapturedBody(sess, skillID, appended)
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills/"+url.PathEscape(skillID)+"/edit#contents", http.StatusSeeOther)
}

func (s *server) renderCaptureError(w http.ResponseWriter, r *http.Request, sess *session, msg string) {
	page := CapturePage{
		basePage:   basePage{Title: "Turn this into a skill", Me: sess, Section: "skills", HideConcierge: true},
		Transcript: conciergeTranscriptMarkdown(sess.Concierge),
		Workspaces: s.captureWorkspaces(r, sess),
		Error:      msg,
	}
	s.renderStatus(w, "concierge_capture.html", http.StatusBadRequest, page)
}

// captureWorkspaces lists the workspaces the Partner can write skills into — the
// ones where they hold a role (my_role set), not public workspaces they can only
// read. A registry blip yields an empty list; the form explains rather than errors.
func (s *server) captureWorkspaces(r *http.Request, sess *session) []captureWorkspace {
	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces")
	if err != nil {
		return nil
	}
	raw, _ := resp["workspaces"].([]any)
	out := make([]captureWorkspace, 0, len(raw))
	for _, it := range raw {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if role, _ := m["my_role"].(string); role == "" {
			continue // read-only / public membership — can't author here
		}
		slug, _ := m["slug"].(string)
		name, _ := m["display_name"].(string)
		if slug == "" {
			continue
		}
		if name == "" {
			name = slug
		}
		out = append(out, captureWorkspace{Slug: slug, Name: name})
	}
	return out
}

// captureSkills lists a workspace's skills for the append picker.
func (s *server) captureSkills(r *http.Request, sess *session, slug string) []captureSkill {
	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/skills")
	if err != nil {
		return nil
	}
	raw, _ := resp["skills"].([]any)
	out := make([]captureSkill, 0, len(raw))
	for _, it := range raw {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		name, _ := m["name"].(string)
		if id == "" {
			continue
		}
		out = append(out, captureSkill{ID: id, Name: name})
	}
	return out
}

// conciergeTranscriptMarkdown renders the session's concierge turns as the same
// Markdown the drawer's "Copy as Markdown" produces (concierge.js build("md")):
// each turn as `### <author>` then its raw markdown body. Empty turns are skipped;
// no turns yields "".
func conciergeTranscriptMarkdown(turns []conciergeTurn) string {
	var parts []string
	for _, t := range turns {
		body := strings.TrimSpace(t.Text)
		if body == "" {
			continue
		}
		author := "Concierge"
		if t.Role == "you" {
			author = "You"
		}
		parts = append(parts, "### "+author+"\n\n"+body)
	}
	if len(parts) == 0 {
		return ""
	}
	return "# Concierge transcript\n\n" + strings.Join(parts, "\n\n") + "\n"
}

// parseSkillMarkdown splits a drafted SKILL.md into the create-endpoint shape
// (name / JSON frontmatter / body), mirroring the registry's import parser
// (services/registry/skill_import.go). Tolerates a stray ```-fence the model may
// wrap the document in despite the prompt.
func parseSkillMarkdown(content string) (name string, fmJSON json.RawMessage, body string, err error) {
	fmText, bodyBytes, ok := skillspec.SplitFrontmatter([]byte(stripCodeFence(content)))
	if !ok {
		return "", nil, "", errNoFrontmatter
	}
	var fm map[string]any
	if err := yaml.Unmarshal([]byte(fmText), &fm); err != nil {
		return "", nil, "", err
	}
	if fm == nil {
		fm = map[string]any{}
	}
	j, err := json.Marshal(fm)
	if err != nil {
		return "", nil, "", err
	}
	name, _ = fm["name"].(string)
	return name, j, string(bodyBytes), nil
}

var errNoFrontmatter = errStr("missing the --- frontmatter block")

type errStr string

func (e errStr) Error() string { return string(e) }

// stripCodeFence removes a single enclosing ``` / ```markdown fence if the whole
// document is wrapped in one — the model is told not to, but tolerate it so a
// stray fence doesn't cost the Partner a metered redraft.
func stripCodeFence(s string) string {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "```") {
		return s
	}
	nl := strings.IndexByte(t, '\n')
	if nl < 0 {
		return s
	}
	t = t[nl+1:] // drop the opening fence line (```markdown / ```)
	if i := strings.LastIndex(t, "```"); i >= 0 {
		t = t[:i]
	}
	return strings.TrimSpace(t)
}
