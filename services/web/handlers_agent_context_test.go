package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// agentContextFixture wires a registry whose agent list contains two SAME-NAMED
// partner-owned agents under different owners (the per-owner uniqueness that
// forced the owner-qualified URL, ADR-0098) plus one collective-scoped agent.
func agentContextFixture() *fakeCaller {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[
		{"agent_id":"ag-1","name":"site-photos","description":"Uploads event pics","owner_username":"kai","owner_scope":"partner"},
		{"agent_id":"ag-2","name":"site-photos","owner_username":"bob","owner_scope":"partner"},
		{"agent_id":"ag-3","name":"concierge","description":"Front door","owner_scope":"collective"}
	]`)
	return reg
}

// agentContextGateway stubs every collab source with a mix of rows for ag-1 and
// other agents, so the per-agent filter is observable.
func agentContextGateway() *fakeCaller {
	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{
		"questions":[
			{"id":"q1","question":"leak?","asker_username":"priya","agent_id":"ag-1","agent_name":"site-photos","status":"open","asked_at":"2026-05-10T00:00:00Z"},
			{"id":"q2","question":"other","asker_username":"priya","agent_id":"ag-2","agent_name":"site-photos","status":"open","asked_at":"2026-05-09T00:00:00Z"}
		],
		"reviews":[
			{"thread_id":"r1","topic":"Timeline","asker_username":"`+tUser+`","agent_id":"ag-1","agent_name":"site-photos","status":"open","turn_count":2,"last_activity_at":"2026-05-11T00:00:00Z"}
		],
		"consultancy":[
			{"engagement_id":"c1","topic":"Advisory","provider_username":"`+tUser+`","client_username":"priya","agent_id":"ag-1","agent_name":"site-photos","status":"proposed","compensation_amount":"500","compensation_currency":"GBP","last_activity_at":"2026-05-12T00:00:00Z"}
		]
	}`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[
		{"ticket_id":"t1","title":"Upload photos","status":"todo","created_by":"`+tPartner+`","created_by_username":"`+tUser+`","updated_at":"2026-05-13T00:00:00Z"}
	]`)
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusOK, `[
		{"id":"i1","question":"what changed?","asker_partner":"`+tPartner+`","asker_username":"`+tUser+`","owner_username":"kai","agent_id":"ag-1","agent_name":"site-photos","status":"ok","occurred_at":"2026-05-14T00:00:00Z"},
		{"id":"i2","question":"elsewhere","asker_partner":"`+tPartner+`","asker_username":"`+tUser+`","owner_username":"bob","agent_id":"ag-2","agent_name":"site-photos","status":"ok","occurred_at":"2026-05-08T00:00:00Z"}
	]`)
	return gw
}

// Resolution is exact on (owner, name): same-named agents resolve to their own
// owner's row, the reserved "collective" segment only matches collective scope,
// and any other pairing is honestly unresolved.
func TestAgentContextFor_ownerQualifiedExactMatch(t *testing.T) {
	s := newTestServer(t, agentContextFixture(), nil, nil)
	ctx := ctxReq(http.MethodGet, "/agents/kai/site-photos", "", nil).Context()

	cases := []struct {
		owner, name string
		wantID      string
	}{
		{"kai", "site-photos", "ag-1"},
		{"bob", "site-photos", "ag-2"}, // same name, different owner — disambiguated by the path
		{"collective", "concierge", "ag-3"},
		{"collective", "site-photos", ""}, // partner-owned never matches the reserved segment
		{"kai", "concierge", ""},          // a collective agent belongs to no partner
		{"kai", "ghost", ""},
	}
	for _, c := range cases {
		view, _ := s.agentContextFor(ctx, testSession(), c.owner, c.name)
		if view.AgentID != c.wantID {
			t.Errorf("agentContextFor(%s/%s) = %q, want %q", c.owner, c.name, view.AgentID, c.wantID)
		}
		if c.wantID != "" && !view.Found() {
			t.Errorf("agentContextFor(%s/%s) should report Found", c.owner, c.name)
		}
	}
}

// collabsWithAgent keeps only the rows whose agent is THIS agent (exact
// agent_id), across every source, with With pinned to the agent's name.
func TestCollabsWithAgent_filtersToThisAgent(t *testing.T) {
	s := newTestServer(t, agentContextFixture(), agentContextGateway(), nil)
	ctx := ctxReq(http.MethodGet, "/agents/kai/site-photos", "", nil).Context()

	view := AgentContextView{OwnerSegment: "kai", Name: "site-photos", AgentID: "ag-1", OwnerScope: "partner"}
	collabs, notes := s.collabsWithAgent(ctx, testSession(), view)
	if len(notes) != 0 {
		t.Fatalf("expected no degradation notes, got %v", notes)
	}

	by := map[string]Collab{}
	for _, c := range collabs {
		by[c.ID] = c
		if c.With != "site-photos" {
			t.Errorf("every collab's With should be the agent's name, got %+v", c)
		}
	}
	for _, id := range []string{"q:q1", "rev:r1", "con:c1", "tkt:t1", "ask:i1"} {
		if _, ok := by[id]; !ok {
			t.Errorf("expected collab %q kept, missing", id)
		}
	}
	for _, id := range []string{"q:q2", "ask:i2"} {
		if _, ok := by[id]; ok {
			t.Errorf("expected collab %q dropped (different agent), present", id)
		}
	}
	// I opened the review and proposed the consultancy → FromMe.
	if c := by["rev:r1"]; !c.FromMe {
		t.Errorf("review I asked should be FromMe: %+v", c)
	}
}

// The rendered page carries the identity (owner attribution linking onward with
// the same provenance), the provenance-driven back link, and the start menu
// pre-targeting this exact agent.
func TestHandleAgentContextPage_rendersIdentityAndProvenance(t *testing.T) {
	s := newTestServer(t, agentContextFixture(), agentContextGateway(), nil)

	rec := httptest.NewRecorder()
	s.handleAgentContextPage(rec, ctxReq(http.MethodGet, "/agents/kai/site-photos?from=directory", "",
		map[string]string{"owner": "kai", "name": "site-photos"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"site-photos",
		`href="/people/kai?from=directory"`, // owner attribution keeps the provenance
		`href="/directory" class="col-stream-faded">← Directory</a>`,
		"agent=ag-1",     // the start menu pre-targets THIS agent, not the owner's first
		"Ask this agent", // the direct "try it" — runs the agent live (ADR-0058)
		`hx-post="/concierge/target"`,
		`"agent_id":"ag-1"`, // …aimed at THIS exact agent, not the owner's first
		"Uploads event pics",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("agent context body missing %q", want)
		}
	}

	// The collective-scoped agent renders the collective badge, no owner link.
	rec = httptest.NewRecorder()
	s.handleAgentContextPage(rec, ctxReq(http.MethodGet, "/agents/collective/concierge", "",
		map[string]string{"owner": "collective", "name": "concierge"}))
	body = rec.Body.String()
	if !strings.Contains(body, "Collective agent") {
		t.Errorf("collective agent should wear the collective badge")
	}
	if strings.Contains(body, "agent · by") {
		t.Errorf("collective agent has no owner to attribute")
	}
}

// A collective admin viewing a partner agent that has a pending nomination sees
// the in-place review surface (ADR-0109): the page spells out the decision and
// offers Approve/Decline, so the agent page doubles as the eval workspace.
func TestHandleAgentContextPage_pendingNominationReview(t *testing.T) {
	reg := agentContextFixture()
	// Two pending nominations in the queue — the page must pick THIS agent's (ag-1),
	// skipping the other (exercises the non-matching-row skip).
	reg.on(http.MethodGet, "/v1/ownership-transfers", http.StatusOK, `[
		{"nomination_id":"an0","agent_id":"ag-9","agent_name":"other-bot","is_template":true,"nominated_by_username":"bob","rationale":"unrelated","status":"pending"},
		{"nomination_id":"an1","agent_id":"ag-1","agent_name":"site-photos","is_template":false,"nominated_by_username":"kai","rationale":"everyone should have this","status":"pending"}
	]`)
	s := newTestServer(t, reg, agentContextGateway(), nil)

	rec := httptest.NewRecorder()
	s.handleAgentContextPage(rec, ctxReq(http.MethodGet, "/agents/kai/site-photos?from=nominations", "",
		map[string]string{"owner": "kai", "name": "site-photos"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Reviewing for collective ownership",      // the spelled-out admin banner
		"everyone should have this",               // the nominator's rationale, in place
		`action="/agent-nominations/an1/approve"`, // decide here, not back on the queue
		`action="/agent-nominations/an1/decline"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("review surface missing %q", want)
		}
	}
}

// A non-admin viewing the same agent (the queue read 403s) sees no review
// affordance — the page stays a plain agent context.
func TestHandleAgentContextPage_noReviewForNonAdmin(t *testing.T) {
	reg := agentContextFixture()
	reg.on(http.MethodGet, "/v1/ownership-transfers", http.StatusForbidden, `{"reason":"denied"}`)
	s := newTestServer(t, reg, agentContextGateway(), nil)

	rec := httptest.NewRecorder()
	s.handleAgentContextPage(rec, ctxReq(http.MethodGet, "/agents/kai/site-photos", "",
		map[string]string{"owner": "kai", "name": "site-photos"}))
	if strings.Contains(rec.Body.String(), "Reviewing for collective ownership") {
		t.Error("a non-admin must not see the review surface")
	}
}

// An unknown (owner, name) pair — including a withdrawn agent, which the
// registry list omits by construction — renders the graceful unknown state
// with an honest 404 (NFR10 symmetry with /people).
func TestHandleAgentContextPage_unknownGraceful404(t *testing.T) {
	s := newTestServer(t, agentContextFixture(), agentContextGateway(), nil)

	rec := httptest.NewRecorder()
	s.handleAgentContextPage(rec, ctxReq(http.MethodGet, "/agents/kai/ghost", "",
		map[string]string{"owner": "kai", "name": "ghost"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "couldn't find") {
		t.Errorf("expected graceful unknown-agent state, got: %s", body)
	}
}
