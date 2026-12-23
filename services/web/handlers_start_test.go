// Tests for the "Start something" create surface + collaboration reply/action
// handlers (ADR-0073 Pass B). Shared test infra (newTestServer, newFake, ctxReq,
// lastTo) lives in seam_test.go.
//
// Two cross-cutting global-rule assertions run over the rendered create forms:
//   - NO UUID text inputs — every party/agent/project/forum picker is a <select>
//     or, for member/agent name pickers, a Basecoat searchable combobox (#329).
//   - Every body/scope/description field is a <textarea data-rich> (ADR-0073 rich text).
package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ---- the start chooser + per-kind forms render with name selects -------------

func TestHandleStartForm_chooser(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.handleStartForm(rec, ctxReq(http.MethodGet, "/start", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	// Every kind link is offered, Task + Project first.
	for _, want := range []string{"/start?kind=task", "/start?kind=project", "/start?kind=question",
		"/start?kind=review", "/start?kind=consultancy", "/start?kind=discussion"} {
		if !strings.Contains(body, want) {
			t.Errorf("chooser missing %q", want)
		}
	}
}

// The task form: assignee is a name <select> of people + my agents (values
// "partner:" / "agent:"), project is a name <select> of slugs — no UUID inputs —
// and the details field is a <textarea>.
func TestHandleStartForm_taskNameSelectsNoUUID(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK,
		`[{"partner_id":"p-priya","username":"priya"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"p-priya","username":"priya"}]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK,
		`{"agents":[{"agent_id":"ag-1","name":"helper"}]}`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK,
		`{"projects":[{"slug":"reno","display_name":"Renovation"}]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleStartForm(rec, ctxReq(http.MethodGet, "/start?kind=task", "", nil))
	body := rec.Body.String()

	assertNoUUIDInputs(t, body)
	assertHasTextarea(t, body, "body")
	// The heading reflects the kind so the user knows WHAT they're creating.
	if !strings.Contains(body, "New task") {
		t.Errorf("task form heading should say %q, body: %s", "New task", body)
	}
	// People + my agents appear by NAME, encoded as partner:/agent: values. The
	// assignee picker is a searchable combobox (#329); its options carry the
	// partner:/agent: value in data-value, the visible option text is the name.
	for _, want := range []string{`id="start-assignee-combobox"`, `data-value="partner:p-priya"`, ">priya<",
		`data-value="agent:ag-1"`, ">helper<", `id="project"`, `value="reno"`, ">Renovation<"} {
		if !strings.Contains(body, want) {
			t.Errorf("task form missing %q", want)
		}
	}
}

// Project form: name + description(textarea) only — no slug input (slug is
// derived), no UUID inputs.
func TestHandleStartForm_projectNoSlugNoUUID(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.handleStartForm(rec, ctxReq(http.MethodGet, "/start?kind=project", "", nil))
	body := rec.Body.String()
	assertNoUUIDInputs(t, body)
	assertHasTextarea(t, body, "description")
	if !strings.Contains(body, "New project") {
		t.Errorf("project form heading should say %q, body: %s", "New project", body)
	}
	if strings.Contains(body, `name="slug"`) {
		t.Errorf("project form must not ask for a slug")
	}
	if !strings.Contains(body, `name="display_name"`) {
		t.Errorf("project form must ask for a name")
	}
}

// Question/Review/Consultancy/Discussion forms each use agent/forum/client name
// selects + a textarea body, and pre-select the counterparty's agent on review.
func TestHandleStartForm_questionPreselectsAgent(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[{"partner_id":"p-kai","username":"kai"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"p-kai","username":"kai"}]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK,
		`[{"agent_id":"ag-kai","name":"kai-bot","owner_username":"kai"}]`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleStartForm(rec, ctxReq(http.MethodGet, "/start?kind=question&with=kai", "", nil))
	body := rec.Body.String()
	assertNoUUIDInputs(t, body)
	assertHasTextarea(t, body, "question")
	// The counterparty's agent is pre-selected — the combobox's hidden input
	// (#329) carries the preselect instead of an <option selected>.
	if !strings.Contains(body, `name="agent_id" value="ag-kai"`) {
		t.Errorf("question form should pre-select the counterparty's agent: %s", body)
	}
}

// ---- task create → POST /v1/tickets -----------------------------------------

func TestStartCreateTask_postsTicketAndRedirects(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/projects/reno", http.StatusOK,
		`{"project":{"project_id":"pid-1","slug":"reno"}}`)
	gw := newFake().on(http.MethodPost, "/v1/tickets", http.StatusOK, `{"ticket_id":"t-9"}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	form := "title=Call+caterer&body=ASAP&assignee=agent:ag-1&project=reno"
	s.handleStartCreate(rec, ctxReq(http.MethodPost, "/start/task", form, map[string]string{"kind": "task"}))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/collab/task/t-9" {
		t.Errorf("Location = %q, want /collab/task/t-9", loc)
	}
	call := gw.lastTo(http.MethodPost, "/v1/tickets")
	if call == nil {
		t.Fatal("no POST /v1/tickets")
	}
	var p map[string]any
	_ = json.Unmarshal(call.body, &p)
	if p["title"] != "Call caterer" || p["body"] != "ASAP" {
		t.Errorf("ticket payload wrong: %v", p)
	}
	if p["assignee_agent"] != "ag-1" {
		t.Errorf("assignee should decode to assignee_agent=ag-1: %v", p)
	}
	if p["project_id"] != "pid-1" {
		t.Errorf("project slug should resolve to project_id=pid-1: %v", p)
	}
	if call.id.Bearer != "test.jwt.token" {
		t.Errorf("bearer not forwarded")
	}
}

func TestStartCreateTask_partnerAssignee(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/tickets", http.StatusOK, `{"ticket_id":"t-1"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleStartCreate(rec, ctxReq(http.MethodPost, "/start/task",
		"title=Do+it&assignee=partner:p-priya", map[string]string{"kind": "task"}))
	call := gw.lastTo(http.MethodPost, "/v1/tickets")
	var p map[string]any
	_ = json.Unmarshal(call.body, &p)
	if p["assignee_partner"] != "p-priya" {
		t.Errorf("partner assignee wrong: %v", p)
	}
	if _, has := p["assignee_agent"]; has {
		t.Errorf("at most one assignee — agent must be absent: %v", p)
	}
}

func TestStartCreateTask_missingTitle(t *testing.T) {
	s := newTestServer(t, newFake(), newFake(), nil)
	rec := httptest.NewRecorder()
	s.handleStartCreate(rec, ctxReq(http.MethodPost, "/start/task", "title=", map[string]string{"kind": "task"}))
	if rec.Code != http.StatusOK { // re-renders the form with an error, not a 4xx
		t.Fatalf("code = %d, want 200 re-render", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "needs a title") {
		t.Errorf("expected inline error")
	}
}

// ---- project create derives the slug → POST /v1/projects --------------------

func TestStartCreateProject_derivesSlug(t *testing.T) {
	reg := newFake().on(http.MethodPost, "/v1/projects", http.StatusOK, `{}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleStartCreate(rec, ctxReq(http.MethodPost, "/start/project",
		"display_name=Riverside+Renovation%21&description=big+job", map[string]string{"kind": "project"}))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/collab/project/riverside-renovation" {
		t.Errorf("Location = %q, want /collab/project/riverside-renovation", loc)
	}
	call := reg.lastTo(http.MethodPost, "/v1/projects")
	var p map[string]any
	_ = json.Unmarshal(call.body, &p)
	if p["slug"] != "riverside-renovation" {
		t.Errorf("derived slug = %v, want riverside-renovation", p["slug"])
	}
	if p["display_name"] != "Riverside Renovation!" {
		t.Errorf("display_name = %v", p["display_name"])
	}
}

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Riverside Renovation": "riverside-renovation",
		"  Hello,  World!  ":   "hello-world",
		"A/B  C":               "a-b-c",
		"!!!":                  "",
		"Already-Slug":         "already-slug",
	}
	for in, want := range cases {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

// ---- question / review / consultancy / discussion create --------------------

func TestStartCreateQuestion(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/interactions", http.StatusOK, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleStartCreate(rec, ctxReq(http.MethodPost, "/start/question",
		"agent_id=ag-1&question=leak%3F", map[string]string{"kind": "question"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d", rec.Code)
	}
	call := gw.lastTo(http.MethodPost, "/v1/interactions")
	var p map[string]any
	_ = json.Unmarshal(call.body, &p)
	if p["engagement_level"] != "question" || p["agent_id"] != "ag-1" {
		t.Errorf("question interact wrong: %v", p)
	}
}

func TestStartCreateReview_redirectsToCollab(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/interactions", http.StatusOK, `{"thread_id":"r-7"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleStartCreate(rec, ctxReq(http.MethodPost, "/start/review",
		"agent_id=ag-1&topic=Timeline&text=please", map[string]string{"kind": "review"}))
	if loc := rec.Header().Get("Location"); loc != "/collab/review/r-7" {
		t.Errorf("Location = %q, want /collab/review/r-7", loc)
	}
	call := gw.lastTo(http.MethodPost, "/v1/interactions")
	var p map[string]any
	_ = json.Unmarshal(call.body, &p)
	if p["engagement_level"] != "review" {
		t.Errorf("review interact wrong: %v", p)
	}
}

func TestStartCreateConsultancy(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/interactions", http.StatusOK, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	form := "agent_id=ag-1&client_partner=p-acme&topic=Q3&scope=advise&compensation_amount=500&compensation_currency=GBP"
	s.handleStartCreate(rec, ctxReq(http.MethodPost, "/start/consultancy", form, map[string]string{"kind": "consultancy"}))
	call := gw.lastTo(http.MethodPost, "/v1/interactions")
	var p map[string]any
	_ = json.Unmarshal(call.body, &p)
	if p["engagement_level"] != "consultancy" {
		t.Fatalf("consultancy interact wrong: %v", p)
	}
	pay, _ := p["payload"].(map[string]any)
	if pay["client_partner"] != "p-acme" || pay["scope"] != "advise" || pay["compensation_amount"] != "500" {
		t.Errorf("consultancy payload wrong: %v", pay)
	}
}

func TestStartCreateDiscussion_redirectsToCollab(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/forums/f-1/discussions", http.StatusOK, `{"discussion_id":"d-3"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleStartCreate(rec, ctxReq(http.MethodPost, "/start/discussion",
		"forum_id=f-1&topic=Catering&text=ideas", map[string]string{"kind": "discussion"}))
	if loc := rec.Header().Get("Location"); loc != "/collab/discussion/d-3" {
		t.Errorf("Location = %q, want /collab/discussion/d-3", loc)
	}
}

func TestHandleStartCreate_unknownKind(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.handleStartCreate(rec, ctxReq(http.MethodPost, "/start/bogus", "", map[string]string{"kind": "bogus"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400", rec.Code)
	}
}

// ---- reply dispatch by id prefix --------------------------------------------

func TestCollabReply_ticketComment(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/tickets/t1/comments", http.StatusOK, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleCollabReply(rec, ctxReq(http.MethodPost, "/collab/task/t1/reply", "text=hi", map[string]string{"kind": "task", "id": "t1"}))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/collab/task/t1" {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	if gw.lastTo(http.MethodPost, "/v1/tickets/t1/comments") == nil {
		t.Errorf("expected POST /v1/tickets/t1/comments")
	}
}

func TestCollabReply_discussionMessage(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/discussions/d1/messages", http.StatusOK, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleCollabReply(rec, ctxReq(http.MethodPost, "/collab/discussion/d1/reply", "text=hi", map[string]string{"kind": "discussion", "id": "d1"}))
	if gw.lastTo(http.MethodPost, "/v1/discussions/d1/messages") == nil {
		t.Errorf("expected POST /v1/discussions/d1/messages")
	}
}

func TestCollabReply_reviewTurnUsesThreadAgent(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodGet, "/v1/reviews/r1", http.StatusOK, `{"agent_id":"ag-9"}`)
	gw.on(http.MethodPost, "/v1/interactions", http.StatusOK, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleCollabReply(rec, ctxReq(http.MethodPost, "/collab/review/r1/reply", "text=looks+good", map[string]string{"kind": "review", "id": "r1"}))
	call := gw.lastTo(http.MethodPost, "/v1/interactions")
	if call == nil {
		t.Fatal("expected POST /v1/interactions")
	}
	var p map[string]any
	_ = json.Unmarshal(call.body, &p)
	if p["agent_id"] != "ag-9" || p["engagement_level"] != "review" {
		t.Errorf("review reply wrong: %v", p)
	}
	pay, _ := p["payload"].(map[string]any)
	if pay["thread_id"] != "r1" || pay["text"] != "looks good" {
		t.Errorf("review reply payload wrong: %v", pay)
	}
}

func TestCollabReply_consultancyTurnUsesEngagementAgent(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodGet, "/v1/consultancies/c1", http.StatusOK, `{"agent_id":"ag-5"}`)
	gw.on(http.MethodPost, "/v1/interactions", http.StatusOK, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleCollabReply(rec, ctxReq(http.MethodPost, "/collab/consultancy/c1/reply", "text=ok", map[string]string{"kind": "consultancy", "id": "c1"}))
	call := gw.lastTo(http.MethodPost, "/v1/interactions")
	var p map[string]any
	_ = json.Unmarshal(call.body, &p)
	pay, _ := p["payload"].(map[string]any)
	if p["agent_id"] != "ag-5" || pay["engagement_id"] != "c1" {
		t.Errorf("consultancy reply wrong: %v", p)
	}
}

func TestCollabReply_emptyTextNoCall(t *testing.T) {
	gw := newFake()
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleCollabReply(rec, ctxReq(http.MethodPost, "/collab/task/t1/reply", "text=", map[string]string{"kind": "task", "id": "t1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d", rec.Code)
	}
	if gw.lastTo(http.MethodPost, "/v1/tickets/t1/comments") != nil {
		t.Errorf("empty reply must not post")
	}
}

// ---- action dispatch (status / promote / close / resolve / accept) ----------

func TestCollabAction_taskStatusPatch(t *testing.T) {
	gw := newFake().on(http.MethodPatch, "/v1/tickets/t1", http.StatusOK, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleCollabAction(rec, ctxReq(http.MethodPost, "/collab/task/t1/action",
		"action=status&status=in_progress", map[string]string{"kind": "task", "id": "t1"}))
	call := gw.lastTo(http.MethodPatch, "/v1/tickets/t1")
	if call == nil {
		t.Fatal("expected PATCH /v1/tickets/t1")
	}
	var p map[string]any
	_ = json.Unmarshal(call.body, &p)
	if p["status"] != "in_progress" {
		t.Errorf("status payload wrong: %v", p)
	}
}

func TestCollabAction_taskStatusRejectsBadValue(t *testing.T) {
	gw := newFake()
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleCollabAction(rec, ctxReq(http.MethodPost, "/collab/task/t1/action",
		"action=status&status=bogus", map[string]string{"kind": "task", "id": "t1"}))
	if gw.lastTo(http.MethodPatch, "/v1/tickets/t1") != nil {
		t.Errorf("a bad status must not PATCH")
	}
}

func TestCollabAction_taskPromoteAndClose(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodPost, "/v1/tickets/t1/promote", http.StatusOK, `{}`)
	gw.on(http.MethodPost, "/v1/tickets/t1/close", http.StatusOK, `{}`)
	s := newTestServer(t, nil, gw, nil)

	rec := httptest.NewRecorder()
	s.handleCollabAction(rec, ctxReq(http.MethodPost, "/collab/task/t1/action", "action=promote", map[string]string{"kind": "task", "id": "t1"}))
	if gw.lastTo(http.MethodPost, "/v1/tickets/t1/promote") == nil {
		t.Errorf("expected promote call")
	}

	rec2 := httptest.NewRecorder()
	s.handleCollabAction(rec2, ctxReq(http.MethodPost, "/collab/task/t1/action", "action=close&resolution=done", map[string]string{"kind": "task", "id": "t1"}))
	if gw.lastTo(http.MethodPost, "/v1/tickets/t1/close") == nil {
		t.Errorf("expected close call")
	}
}

func TestCollabAction_reviewResolve(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/reviews/r1/resolve", http.StatusOK, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleCollabAction(rec, ctxReq(http.MethodPost, "/collab/review/r1/action", "action=resolve", map[string]string{"kind": "review", "id": "r1"}))
	if gw.lastTo(http.MethodPost, "/v1/reviews/r1/resolve") == nil {
		t.Errorf("expected resolve call")
	}
}

func TestCollabAction_consultancyAcceptDeclineResolve(t *testing.T) {
	for _, action := range []string{"accept", "decline", "resolve"} {
		gw := newFake().on(http.MethodPost, "/v1/consultancies/c1/"+action, http.StatusOK, `{}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleCollabAction(rec, ctxReq(http.MethodPost, "/collab/consultancy/c1/action", "action="+action, map[string]string{"kind": "consultancy", "id": "c1"}))
		if gw.lastTo(http.MethodPost, "/v1/consultancies/c1/"+action) == nil {
			t.Errorf("expected consultancy %s call", action)
		}
	}
}

// ---- collab detail render exposes the working reply box + dials --------------

func TestHandleCollabDetail_ticketHasWorkingReplyAndStatusDial(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/tickets/t1", http.StatusOK,
		`{"title":"Call the caterer","status":"todo","lifecycle":"draft","created_by_username":"kai"}`)
	gw.on(http.MethodGet, "/v1/tickets/t1/bindings", http.StatusOK, `{"bindings":[]}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleCollabDetail(rec, ctxReq(http.MethodGet, "/collab/task/t1", "", map[string]string{"kind": "task", "id": "t1"}))
	body := rec.Body.String()
	for _, want := range []string{
		`action="/collab/task/t1/reply"`,  // working reply form (readable URL)
		`id="collab-reply" name="text"`,   // rich-text reply (ADR-0073)
		`action="/collab/task/t1/action"`, // working dials
		`name="status"`,                   // status dial
		`value="promote"`,                 // promote (draft)
		`value="close"`,                   // close
	} {
		if !strings.Contains(body, want) {
			t.Errorf("collab detail missing %q", want)
		}
	}
}

// ---- shared global-rule assertions ------------------------------------------

// assertNoUUIDInputs fails if the rendered form contains a text input whose
// placeholder or name hints at a UUID — the ADR-0073 rule that the UI never asks
// for a raw id. We assert there are no <input type="text"> elements bound directly
// to id-like field names; people/agents/projects/forums are <select>s, or (#329)
// a Basecoat combobox whose visible <input> carries no name — the id rides a
// same-named <input type="hidden"> instead.
func assertNoUUIDInputs(t *testing.T, body string) {
	t.Helper()
	lower := strings.ToLower(body)
	if strings.Contains(lower, "uuid") {
		t.Errorf("form mentions UUID — the UI must never expose raw ids")
	}
	// No free-text inputs for the id-bearing pickers.
	for _, bad := range []string{`<input type="text" id="assignee"`, `<input type="text" name="assignee"`,
		`<input type="text" name="agent_id"`, `<input type="text" name="client_partner"`,
		`<input type="text" name="forum_id"`, `<input type="text" name="project"`,
		`<input type="text" name="project_id"`} {
		if strings.Contains(body, bad) {
			t.Errorf("id picker must be a <select>, found text input: %q", bad)
		}
	}
}

// assertHasTextarea fails if the named field isn't a rich-text <textarea>
// (ADR-0073: every body/scope/description is a multi-line <textarea data-rich>
// upgraded to a markdown editor by the global initializer in base.html).
func assertHasTextarea(t *testing.T, body, name string) {
	t.Helper()
	if !strings.Contains(body, `data-rich id="`+name+`"`) &&
		!strings.Contains(body, `data-rich name="`+name+`"`) {
		t.Errorf("%q must be a <textarea data-rich>", name)
	}
}
