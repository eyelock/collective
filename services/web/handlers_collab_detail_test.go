package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// splitCollabID parses the source-prefixed id; the prefix is the first segment,
// the remainder is everything after the first colon (kept intact).
func TestSplitCollabID(t *testing.T) {
	cases := []struct {
		in           string
		prefix, rest string
		ok           bool
	}{
		{"tkt:abc", "tkt", "abc", true},
		{"proj:my-slug", "proj", "my-slug", true},
		{"con:a:b", "con", "a:b", true}, // colon in remainder is fine
		{"nocolon", "", "", false},
		{":leading", "", "", false},
		{"trailing:", "", "", false},
		{"", "", "", false},
	}
	for _, c := range cases {
		p, r, ok := splitCollabID(c.in)
		if p != c.prefix || r != c.rest || ok != c.ok {
			t.Errorf("splitCollabID(%q) = (%q,%q,%v), want (%q,%q,%v)", c.in, p, r, ok, c.prefix, c.rest, c.ok)
		}
	}
}

// ticketDetail (the priority preset): comments → Conversation, the ticket itself
// → one Task row, external bindings → Sync, creator ⇄ assignee → Parties, draft
// lifecycle → "draft · " state prefix.
func TestCollabDetail_ticket(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK,
		`[{"partner_id":"p-priya","username":"priya"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"p-priya","username":"priya"}]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/tickets/t1", http.StatusOK, `{
		"title":"Re-sequence set-up","status":"in_progress","lifecycle":"draft",
		"created_by_username":"kai","assignee_partner":"p-priya",
		"comments":[{"author_username":"kai","body":"yes if van booked","created_at":"2026-05-13T00:00:00Z"}]
	}`)
	gw.on(http.MethodGet, "/v1/tickets/t1/bindings", http.StatusOK,
		`{"bindings":[{"adapter_type":"github-issues","external_ref":"#142"}]}`)

	s := newTestServer(t, reg, gw, nil)
	d, notes := s.collabDetail(ctxReq(http.MethodGet, "/collab/task/t1", "", nil).Context(), testSession(), "tkt:t1")

	if len(notes) != 0 {
		t.Fatalf("expected no notes, got %v", notes)
	}
	if d.Kind != "task" || d.Depth != "task" {
		t.Errorf("kind/depth wrong: %+v", d)
	}
	if d.Title != "Re-sequence set-up" {
		t.Errorf("title = %q", d.Title)
	}
	if d.State != "draft · in_progress" {
		t.Errorf("state = %q, want draft · in_progress", d.State)
	}
	if d.Parties != "kai ⇄ priya" {
		t.Errorf("parties = %q, want kai ⇄ priya", d.Parties)
	}
	if len(d.Conversation) != 1 || d.Conversation[0].Author != "kai" || d.Conversation[0].Body != "yes if van booked" {
		t.Errorf("conversation wrong: %+v", d.Conversation)
	}
	if len(d.Tasks) != 1 || d.Tasks[0].Title != "Re-sequence set-up" || d.Tasks[0].Assignee != "priya" {
		t.Errorf("tasks wrong: %+v", d.Tasks)
	}
	if len(d.Sync) != 1 || d.Sync[0] != "GitHub #142" {
		t.Errorf("sync wrong: %+v", d.Sync)
	}
}

// The UUID display bug (ADR-0073): a ticket assigned to an AGENT must render the
// agent's NAME in the assignee column, never "10000000 (agent)". The resolver
// (built off /v1/agents + the caller's workspace agents) supplies the name.
func TestCollabDetail_ticketAgentAssigneeByName(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK,
		`[{"agent_id":"10000000-0000-0000-0000-000000000000","name":"onboarding-guide","owner_username":"kai"}]`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/tickets/t1", http.StatusOK, `{
		"title":"Draft the timeline","status":"in_progress","created_by_username":"kai",
		"assignee_agent":"10000000-0000-0000-0000-000000000000"
	}`)
	gw.on(http.MethodGet, "/v1/tickets/t1/bindings", http.StatusOK, `{"bindings":[]}`)

	s := newTestServer(t, reg, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/collab/task/t1", "", nil).Context(), testSession(), "tkt:t1")

	if len(d.Tasks) != 1 || d.Tasks[0].Assignee != "onboarding-guide (agent)" {
		t.Fatalf("agent assignee should resolve to its name, got %+v", d.Tasks)
	}
	// The Parties line carries the assignee too — it must not leak the UUID.
	if strings.Contains(d.Parties, "10000000") {
		t.Errorf("parties leaked the agent UUID: %q", d.Parties)
	}
	if d.Parties != "kai ⇄ onboarding-guide (agent)" {
		t.Errorf("parties = %q, want kai ⇄ onboarding-guide (agent)", d.Parties)
	}
}

// projectDetail (the all-three-media showcase): overview → "N members" + state,
// gateway tickets → Tasks, docs empty (retired), discussion note appended.
func TestCollabDetail_project(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK,
		`[{"partner_id":"p-priya","username":"priya"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"p-priya","username":"priya"}]}`)
	reg.on(http.MethodGet, "/v1/projects/reno", http.StatusOK, `{
		"project":{"project_id":"pid-1","display_name":"Renovation","status":"active","slug":"reno"},
		"partner_members":[{"partner_id":"p-priya"},{"partner_id":"p-kai"}],
		"agent_members":[{"agent_id":"ag-1"}]
	}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[{"ticket_id":"t1","title":"Confirm skip","status":"done","assignee_partner":"p-priya"}]`)

	s := newTestServer(t, reg, gw, nil)
	d, notes := s.collabDetail(ctxReq(http.MethodGet, "/collab/project/reno", "", nil).Context(), testSession(), "proj:reno")

	if d.Kind != "project" || d.Depth != "project" {
		t.Errorf("kind/depth wrong: %+v", d)
	}
	if d.Title != "Renovation" || d.State != "active" {
		t.Errorf("title/state wrong: title=%q state=%q", d.Title, d.State)
	}
	if d.Parties != "3 members" {
		t.Errorf("parties = %q, want 3 members", d.Parties)
	}
	if len(d.Tasks) != 1 || d.Tasks[0].Title != "Confirm skip" || d.Tasks[0].State != "done" || d.Tasks[0].Assignee != "priya" {
		t.Errorf("tasks wrong: %+v", d.Tasks)
	}
	// The discussion note is expected (best-effort empty conversation).
	if !strings.Contains(strings.Join(notes, " | "), "Project discussions") {
		t.Errorf("expected discussion note, got %v", notes)
	}
	if len(d.Actions) == 0 {
		t.Errorf("project should carry presentational actions")
	}
}

// reviewDetail now surfaces tasks linked to the review via source_kind/source_id
// (ADR-0073), and the review kind supports the "Add task" affordance.
func TestCollabDetail_reviewLinkedTasks(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK,
		`[{"partner_id":"p-kai","username":"kai"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"p-kai","username":"kai"}]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/reviews/r1", http.StatusOK,
		`{"topic":"T20 thread","status":"open","asker_username":"sam","target_username":"kai","turns":[]}`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK,
		`[{"ticket_id":"t9","title":"Draft the timeline","status":"todo","assignee_partner":"p-kai"}]`)

	s := newTestServer(t, reg, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/collab/review/r1", "", nil).Context(), testSession(), "rev:r1")

	if d.Kind != "review" || !d.CanAddTask() {
		t.Errorf("review should support add-task: kind=%q canAdd=%v", d.Kind, d.CanAddTask())
	}
	if len(d.Tasks) != 1 || d.Tasks[0].Title != "Draft the timeline" || d.Tasks[0].Assignee != "kai" {
		t.Errorf("review linked tasks wrong: %+v", d.Tasks)
	}
}

// handleCollabAddTask creates a gateway ticket carrying the collaboration's
// source_kind/source_id + decoded assignee, then redirects back to the collab.
func TestHandleCollabAddTask(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/tickets", http.StatusOK, `{"status":"ok","ticket_id":"t-new"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/collab/review/r1/task",
		"title=Follow+up&body=do+it&assignee=partner:p-kai",
		map[string]string{"kind": "review", "id": "r1"})
	s.handleCollabAddTask(rec, r)

	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/collab/review/r1" {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	c := gw.lastTo(http.MethodPost, "/v1/tickets")
	if c == nil {
		t.Fatal("POST /v1/tickets not called")
	}
	for _, want := range []string{`"source_kind":"review"`, `"source_id":"r1"`, `"assignee_partner":"p-kai"`, `"title":"Follow up"`} {
		if !strings.Contains(string(c.body), want) {
			t.Errorf("ticket payload missing %q: %s", want, string(c.body))
		}
	}
}

// An unsupported kind (e.g. a task or project) does NOT create a ticket — it just
// redirects back (guards against spurious source links).
func TestHandleCollabAddTask_unsupportedKind(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/tickets", http.StatusOK, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/collab/task/t1/task", "title=x&body=y",
		map[string]string{"kind": "task", "id": "t1"})
	s.handleCollabAddTask(rec, r)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d, want 303", rec.Code)
	}
	if gw.lastTo(http.MethodPost, "/v1/tickets") != nil {
		t.Error("unsupported kind must not create a ticket")
	}
}

// A failing fetch degrades to a note + minimal header, never erroring.
func TestCollabDetail_ticketFailureDegrades(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodGet, "/v1/tickets/t1", http.StatusInternalServerError, `{}`)
	s := newTestServer(t, nil, gw, nil)
	d, notes := s.collabDetail(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), "tkt:t1")
	if len(notes) == 0 {
		t.Errorf("expected a degradation note")
	}
	if d.Kind != "task" {
		t.Errorf("kind should still be set on failure: %+v", d)
	}
}

// Unknown / unparseable ids render gracefully (a note, never a panic/500).
func TestCollabDetail_unknownID(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	d, notes := s.collabDetail(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), "garbage")
	if len(notes) == 0 || d.Title != "Unknown collaboration" {
		t.Errorf("unparseable id should degrade gracefully: detail=%+v notes=%v", d, notes)
	}
}

// The handler always renders 200 and shows the spine section headings.
func TestHandleCollabDetail_renders(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/tickets/t1", http.StatusOK,
		`{"title":"Call the caterer","status":"todo","created_by_username":"kai"}`)
	gw.on(http.MethodGet, "/v1/tickets/t1/bindings", http.StatusOK, `{"bindings":[]}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleCollabDetail(rec, ctxReq(http.MethodGet, "/collab/task/t1", "", map[string]string{"kind": "task", "id": "t1"}))

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Call the caterer", "💬 Conversation", "☑ Tasks", "← back"} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

// D1 — the question answer box. A question read off GET /v1/questions/{id} whose
// target IS the caller (tPartner) and which is still open shows a real answer box
// (CanAnswer); the conversation shows the asker's question.
func TestCollabDetail_question_targetSeesAnswerBox(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/questions/q1", http.StatusOK, `{
		"id":"q1","asker_partner":"p-priya","asker_username":"priya",
		"target_partner":"`+tPartner+`","target_username":"`+tUser+`",
		"question":"Can you certify antique clocks?","status":"open","asked_at":"2026-06-01T00:00:00Z"
	}`)
	s := newTestServer(t, nil, gw, nil)
	d, notes := s.collabDetail(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), "q:q1")
	if len(notes) != 0 {
		t.Fatalf("unexpected notes: %v", notes)
	}
	if !d.CanAnswer || d.AnswerID != "q1" || !d.HasAnswerBox() {
		t.Errorf("target should see the answer box: %+v", d)
	}
	if len(d.Conversation) != 1 || d.Conversation[0].Body != "Can you certify antique clocks?" {
		t.Errorf("conversation should carry the question: %+v", d.Conversation)
	}
}

// A non-target reader of an open question does NOT get the answer box (only the
// target answers); the box is the labelled disabled state.
func TestCollabDetail_question_nonTargetNoBox(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/questions/q1", http.StatusOK, `{
		"id":"q1","asker_partner":"`+tPartner+`","asker_username":"`+tUser+`",
		"target_partner":"p-kai","target_username":"kai",
		"question":"Can you certify antique clocks?","status":"open","asked_at":"2026-06-01T00:00:00Z"
	}`)
	s := newTestServer(t, nil, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), "q:q1")
	if d.CanAnswer || d.HasAnswerBox() {
		t.Errorf("non-target must not see the answer box: %+v", d)
	}
	if !strings.Contains(d.ReplyNote, "kai") {
		t.Errorf("non-target note should name the answerer: %q", d.ReplyNote)
	}
}

// An already-answered question shows the answer text in the conversation and no
// answer box (even for the target — there's nothing left to answer).
func TestCollabDetail_question_answeredShowsAnswer(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/questions/q1", http.StatusOK, `{
		"id":"q1","asker_partner":"p-priya","asker_username":"priya",
		"target_partner":"`+tPartner+`","target_username":"`+tUser+`",
		"question":"Can you certify antique clocks?","answer":"Yes — bring it over.",
		"status":"answered","asked_at":"2026-06-01T00:00:00Z","answered_at":"2026-06-02T00:00:00Z"
	}`)
	s := newTestServer(t, nil, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), "q:q1")
	if d.CanAnswer || d.HasAnswerBox() {
		t.Errorf("answered question must not show the answer box: %+v", d)
	}
	if len(d.Conversation) != 2 || d.Conversation[1].Body != "Yes — bring it over." {
		t.Errorf("answered question should show the answer in the thread: %+v", d.Conversation)
	}
}

// The answer POST forwards the AnswerRequest{answer} body to gateway
// /v1/questions/{id}/answers (the question id travels in the URL, not the
// body) and redirects back to the question detail.
func TestHandleQuestionAnswer(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/questions/q1/answers", http.StatusOK, `{"status":"ok","question_id":"q1"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/collab/question/q1/answer", "answer=Yes%2C+we+can.",
		map[string]string{"id": "q1"})
	s.handleQuestionAnswer(rec, r)

	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/collab/question/q1" {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	c := gw.lastTo(http.MethodPost, "/v1/questions/q1/answers")
	if c == nil {
		t.Fatal("POST /v1/questions/q1/answers not called")
	}
	if !strings.Contains(string(c.body), `"answer":"Yes, we can."`) {
		t.Errorf("answer payload missing answer text: %s", string(c.body))
	}
}

// An empty answer is a no-op redirect — the gateway is never called.
func TestHandleQuestionAnswer_empty(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/questions/q1/answers", http.StatusOK, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/collab/question/q1/answer", "answer=", map[string]string{"id": "q1"})
	s.handleQuestionAnswer(rec, r)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d, want 303", rec.Code)
	}
	if gw.lastTo(http.MethodPost, "/v1/questions/q1/answers") != nil {
		t.Error("empty answer must not call the gateway")
	}
}

// The task page carries the SAME external-integrations panel forum pages
// render — bindings table + Track-adapter picker posting to the ticket's
// binding route. Without it, GitHub Issues / JIRA were unreachable in the UI.
func TestCollabDetail_ticketBindingPanel(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/tickets/t1", http.StatusOK, `{"title":"Call the caterer","status":"todo","lifecycle":"draft","created_by_username":"kai","comments":[]}`)
	gw.on(http.MethodGet, "/v1/tickets/t1/bindings", http.StatusOK, `{"bindings":[]}`)
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK,
		`{"integrations":[{"id":"gi-1","owner_scope":"partner","adapter_type":"github-issues","display_name":"My GitHub","enabled_spines":["tasks"]},`+
			`{"id":"sl-1","owner_scope":"partner","adapter_type":"slack","display_name":"My Slack","enabled_spines":["discuss"]}]}`)

	s := newTestServer(t, reg, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/collab/task/t1", "", nil).Context(), testSession(), "tkt:t1")

	if d.TaskUUID != "t1" {
		t.Errorf("TaskUUID = %q, want t1", d.TaskUUID)
	}
	if len(d.Integrations) != 1 {
		t.Fatalf("picker integrations = %+v, want only the Track set (github-issues)", d.Integrations)
	}
	if at, _ := d.Integrations[0]["adapter_type"].(string); at != "github-issues" {
		t.Errorf("picker adapter = %q — slack must not be offered for a task", at)
	}

	// And the rendered page carries the panel posting to the ticket route.
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/collab/task/t1", "", map[string]string{"kind": "task", "id": "t1"})
	s.handleCollabDetail(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"<strong>Spines</strong>", `action="/tickets/t1/bindings"`, "My GitHub"} {
		if !strings.Contains(body, want) {
			t.Errorf("task page missing %q", want)
		}
	}
}
