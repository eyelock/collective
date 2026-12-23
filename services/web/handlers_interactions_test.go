package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ADR-0074 slice 1 — the identity moment. /v1/me/interactions folds agent-handled
// asks into the home stream as Collab{Kind:"ask"}, and the detail view renders
// the Q → A exchange the owner sees afterward. The counterparty is always a NAME,
// never a raw UUID (the standing repo rule).

const (
	tOwnerID  = "00000000-0000-0000-0000-000000000099" // a partner whose agent answered
	tAgentID  = "10000000-0000-0000-0000-000000000001"
	tInteract = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
)

// streamForMe folds /v1/me/interactions into an ask row. Two perspectives:
// my agent answered (I'm the owner → counterparty is the asker), and I asked
// (I'm the asker → counterparty is the agent that answered). Both BY NAME.
func TestStreamForMe_foldsAsks(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)

	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{"questions":[],"reviews":[],"consultancy":[]}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	// Two rows: one where the test session (alice, tPartner) is the OWNER, one
	// where alice is the ASKER.
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusOK, `[
		{"id":"`+tInteract+`","asker_partner":"`+tOwnerID+`","asker_username":"sam",
		 "owner_partner":"`+tPartner+`","owner_username":"alice","agent_id":"`+tAgentID+`",
		 "agent_name":"tomatoes","question":"Why do my tomatoes keep wilting in the afternoon?",
		 "answer":"Likely midday heat — water in the morning and add some shade.","status":"ok",
		 "occurred_at":"2026-06-01T00:00:00Z"},
		{"id":"22222222-2222-2222-2222-222222222222","asker_partner":"`+tPartner+`","asker_username":"alice",
		 "owner_partner":"`+tOwnerID+`","owner_username":"priya","agent_id":"`+tAgentID+`",
		 "agent_name":"tax-helper","question":"VAT threshold?","answer":"£90k from April 2024.","status":"ok",
		 "occurred_at":"2026-05-30T00:00:00Z"}
	]`)
	gw.on(http.MethodGet, "/v1/bookings", http.StatusOK, `[]`)

	s := newTestServer(t, reg, gw, nil)
	collabs, notes := s.streamForMe(ctxReq(http.MethodGet, "/home", "", nil).Context(), testSession())
	if len(notes) != 0 {
		t.Fatalf("expected no degradation notes, got %v", notes)
	}

	by := map[string]Collab{}
	for _, c := range collabs {
		by[c.ID] = c
	}

	// Owner side: my agent answered Sam → counterparty is the asker (sam), not me.
	owned := by["ask:"+tInteract]
	if owned.Kind != "ask" || owned.Depth != "ask" {
		t.Errorf("ask kind/depth wrong: %+v", owned)
	}
	if owned.FromMe {
		t.Errorf("owner side: FromMe should be false (I didn't ask): %+v", owned)
	}
	if owned.With != "sam" {
		t.Errorf("owner side: counterparty should be the asker by name (sam), got %q", owned.With)
	}
	if owned.NeedsMe {
		t.Errorf("an answered ask never NeedsMe: %+v", owned)
	}
	if !strings.HasPrefix(owned.Title, "Why do my tomatoes keep wilting") {
		t.Errorf("title should be the question: %q", owned.Title)
	}
	if !owned.HasMedium("talk") {
		t.Errorf("ask should carry talk medium: %+v", owned)
	}
	if owned.Href != "/collab/ask/"+tInteract {
		t.Errorf("href = %q, want readable /collab/ask/<id>", owned.Href)
	}

	// Asker side: I asked Priya's agent → counterparty is the agent that answered.
	asked := by["ask:22222222-2222-2222-2222-222222222222"]
	if !asked.FromMe {
		t.Errorf("asker side: FromMe should be true: %+v", asked)
	}
	if asked.With != "tax-helper" {
		t.Errorf("asker side: counterparty should be the answering agent by name, got %q", asked.With)
	}

	// No raw UUID anywhere in the projected rows (the standing rule).
	for _, c := range []Collab{owned, asked} {
		if strings.Contains(c.With, "-0000-") || strings.Contains(c.Title, tOwnerID) {
			t.Errorf("a UUID leaked into a stream row: %+v", c)
		}
	}
}

// A failing /v1/me/interactions degrades to a note, never errors the stream.
func TestStreamForMe_askSourceFailureDegrades(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{"questions":[],"reviews":[],"consultancy":[]}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusInternalServerError, `{}`)

	s := newTestServer(t, reg, gw, nil)
	collabs, notes := s.streamForMe(ctxReq(http.MethodGet, "/home", "", nil).Context(), testSession())
	if len(collabs) != 0 {
		t.Errorf("expected no rows, got %d", len(collabs))
	}
	if !strings.Contains(strings.Join(notes, " | "), "agent's answers are unavailable") {
		t.Errorf("expected an ask-source degradation note, got %v", notes)
	}
}

// askCollab synthesises a by-NAME title when the payload carried no question text
// (e.g. an agent whose request key we don't recognise) — never a raw payload or id.
func TestAskCollab_titleFallbackByName(t *testing.T) {
	res := &nameResolver{people: map[string]string{}, agents: map[string]string{}}
	in := map[string]any{
		"id":             tInteract,
		"asker_partner":  tOwnerID,
		"asker_username": "sam",
		"owner_partner":  tPartner,
		"owner_username": "alice",
		"agent_name":     "tomatoes",
		"question":       "", // no recognised question key on the payload
		"status":         "ok",
		"occurred_at":    "2026-06-01T00:00:00Z",
	}
	c := askCollab(in, tPartner, res)
	if c.Title != "sam asked tomatoes" {
		t.Errorf("fallback title = %q, want 'sam asked tomatoes'", c.Title)
	}
}

// The ask detail renders the Q → A thread, parties + agent BY NAME, and the
// FR35–37 safeguards (fetched from /v1/agents/{id}/safeguards). The rendered
// page must contain NO raw UUID.
func TestCollabDetail_ask(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/interactions/"+tInteract, http.StatusOK, `{
		"id":"`+tInteract+`","asker_partner":"`+tOwnerID+`","asker_username":"sam",
		"owner_partner":"`+tPartner+`","owner_username":"priya","agent_id":"`+tAgentID+`",
		"agent_name":"tomatoes","question":"Why tomatoes?","answer":"Try water and a break.","status":"ok",
		"occurred_at":"2026-06-01T00:00:00Z"
	}`)
	gw.on(http.MethodGet, "/v1/agents/"+tAgentID+"/safeguards", http.StatusOK, `{
		"ai_declaration":"This response is from an AI agent operated by priya, not from priya directly.",
		"guidance_disclaimer":"This is general guidance only and does not constitute professional advice.",
		"escalation_path":{"description":"Request a consultancy engagement with priya for personalised guidance."}
	}`)

	s := newTestServer(t, reg, gw, nil)
	d, notes := s.collabDetail(ctxReq(http.MethodGet, "/collab/ask/"+tInteract, "", nil).Context(), testSession(), "ask:"+tInteract)
	if len(notes) != 0 {
		t.Fatalf("expected no notes, got %v", notes)
	}
	if d.Kind != "ask" || d.Depth != "ask" {
		t.Errorf("kind/depth wrong: %+v", d)
	}
	// Parties names the AGENT that answered, not the human owner (priya never
	// personally took part) — with a "(your agent)" suffix since the viewer
	// owns "tomatoes".
	if d.Parties != "sam ⇄ tomatoes (your agent)" {
		t.Errorf("parties = %q, want 'sam ⇄ tomatoes (your agent)'", d.Parties)
	}
	if len(d.Conversation) != 2 {
		t.Fatalf("expected Q + A (2 lines), got %d: %+v", len(d.Conversation), d.Conversation)
	}
	if d.Conversation[0].Author != "sam" || d.Conversation[0].Body != "Why tomatoes?" {
		t.Errorf("question line wrong: %+v", d.Conversation[0])
	}
	if d.Conversation[1].Author != "tomatoes (agent)" || d.Conversation[1].Body != "Try water and a break." {
		t.Errorf("answer line wrong (agent by name): %+v", d.Conversation[1])
	}
	if !d.HasSafeguards() || d.Safeguards.AIDeclaration == "" {
		t.Errorf("safeguards should be parsed from /v1/agents/{id}/safeguards: %+v", d.Safeguards)
	}
	if d.CanReply {
		t.Errorf("an ask is answered by the agent — no reply box")
	}

	// Render the full page and assert no raw UUID leaks (the standing rule).
	rec := httptest.NewRecorder()
	page := CollabDetailPage{basePage: basePage{Title: d.Title, Me: testSession(), Section: "home"}, Detail: d, Notes: notes}
	s.render(rec, "collab.html", page)
	body := rec.Body.String()
	for _, want := range []string{"Why tomatoes?", "Try water and a break.", "tomatoes (agent)", "AI agent operated by priya"} {
		if !strings.Contains(body, want) {
			t.Errorf("rendered ask detail missing %q", want)
		}
	}
	// Route URLs legitimately carry the ask id (the owner step-in form posts to
	// /collab/ask/{id}/handoff); the no-UUID rule is about displayed text.
	visible := strings.ReplaceAll(body, "/collab/ask/"+tInteract+"/handoff", "")
	for _, uuid := range []string{tInteract, tOwnerID, tAgentID} {
		if strings.Contains(visible, uuid) {
			t.Errorf("a raw UUID (%s) leaked into the rendered ask detail", uuid)
		}
	}
}

// A non-party's guarded single read 404s at the gateway → the web detail shows
// the graceful "unavailable" note, never the exchange.
func TestCollabDetail_askGuarded404(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/interactions/"+tInteract, http.StatusNotFound, `{"status":"denied","reason":"interaction not found"}`)

	s := newTestServer(t, reg, gw, nil)
	d, notes := s.collabDetail(ctxReq(http.MethodGet, "/collab/ask/"+tInteract, "", nil).Context(), testSession(), "ask:"+tInteract)
	if len(notes) == 0 || !strings.Contains(strings.Join(notes, " "), "unavailable") {
		t.Errorf("expected an 'unavailable' note for a guarded 404, got %v", notes)
	}
	if len(d.Conversation) != 0 {
		t.Errorf("no exchange should render for a non-party: %+v", d.Conversation)
	}
}

// Conversation bodies are markdown by construction (agent answers; rich-text
// inputs). The detail page must RENDER them — **bold** becomes <strong>, not
// literal asterisks (the bug from the 2026-06-03 dogfood screenshot: the drawer
// rendered markdown, the collab page showed it raw).
func TestCollabDetail_rendersMarkdownBodies(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/interactions/"+tInteract, http.StatusOK, `{
		"id":"`+tInteract+`","asker_partner":"`+tOwnerID+`","asker_username":"sam",
		"owner_partner":"`+tPartner+`","owner_username":"priya","agent_id":"`+tAgentID+`",
		"agent_name":"tomatoes","question":"Why tomatoes?",
		"answer":"**Right now:**\n\n- Drink water\n- Rest","status":"ok",
		"occurred_at":"2026-06-01T00:00:00Z"
	}`)

	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	s.handleCollabDetail(rec, ctxReq(http.MethodGet, "/collab/ask/"+tInteract, "",
		map[string]string{"kind": "ask", "id": tInteract}))

	body := rec.Body.String()
	if !strings.Contains(body, "<strong>Right now:</strong>") {
		t.Errorf("markdown bold must render as <strong>, got raw text instead")
	}
	if !strings.Contains(body, "<li>Drink water</li>") {
		t.Errorf("markdown list must render as <li> items")
	}
	if strings.Contains(body, "**Right now:**") {
		t.Errorf("raw markdown asterisks must not appear in the rendered page")
	}
}
