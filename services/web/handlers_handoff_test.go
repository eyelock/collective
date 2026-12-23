package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ADR-0074 slices 2–3 — the deepen-in-place lens on the web side: the asker-only
// handoff action, the review/consultancy lineage, and the rule that the
// rendered surfaces never leak a raw UUID (the standing repo rule).

const (
	hAskID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	hRevID = "33333333-3333-3333-3333-333333333333"
	hConID = "44444444-4444-4444-4444-444444444444"
	hAgent = "10000000-0000-0000-0000-000000000001"
	hOther = "00000000-0000-0000-0000-000000000099"
)

// askInteractionBody is the /v1/interactions/{id} body for an ask where the test
// session (alice = tPartner) is the ASKER and `priya` (hOther) is the owner.
func askInteractionBody() string {
	return `{
		"id":"` + hAskID + `","asker_partner":"` + tPartner + `","asker_username":"alice",
		"owner_partner":"` + hOther + `","owner_username":"priya","agent_id":"` + hAgent + `",
		"agent_name":"tomatoes","question":"Why tomatoes?","answer":"Try water.","status":"ok",
		"occurred_at":"2026-06-01T00:00:00Z"
	}`
}

func handoffFakes(t *testing.T) (*fakeCaller, *fakeCaller) {
	t.Helper()
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/agents/"+hAgent+"/safeguards", http.StatusOK, `{}`)
	return reg, gw
}

// --- ask handoff action visibility (asker-only; hidden once continued) -------

func TestAskDetail_handoffVisibleToAskerOnly(t *testing.T) {
	reg, gw := handoffFakes(t)
	gw.on(http.MethodGet, "/v1/interactions/"+hAskID, http.StatusOK, askInteractionBody())
	// No transitions yet → the action shows.
	gw.on(http.MethodGet, "/v1/collab/ask/"+hAskID+"/transitions", http.StatusOK, `{"transitions":[]}`)

	s := newTestServer(t, reg, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/collab/ask/"+hAskID, "", nil).Context(), testSession(), "ask:"+hAskID)
	if !d.HasHandoff() {
		t.Fatalf("the asker should see the handoff action")
	}
	if d.Handoff.With != "priya" {
		t.Errorf("handoff counterparty = %q, want 'priya' (by name, not a UUID)", d.Handoff.With)
	}
	if d.Handoff.Owner {
		t.Errorf("the asker's handoff must not carry the owner step-in framing")
	}
	if d.HasProvenance() {
		t.Errorf("no transition yet — there should be no forward provenance link")
	}

	// Render: the form posts to the handoff route; no UUID leaks.
	rec := httptest.NewRecorder()
	s.render(rec, "collab.html", CollabDetailPage{basePage: basePage{Title: d.Title, Me: testSession(), Section: "home"}, Detail: d})
	body := rec.Body.String()
	if !strings.Contains(body, "/collab/ask/"+hAskID+"/handoff") {
		t.Errorf("handoff form action missing from rendered page")
	}
	if !strings.Contains(body, "Continue this with priya") {
		t.Errorf("handoff button label missing 'Continue this with priya'")
	}
}

func TestAskDetail_ownerSeesStepIn(t *testing.T) {
	reg, gw := handoffFakes(t)
	// Same ask, but the session partner is the OWNER (alice); sam asked her agent.
	gw.on(http.MethodGet, "/v1/interactions/"+hAskID, http.StatusOK, `{
		"id":"`+hAskID+`","asker_partner":"`+hOther+`","asker_username":"sam",
		"owner_partner":"`+tPartner+`","owner_username":"alice","agent_id":"`+hAgent+`",
		"agent_name":"tomatoes","question":"Why tomatoes?","answer":"Try water.","status":"ok",
		"occurred_at":"2026-06-01T00:00:00Z"
	}`)
	gw.on(http.MethodGet, "/v1/collab/ask/"+hAskID+"/transitions", http.StatusOK, `{"transitions":[]}`)

	s := newTestServer(t, reg, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/collab/ask/"+hAskID, "", nil).Context(), testSession(), "ask:"+hAskID)
	if !d.HasHandoff() {
		t.Fatalf("the owner should see the step-in action (ADR-0074 owner step-in)")
	}
	if !d.Handoff.Owner {
		t.Errorf("the owner's handoff must carry the step-in framing")
	}
	if d.Handoff.With != "sam" {
		t.Errorf("step-in counterparty = %q, want 'sam' (the asker, by name)", d.Handoff.With)
	}

	// Render: step-in copy, posting to the same handoff route.
	rec := httptest.NewRecorder()
	s.render(rec, "collab.html", CollabDetailPage{basePage: basePage{Title: d.Title, Me: testSession(), Section: "home"}, Detail: d})
	body := rec.Body.String()
	if !strings.Contains(body, "/collab/ask/"+hAskID+"/handoff") {
		t.Errorf("step-in form action missing from rendered page")
	}
	if !strings.Contains(body, "Want to follow up personally?") {
		t.Errorf("owner step-in copy missing from rendered page")
	}
}

func TestAskDetail_continuedShowsForwardLink(t *testing.T) {
	reg, gw := handoffFakes(t)
	gw.on(http.MethodGet, "/v1/interactions/"+hAskID, http.StatusOK, askInteractionBody())
	// A handler-transition out of this ask exists → the action is replaced by a
	// forward link to the review.
	gw.on(http.MethodGet, "/v1/collab/ask/"+hAskID+"/transitions", http.StatusOK, `{"transitions":[
		{"from_kind":"ask","from_id":"`+hAskID+`","to_kind":"review","to_id":"`+hRevID+`",
		 "dial":"handler","from_value":"agent","to_value":"human"}
	]}`)

	s := newTestServer(t, reg, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/collab/ask/"+hAskID, "", nil).Context(), testSession(), "ask:"+hAskID)
	if d.HasHandoff() {
		t.Errorf("once continued, the handoff action must be gone (dial already turned)")
	}
	if !d.HasProvenance() {
		t.Fatalf("a continued ask should carry the forward link")
	}
	if d.Provenance.Href != "/collab/review/"+hRevID {
		t.Errorf("forward link href = %q, want the review", d.Provenance.Href)
	}
	if !strings.Contains(d.Provenance.Label, "Continued with priya") {
		t.Errorf("forward label = %q, want 'Continued with priya'", d.Provenance.Label)
	}
}

// --- the handoff POST opens a source-linked review --------------------------

func TestHandleAskHandoff_opensSourcedReview(t *testing.T) {
	reg, gw := handoffFakes(t)
	gw.on(http.MethodGet, "/v1/interactions/"+hAskID, http.StatusOK, askInteractionBody())
	gw.on(http.MethodPost, "/v1/interactions", http.StatusOK, `{"thread_id":"`+hRevID+`","turn_id":"t1"}`)

	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/collab/ask/"+hAskID+"/handoff", "message=I'm not sure about this", map[string]string{"id": hAskID})
	s.handleAskHandoff(rec, r)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 redirect", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/collab/review/"+hRevID {
		t.Errorf("redirect = %q, want the new review", loc)
	}
	// The /v1/interactions body must carry the review engagement + ask source pair +
	// a pre-seeded opening turn quoting the Q→A.
	call := gw.lastTo(http.MethodPost, "/v1/interactions")
	if call == nil {
		t.Fatal("no /v1/interactions call recorded")
	}
	bodyStr := string(call.body)
	for _, want := range []string{`"engagement_level":"review"`, `"source_kind":"ask"`, `"source_id":"` + hAskID + `"`, "Why tomatoes?", "tomatoes's answer: Try water.", "I'm not sure about this"} {
		if !strings.Contains(bodyStr, want) {
			t.Errorf("interact body missing %q; got %s", want, bodyStr)
		}
	}
}

// --- opening-turn composition (pure) ----------------------------------------

func TestHandoffOpeningTurn(t *testing.T) {
	got := handoffOpeningTurn("Why tomatoes?", "Try water.", "tomatoes", "Still unsure")
	for _, want := range []string{"> Why tomatoes?", "> tomatoes's answer: Try water.", "Still unsure"} {
		if !strings.Contains(got, want) {
			t.Errorf("opening turn missing %q; got %q", want, got)
		}
	}
	// Never empty even with no message and no exchange.
	if handoffOpeningTurn("", "", "", "") == "" {
		t.Errorf("opening turn must never be empty (gateway requires non-empty text)")
	}
}

// --- review detail: provenance + graduate action + forward ------------------

func reviewBody() string {
	return `{
		"thread_id":"` + hRevID + `","topic":"Tomato follow-up","status":"open",
		"asker_username":"alice","target_username":"priya","agent_id":"` + hAgent + `",
		"asker_partner":"` + tPartner + `","target_partner":"` + hOther + `","turns":[]
	}`
}

func TestReviewDetail_provenanceAndGraduate(t *testing.T) {
	reg, gw := handoffFakes(t)
	gw.on(http.MethodGet, "/v1/reviews/"+hRevID, http.StatusOK, reviewBody())
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	// Incoming handler edge (from an ask) but no outgoing depth edge yet.
	gw.on(http.MethodGet, "/v1/collab/review/"+hRevID+"/transitions", http.StatusOK, `{"transitions":[
		{"from_kind":"ask","from_id":"`+hAskID+`","to_kind":"review","to_id":"`+hRevID+`",
		 "dial":"handler","from_value":"agent","to_value":"human"}
	]}`)

	s := newTestServer(t, reg, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/collab/review/"+hRevID, "", nil).Context(), testSession(), "rev:"+hRevID)
	if !d.HasProvenance() {
		t.Fatalf("a review sourced from an ask should carry provenance")
	}
	if d.Provenance.Href != "/collab/ask/"+hAskID {
		t.Errorf("provenance href = %q, want the ask", d.Provenance.Href)
	}
	if !d.HasGraduate() {
		t.Fatalf("a not-yet-graduated review should offer the consultancy proposal")
	}
	// The graduate link pre-fills the propose flow with the source linkage.
	for _, want := range []string{"kind=consultancy", "source_kind=review", "source_id=" + hRevID, "agent=" + hAgent} {
		if !strings.Contains(d.Graduate.Href, want) {
			t.Errorf("graduate href missing %q; got %s", want, d.Graduate.Href)
		}
	}
	if d.HasForward() {
		t.Errorf("a review that hasn't graduated has no forward link")
	}
}

func TestReviewDetail_graduatedShowsForward(t *testing.T) {
	reg, gw := handoffFakes(t)
	gw.on(http.MethodGet, "/v1/reviews/"+hRevID, http.StatusOK, reviewBody())
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	// Outgoing depth edge → graduated.
	gw.on(http.MethodGet, "/v1/collab/review/"+hRevID+"/transitions", http.StatusOK, `{"transitions":[
		{"from_kind":"review","from_id":"`+hRevID+`","to_kind":"consultancy","to_id":"`+hConID+`",
		 "dial":"depth","from_value":"free","to_value":"paid"}
	]}`)

	s := newTestServer(t, reg, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/collab/review/"+hRevID, "", nil).Context(), testSession(), "rev:"+hRevID)
	if d.HasGraduate() {
		t.Errorf("a graduated review must not offer the proposal again")
	}
	if !d.HasForward() {
		t.Fatalf("a graduated review should link forward to the consultancy")
	}
	if d.Forward.Href != "/collab/consultancy/"+hConID {
		t.Errorf("forward href = %q, want the consultancy", d.Forward.Href)
	}

	// The frozen rung: read-only so replies/tasks can't land where nobody looks.
	if !d.Superseded {
		t.Errorf("a graduated review is superseded")
	}
	if d.CanReply {
		t.Errorf("a graduated review must not accept new replies")
	}
	if d.CanAddTask() {
		t.Errorf("a graduated review must not accept new tasks")
	}
	if !strings.Contains(d.ReplyNote, "graduated to a consultancy") {
		t.Errorf("the frozen review should explain where the conversation lives; got %q", d.ReplyNote)
	}
}

// --- consultancy detail: the full lineage, no UUID leaks --------------------

func TestConsultancyDetail_lineage(t *testing.T) {
	reg, gw := handoffFakes(t)
	gw.on(http.MethodGet, "/v1/consultancies/"+hConID, http.StatusOK, `{
		"engagement_id":"`+hConID+`","topic":"Tomato advisory","status":"accepted",
		"provider_username":"priya","client_username":"alice","agent_id":"`+hAgent+`","turns":[]
	}`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	// consultancy ← review (depth)
	gw.on(http.MethodGet, "/v1/collab/consultancy/"+hConID+"/transitions", http.StatusOK, `{"transitions":[
		{"from_kind":"review","from_id":"`+hRevID+`","to_kind":"consultancy","to_id":"`+hConID+`",
		 "dial":"depth","from_value":"free","to_value":"paid"}
	]}`)
	// review ← ask (handler), so the lineage reaches all the way back.
	gw.on(http.MethodGet, "/v1/collab/review/"+hRevID+"/transitions", http.StatusOK, `{"transitions":[
		{"from_kind":"ask","from_id":"`+hAskID+`","to_kind":"review","to_id":"`+hRevID+`",
		 "dial":"handler","from_value":"agent","to_value":"human"}
	]}`)

	s := newTestServer(t, reg, gw, nil)
	d, notes := s.collabDetail(ctxReq(http.MethodGet, "/collab/consultancy/"+hConID, "", nil).Context(), testSession(), "con:"+hConID)
	if !d.HasLineage() {
		t.Fatalf("a sourced consultancy should render its lineage; notes=%v", notes)
	}
	if len(d.Lineage) != 3 {
		t.Fatalf("expected 3 lineage steps (ask→review→consultancy), got %d: %+v", len(d.Lineage), d.Lineage)
	}
	if d.Lineage[0].Href != "/collab/ask/"+hAskID || d.Lineage[1].Href != "/collab/review/"+hRevID {
		t.Errorf("lineage links wrong: %+v", d.Lineage)
	}

	// Render the page; the VISIBLE lineage text uses names, never UUIDs. (The
	// step links legitimately carry the rung ids in their href, exactly as every
	// /collab/{kind}/{id} link does — the rule is no UUID shown as text.)
	rec := httptest.NewRecorder()
	s.render(rec, "collab.html", CollabDetailPage{basePage: basePage{Title: d.Title, Me: testSession(), Section: "home"}, Detail: d})
	body := rec.Body.String()
	if !strings.Contains(body, "Continued with priya as a review") {
		t.Errorf("lineage text missing the human's name")
	}
	// The visible step TEXT must not contain a UUID.
	for _, st := range d.Lineage {
		for _, uuid := range []string{hConID, hRevID, hAskID, hAgent, hOther} {
			if strings.Contains(st.Text, uuid) {
				t.Errorf("a raw UUID (%s) leaked into a visible lineage label: %q", uuid, st.Text)
			}
		}
	}
}
