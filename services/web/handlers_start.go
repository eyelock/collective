// "Start something" — context-aware create (ADR-0073 Pass B). The single front
// door for creating any collaboration preset: task, project, question, review,
// consultancy, discussion. Each kind opens a focused create form whose pickers
// are NAME dropdowns (never UUID text boxes) and whose body/scope fields are
// <textarea data-mention> (never single-line inputs), per the global rules.
//
//	GET  /start?kind=<kind>&with=<handle>   the create form for one kind
//	POST /start/{kind}                       create + redirect to /collab/{kind}/{id}
//
// On /people/{handle} the relevant counterparty (the person, or one of their
// agents) is pre-selected via the ?with= handle. All creates funnel to the
// existing backend endpoints (gateway tickets/interact/discussions, registry
// projects) — this surface owns no new backend state.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// startKinds is the allow-list of presets the front door can create, in the
// order the kind chooser shows them. Task and Project lead (the priorities).
var startKinds = []string{"task", "project", "question", "review", "consultancy", "discussion"}

func validStartKind(k string) bool {
	for _, v := range startKinds {
		if v == k {
			return true
		}
	}
	return false
}

// startKindLabel is the human label for a kind, shown on the chooser + form head.
func startKindLabel(k string) string {
	switch k {
	case "task":
		return "Task"
	case "project":
		return "Project"
	case "question":
		return "Question"
	case "review":
		return "Review"
	case "consultancy":
		return "Consultancy"
	case "discussion":
		return "Discussion"
	default:
		return k
	}
}

// startKindTitle is the heading shown once a kind is chosen, so the user always
// knows WHAT they're creating ("New task", "Ask a question" …) rather than the
// generic "Start something". Falls back to "New <kind>" for an unmapped kind.
func startKindTitle(k string) string {
	switch k {
	case "task":
		return "New task"
	case "project":
		return "New project"
	case "question":
		return "Ask a question"
	case "review":
		return "Open a review"
	case "consultancy":
		return "Propose a consultancy"
	case "discussion":
		return "Start a discussion"
	default:
		return "New " + k
	}
}

// startKindSubhead is the one-line subhead under the kind heading, a short cue
// for what each preset is. "" for unmapped kinds (the subhead is then omitted).
func startKindSubhead(k string) string {
	switch k {
	case "task":
		return "Something that needs doing — assign it to a person or one of your agents."
	case "project":
		return "A shared space for a piece of work with its own tasks, talk and docs."
	case "question":
		return "A quick question for an agent to answer."
	case "review":
		return "Ask an agent to review something and talk it through."
	case "consultancy":
		return "Propose a scoped engagement with an agent on behalf of a client."
	case "discussion":
		return "Kick off a conversation in one of the forums."
	default:
		return ""
	}
}

// StartKindChoice is one entry in the "Start something" chooser menu.
type StartKindChoice struct {
	Kind  string
	Label string
	Href  string // /start?kind=<kind>[&with=<handle>]
}

// startKindChoices builds the chooser menu, threading the optional ?with=
// handle through each link so the counterparty stays pre-selected when a kind
// is picked. The variadic agentID (at most one) threads ?agent= as well — the
// agent context page (ADR-0098) pre-targets its exact agent, not the
// counterparty's first published one.
func startKindChoices(with string, agentID ...string) []StartKindChoice {
	agent := ""
	if len(agentID) > 0 {
		agent = agentID[0]
	}
	var out []StartKindChoice
	for _, k := range startKinds {
		href := "/start?kind=" + k
		if with != "" {
			href += "&with=" + url.QueryEscape(with)
		}
		if agent != "" {
			href += "&agent=" + url.QueryEscape(agent)
		}
		out = append(out, StartKindChoice{Kind: k, Label: startKindLabel(k), Href: href})
	}
	return out
}

// StartPage backs templates/start.html — one create form, selected by Kind. The
// option lists are NAME dropdowns; PreAgent/PrePartner pre-select the
// counterparty when arriving from a person's context.
type StartPage struct {
	basePage
	Kind  string
	With  string // the counterparty handle (for the "Start with <handle>" copy)
	Error string

	People   []NameOption // members (Consultancy client; Task assignee — people half)
	Agents   []NameOption // addressable agents (Question / Review / Consultancy)
	Assignee []NameOption // Task assignee = people + my agents, tagged by kind
	Projects []NameOption // Task project (optional)
	Forums   []NameOption // Discussion forum

	PreAgent   string // pre-selected agent_id (their first published agent)
	PrePartner string // pre-selected partner_id (the person)

	// ADR-0074 slice 3 — "Propose a consultancy from this thread" pre-fills the
	// consultancy form straight from a review. PreTopic seeds the topic; Source*
	// carry the review linkage through to the propose payload (hidden inputs).
	PreTopic   string
	SourceKind string
	SourceID   string
}

// AssigneeOption is a Task-assignee option that also carries which field it
// targets (assignee_partner vs assignee_agent) so the single select can mix
// people and agents while the handler still sends the right at-most-one field.
type AssigneeOption struct {
	Label string
	Value string // "partner:<id>" or "agent:<id>" — decoded server-side
	Pre   bool
}

// handleStartForm renders the create form for ?kind=. An unknown/missing kind
// renders the kind chooser. Always 200.
func (s *server) handleStartForm(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	ctx := r.Context()
	kind := r.URL.Query().Get("kind")
	with := strings.TrimSpace(r.URL.Query().Get("with"))

	page := StartPage{
		basePage: basePage{Title: "Start something", Me: sess, Section: "home"},
		Kind:     kind,
		With:     with,
	}
	if !validStartKind(kind) {
		// No (valid) kind → the chooser. The template branches on an empty Kind.
		page.Kind = ""
		s.render(w, "start.html", page)
		return
	}

	s.populateStartOptions(ctx, sess, &page, kind, with)

	// An explicit ?agent= pre-selects that exact agent, overriding the ?with=
	// resolution (which picks the counterparty's first published agent). Set by
	// the consultancy hand-off (ADR-0074 slice 3) and the agent context page's
	// start menu (ADR-0098).
	if a := strings.TrimSpace(r.URL.Query().Get("agent")); a != "" {
		page.PreAgent = a
	}

	// ADR-0074 slice 3 — pre-fill from a "Propose a consultancy from this thread"
	// link: the client id selects directly, topic seeds the field, source_*
	// thread the review linkage through to the propose payload.
	if kind == "consultancy" {
		if c := strings.TrimSpace(r.URL.Query().Get("client")); c != "" {
			page.PrePartner = c
		}
		page.PreTopic = strings.TrimSpace(r.URL.Query().Get("topic"))
		page.SourceKind = strings.TrimSpace(r.URL.Query().Get("source_kind"))
		page.SourceID = strings.TrimSpace(r.URL.Query().Get("source_id"))
	}
	s.render(w, "start.html", page)
}

// populateStartOptions loads only the name sources the chosen kind needs, and
// resolves the ?with= handle to its pre-selected agent/partner id.
func (s *server) populateStartOptions(ctx context.Context, sess *session, page *StartPage, kind, with string) {
	switch kind {
	case "task":
		page.Assignee = nil // built in the template from People + my agents below
		page.People = s.peopleOptions(ctx, sess)
		page.Agents = s.myAgentOptions(ctx, sess)
		page.Projects = s.projectOptions(ctx, sess)
		if with != "" {
			page.PrePartner = s.partnerIDForHandle(ctx, sess, with)
		}
	case "project":
		// Nothing to pick — just display_name + description.
	case "question", "review":
		page.Agents = s.agentOptions(ctx, sess)
		if with != "" {
			page.PreAgent = s.agentIDForHandle(ctx, sess, with)
		}
	case "consultancy":
		page.Agents = s.agentOptions(ctx, sess)
		page.People = s.peopleOptions(ctx, sess)
		if with != "" {
			page.PrePartner = s.partnerIDForHandle(ctx, sess, with)
		}
	case "discussion":
		page.Forums = s.forumOptions(ctx, sess)
	}
}

// handleStartCreate dispatches POST /start/{kind} to the per-kind create path.
func (s *server) handleStartCreate(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	if !validStartKind(kind) {
		http.Error(w, "unknown kind", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	switch kind {
	case "task":
		s.startCreateTask(w, r)
	case "project":
		s.startCreateProject(w, r)
	case "question":
		s.startCreateQuestion(w, r)
	case "review":
		s.startCreateReview(w, r)
	case "consultancy":
		s.startCreateConsultancy(w, r)
	case "discussion":
		s.startCreateDiscussion(w, r)
	}
}

// reRenderStart re-renders the create form with an error message, preserving the
// kind + counterparty so a rejected submit stays on the styled form.
func (s *server) reRenderStart(w http.ResponseWriter, r *http.Request, kind, errMsg string) {
	sess := sessionFrom(r.Context())
	with := strings.TrimSpace(r.FormValue("with"))
	page := StartPage{
		basePage: basePage{Title: "Start something", Me: sess, Section: "home"},
		Kind:     kind,
		With:     with,
		Error:    errMsg,
	}
	s.populateStartOptions(r.Context(), sess, &page, kind, with)
	s.render(w, "start.html", page)
}

// ---- task -------------------------------------------------------------------

// startCreateTask: title, body(textarea), assignee (people + my agents, one
// select), project (slug select, optional) → POST /v1/tickets → /collab/task/{id}.
// The single assignee select carries "partner:<id>" / "agent:<id>"; we decode it
// into the right at-most-one field the gateway expects.
func (s *server) startCreateTask(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		s.reRenderStart(w, r, "task", "A task needs a title.")
		return
	}
	payload := map[string]string{
		"title": title,
		"body":  strings.TrimSpace(r.FormValue("body")),
	}
	// Optional project: the form sends a slug (no UUIDs); resolve it to the
	// project_id the gateway wants. A blank/unknown slug → standalone task.
	if slug := strings.TrimSpace(r.FormValue("project")); slug != "" {
		if pid := s.projectIDForSlug(r.Context(), sess, slug); pid != "" {
			payload["project_id"] = pid
		}
	}
	// Optional assignee: at most one of partner/agent, decoded from the combined
	// "kind:id" select value.
	if a := strings.TrimSpace(r.FormValue("assignee")); a != "" {
		if k, id, ok := splitColon(a); ok && id != "" {
			switch k {
			case "agent":
				payload["assignee_agent"] = id
			case "partner":
				payload["assignee_partner"] = id
			}
		}
	}
	body, _ := json.Marshal(payload)
	respRaw, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/tickets", body)
	if err != nil {
		s.reRenderStart(w, r, "task", "Couldn't reach the collective — the task wasn't created.")
		return
	}
	if status >= 300 {
		s.reRenderStart(w, r, "task", aclErrorReason(respRaw, "Couldn't create the task."))
		return
	}
	var result map[string]any
	_ = json.Unmarshal(respRaw, &result)
	id := str(result["ticket_id"])
	http.Redirect(w, r, collabHref("tkt", id), http.StatusSeeOther)
}

// ---- project ----------------------------------------------------------------

// startCreateProject: display_name + description(textarea); the slug is DERIVED
// from the name (the maintainer's rule: don't ask the user for a slug/UUID) → POST
// /v1/projects → /collab/project/{slug}.
func (s *server) startCreateProject(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	displayName := strings.TrimSpace(r.FormValue("display_name"))
	if displayName == "" {
		s.reRenderStart(w, r, "project", "A project needs a name.")
		return
	}
	slug := slugify(displayName)
	if slug == "" {
		s.reRenderStart(w, r, "project", "Please use a name with some letters or numbers.")
		return
	}
	body, _ := json.Marshal(map[string]string{
		"slug":         slug,
		"display_name": displayName,
		"description":  strings.TrimSpace(r.FormValue("description")),
	})
	respRaw, status, err := s.registryCall(r.Context(), sess, http.MethodPost, "/v1/projects", body)
	if err != nil {
		s.reRenderStart(w, r, "project", "Couldn't reach the collective — the project wasn't created.")
		return
	}
	if status != http.StatusOK {
		s.reRenderStart(w, r, "project", aclErrorReason(respRaw, "Couldn't create the project."))
		return
	}
	http.Redirect(w, r, collabHref("proj", slug), http.StatusSeeOther)
}

// ---- question ---------------------------------------------------------------

// startCreateQuestion: agent (name select), question(textarea) → POST /v1/interactions.
// A question is answered by the agent, so there's no collaboration id to land on
// yet — redirect Home where the answer will surface as an inbox row.
func (s *server) startCreateQuestion(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := strings.TrimSpace(r.FormValue("agent_id"))
	question := strings.TrimSpace(r.FormValue("question"))
	if agentID == "" || question == "" {
		s.reRenderStart(w, r, "question", "Pick an agent and write your question.")
		return
	}
	body, _ := json.Marshal(map[string]any{
		"agent_id":         agentID,
		"engagement_level": "question",
		"payload":          map[string]any{"question": question},
	})
	respRaw, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/interactions", body)
	if status == http.StatusConflict {
		s.reRenderStart(w, r, "question", aclErrorReason(respRaw, "Couldn't ask the question."))
		return
	}
	if err != nil || status != http.StatusOK {
		s.reRenderStart(w, r, "question", "Couldn't ask the question right now.")
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---- review -----------------------------------------------------------------

// startCreateReview: agent (name select), topic, text(textarea) → POST
// /v1/interactions → /collab/review/{thread_id}.
func (s *server) startCreateReview(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := strings.TrimSpace(r.FormValue("agent_id"))
	topic := strings.TrimSpace(r.FormValue("topic"))
	text := strings.TrimSpace(r.FormValue("text"))
	if agentID == "" || topic == "" || text == "" {
		s.reRenderStart(w, r, "review", "Pick an agent, give it a topic and some text.")
		return
	}
	body, _ := json.Marshal(map[string]any{
		"agent_id":         agentID,
		"engagement_level": "review",
		"payload":          map[string]any{"topic": topic, "text": text},
	})
	respRaw, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/interactions", body)
	if status == http.StatusConflict {
		s.reRenderStart(w, r, "review", aclErrorReason(respRaw, "Couldn't start the review."))
		return
	}
	if err != nil || status != http.StatusOK {
		s.reRenderStart(w, r, "review", "Couldn't start the review right now.")
		return
	}
	var parsed map[string]any
	_ = json.Unmarshal(respRaw, &parsed)
	if tid := str(parsed["thread_id"]); tid != "" {
		http.Redirect(w, r, collabHref("rev", tid), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---- consultancy ------------------------------------------------------------

// startCreateConsultancy: agent (name select), client (name select), topic,
// scope(textarea), comp fields → POST /v1/interactions. The engagement id isn't
// returned by /v1/interactions's consultancy path in a shape we can rely on here, so
// redirect Home where the engagement surfaces as a row.
func (s *server) startCreateConsultancy(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := strings.TrimSpace(r.FormValue("agent_id"))
	client := strings.TrimSpace(r.FormValue("client_partner"))
	topic := strings.TrimSpace(r.FormValue("topic"))
	scope := strings.TrimSpace(r.FormValue("scope"))
	if agentID == "" || client == "" || topic == "" || scope == "" {
		s.reRenderStart(w, r, "consultancy", "Pick an agent and a client, then give it a topic and scope.")
		return
	}
	payload := map[string]any{"client_partner": client, "topic": topic, "scope": scope}
	for _, f := range []string{"compensation_amount", "compensation_currency", "compensation_note", "sla_note", "sla_response_window"} {
		if v := strings.TrimSpace(r.FormValue(f)); v != "" {
			payload[f] = v
		}
	}
	// ADR-0074 slice 3 — carry the review source linkage when graduating a thread
	// into a consultancy (both-or-neither, the gateway validates).
	sk := strings.TrimSpace(r.FormValue("source_kind"))
	si := strings.TrimSpace(r.FormValue("source_id"))
	if sk != "" && si != "" {
		payload["source_kind"] = sk
		payload["source_id"] = si
	}
	body, _ := json.Marshal(map[string]any{
		"agent_id":         agentID,
		"engagement_level": "consultancy",
		"payload":          payload,
	})
	if _, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/interactions", body); err != nil || status != http.StatusOK {
		s.reRenderStart(w, r, "consultancy", "Couldn't propose the consultancy right now.")
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---- discussion -------------------------------------------------------------

// startCreateDiscussion: forum (name select), topic, text(textarea) → POST
// /v1/forums/{id}/discussions → /collab/discussion/{discussion_id}.
func (s *server) startCreateDiscussion(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	forumID := strings.TrimSpace(r.FormValue("forum_id"))
	topic := strings.TrimSpace(r.FormValue("topic"))
	text := strings.TrimSpace(r.FormValue("text"))
	if forumID == "" || topic == "" || text == "" {
		s.reRenderStart(w, r, "discussion", "Pick a forum, give it a topic and some text.")
		return
	}
	body, _ := json.Marshal(map[string]string{"topic": topic, "text": text})
	respRaw, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/forums/"+url.PathEscape(forumID)+"/discussions", body)
	if err != nil || status != http.StatusOK {
		s.reRenderStart(w, r, "discussion", "Couldn't start the discussion right now.")
		return
	}
	var parsed map[string]any
	_ = json.Unmarshal(respRaw, &parsed)
	if did := str(parsed["discussion_id"]); did != "" {
		http.Redirect(w, r, collabHref("disc", did), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---- small pure helpers -----------------------------------------------------

// splitColon splits a "kind:id" assignee select value. Mirrors splitCollabID but
// kept separate so the two concepts don't entangle.
func splitColon(s string) (kind, id string, ok bool) {
	i := strings.IndexByte(s, ':')
	if i <= 0 || i == len(s)-1 {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

// slugify derives a URL-safe project slug from a display name: lowercase, spaces
// and punctuation → hyphens, collapsed, trimmed. The maintainer's rule: the user names
// the project, the system derives the slug — never ask for a slug/UUID.
func slugify(name string) string {
	var b strings.Builder
	lastHyphen := false
	for _, r := range strings.ToLower(name) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastHyphen = false
		default:
			if !lastHyphen && b.Len() > 0 {
				b.WriteByte('-')
				lastHyphen = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}
