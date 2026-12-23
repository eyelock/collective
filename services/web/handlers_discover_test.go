package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandleDiscover_categorizesAndHidesInternal(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK, `[
		{"agent_id":"j0000001","name":"tell-me-a-joke","owner_username":"kai","description":"jokes"},
		{"agent_id":"c0000004","name":"concierge","owner_scope":"collective"},
		{"agent_id":"o0000003","name":"onboarding-guide","owner_scope":"collective"},
		{"agent_id":"b0000005","name":"agent-builder","owner_scope":"collective","description":"build agents"},
		{"agent_id":"aaaa1111","name":"florist","owner_username":"dev","description":"flowers"}
	]`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleDiscover(rec, ctxReq(http.MethodGet, "/discover", "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "tell-me-a-joke") {
		t.Error("founding agent should be featured")
	}
	if !strings.Contains(body, "florist") {
		t.Error("a published agent should be listed")
	}
	// onboarding-guide hides by name+scope (concierge also hides, but the base
	// layout's drawer renders the word "concierge" regardless, so it is not a
	// reliable absence probe). agent-builder stays browsable — members open
	// reviews with it directly.
	if strings.Contains(body, "onboarding-guide") {
		t.Error("internal onboarding-guide must be hidden from Discover")
	}
	if !strings.Contains(body, "agent-builder") {
		t.Error("agent-builder should stay browsable in Discover")
	}
}

// The collective capability gaps fold into Discover as "Opportunities to fill":
// shared, ranked, actionable, with the raw demand_signals dimensions relabelled
// to plain language — no raw field names in the UI.
func TestHandleDiscover_opportunitiesToFill(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
	gw := newFake().on(http.MethodGet, "/v1/demand/report", http.StatusOK,
		`{"gaps":[{"sample_query":"draft a lease","total":12,"probe_all_declined":5,"discover_empty":7,"last_seen":"2026-05-30"}]}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleDiscover(rec, ctxReq(http.MethodGet, "/discover", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	// The section, the demand, the frequency, and both actions render.
	for _, want := range []string{
		"Opportunities to fill",
		"draft a lease", // the demand
		"Asked 12",      // how often
		`href="/workspace/agents/new"`, "Build an agent",
		`href="/start"`, "Start something",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("opportunities section missing %q", want)
		}
	}
	// Raw demand_signals field names must never reach the UI.
	for _, raw := range []string{"probe_all_declined", "discover_empty", "sample_query"} {
		if strings.Contains(body, raw) {
			t.Errorf("raw field name %q leaked into Discover", raw)
		}
	}
}

// P1c part 2: test fixtures (agent names ending "-e2e") are hidden from the
// browse list, while real agents and the founding/featured ones remain.
func TestHandleDiscover_hidesE2EFixtures(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK, `[
		{"agent_id":"j0000001","name":"tell-me-a-joke","owner_username":"kai","description":"jokes"},
		{"agent_id":"aaaa1111","name":"florist","owner_username":"dev","description":"flowers"},
		{"agent_id":"bbbb2222","name":"reviewer-e2e","owner_username":"dev","description":"fixture"}
	]`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleDiscover(rec, ctxReq(http.MethodGet, "/discover", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "reviewer-e2e") {
		t.Error("agents with the -e2e suffix must be hidden from Discover")
	}
	if !strings.Contains(body, "florist") {
		t.Error("a real published agent must still be listed")
	}
	if !strings.Contains(body, "tell-me-a-joke") {
		t.Error("the founding agent must still be featured")
	}
}

// P1c part 1: gatherGaps curates the demand report — dedups by normalised phrase,
// drops gaps already served by a browsable agent, and caps the list at 6.
func TestGatherGaps_dedupsDropsServedAndCaps(t *testing.T) {
	// The report has: a served gap (matches the tell-me-a-joke agent), a
	// duplicate pair ("Draft a Lease" vs "draft a lease"), and 7 more uniques to
	// prove the cap. The drop-served + dedup should leave the 7 uniques, capped
	// to 6.
	gw := newFake().on(http.MethodGet, "/v1/demand/report", http.StatusOK, `{"gaps":[
		{"sample_query":"tell me a joke","total":99},
		{"sample_query":"Draft a Lease","total":12},
		{"sample_query":"draft   a lease","total":3},
		{"sample_query":"summarise a PDF","total":8},
		{"sample_query":"book a flight","total":7},
		{"sample_query":"plan a trip","total":6},
		{"sample_query":"write a poem","total":5},
		{"sample_query":"translate text","total":4},
		{"sample_query":"track expenses","total":3}
	]}`)
	s := newTestServer(t, nil, gw, nil)

	// Browsable agents: the joke agent (slug form) plus an unrelated one.
	browsable := []discoverCard{
		{Name: "tell-me-a-joke", Description: "jokes"},
		{Name: "florist", Description: "arranges flowers"},
	}

	opps, note := s.gatherGaps(httptest.NewRequest(http.MethodGet, "/discover", nil), testSession(), browsable)
	if note != "" {
		t.Fatalf("unexpected note: %q", note)
	}

	// Drop-served: the joke gap is gone.
	for _, o := range opps {
		if normPhrase(o.SampleQuery) == "tell me a joke" {
			t.Errorf("a gap served by an existing agent must be dropped")
		}
	}
	// Cap at 6.
	if len(opps) != 6 {
		t.Fatalf("expected the list capped at 6, got %d: %v", len(opps), opps)
	}
	// Dedup: only one "draft a lease" survives.
	leaseCount := 0
	for _, o := range opps {
		if normPhrase(o.SampleQuery) == "draft a lease" {
			leaseCount++
		}
	}
	if leaseCount != 1 {
		t.Errorf("expected exactly one 'draft a lease' opportunity, got %d", leaseCount)
	}
	// Ordering preserved: the first surviving gap is "draft a lease" (the served
	// joke gap led the report and was dropped).
	if len(opps) > 0 && normPhrase(opps[0].SampleQuery) != "draft a lease" {
		t.Errorf("ordering should be preserved; first opp = %q", opps[0].SampleQuery)
	}
}

// A gap is dropped when an agent's DESCRIPTION (not just its name) loosely
// matches it, in either containment direction.
func TestGatherGaps_dropsWhenDescriptionMatches(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/demand/report", http.StatusOK, `{"gaps":[
		{"sample_query":"lease","total":12},
		{"sample_query":"book a flight","total":7}
	]}`)
	s := newTestServer(t, nil, gw, nil)
	browsable := []discoverCard{
		{Name: "legal-helper", Description: "Draft a lease agreement"},
	}
	opps, _ := s.gatherGaps(httptest.NewRequest(http.MethodGet, "/discover", nil), testSession(), browsable)

	for _, o := range opps {
		if normPhrase(o.SampleQuery) == "lease" {
			t.Errorf("gap 'lease' should drop — the agent description contains it")
		}
	}
	if len(opps) != 1 || normPhrase(opps[0].SampleQuery) != "book a flight" {
		t.Fatalf("expected only 'book a flight' to survive, got %v", opps)
	}
}

// /gaps is retired: the collective capability gaps now render as Discover's
// "Opportunities to fill" section. The old URL redirects there.
func TestHandleGapsRedirect(t *testing.T) {
	s := &server{}
	rec := httptest.NewRecorder()
	s.handleGapsRedirect(rec, httptest.NewRequest(http.MethodGet, "/gaps", nil))
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("code = %d, want 301", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/discover#opportunities" {
		t.Fatalf("Location = %q, want /discover#opportunities", loc)
	}
}

func TestHandleConciergeTarget_pointsDrawerAndBrokersToAgent(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	sess := testSession()

	// "Ask this agent" targets a specific agent.
	rec := httptest.NewRecorder()
	s.handleConciergeTarget(rec, ctxReqSession(http.MethodPost, "/concierge/target", "agent_id=aaaa1111&name=florist", sess))
	if sess.ConciergeTarget != "aaaa1111" || sess.ConciergeTargetName != "florist" {
		t.Fatalf("target not set: %+v", sess)
	}
	if !strings.Contains(rec.Body.String(), "florist") {
		t.Error("drawer should show the target banner")
	}

	// A subsequent ask brokers to the targeted agent, not the concierge mask.
	con := newFake().on(http.MethodPost, "/v1/concierge/broker", http.StatusOK, `{"result":{"reply":"flash it"}}`)
	s.concierge = con
	rec2 := httptest.NewRecorder()
	s.handleConciergeAsk(rec2, ctxReqSession(http.MethodPost, "/concierge/ask", "question=arrange my flowers", sess))
	last := con.lastTo(http.MethodPost, "/v1/concierge/broker")
	if last == nil || !strings.Contains(string(last.body), `"agent_id":"aaaa1111"`) {
		t.Errorf("ask should broker to the targeted agent: %v", last)
	}

	// Empty agent_id returns to the front door.
	rec3 := httptest.NewRecorder()
	s.handleConciergeTarget(rec3, ctxReqSession(http.MethodPost, "/concierge/target", "agent_id=&name=", sess))
	if sess.ConciergeTarget != "" {
		t.Error("empty agent_id should clear the target (back to the mask)")
	}
}
