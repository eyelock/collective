package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// contextFor (Screen 2, ADR-0073) resolves a handle to a partner, gathers their
// public agents, and keeps only the collaborations whose counterparty is that
// handle. This drives every source with a mix of matching and non-matching rows
// and asserts the filter + per-kind mapping.
func TestContextFor_resolvesAndFiltersToCounterparty(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK,
		`[
			{"partner_id":"`+tPartner+`","username":"alice","display_name":"Alice"},
			{"partner_id":"p-priya","username":"priya","display_name":"Priya Okonkwo"},
			{"partner_id":"p-bob","username":"bob","display_name":"Bob"}
		]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[
			{"partner_id":"`+tPartner+`","username":"alice","display_name":"Alice"},
			{"partner_id":"p-priya","username":"priya","display_name":"Priya Okonkwo"},
			{"partner_id":"p-bob","username":"bob","display_name":"Bob"}
		]}`)
	reg.on(http.MethodGet, "/v1/partners/priya/profile", http.StatusOK, `{"bio":"Renovation client"}`)
	// Collective-wide agents: one of Priya's, one of Bob's. Only Priya's kept.
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[
		{"agent_id":"ag-1","name":"Event Photos","description":"Uploads event pics","owner_username":"priya"},
		{"agent_id":"ag-2","name":"Other","owner_username":"bob"}
	]`)
	// Projects: one owned by Priya (kept), one by me (dropped).
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[
		{"slug":"reno","display_name":"Renovation","status":"active","created_by_partner":"p-priya","created_at":"2026-05-01T00:00:00Z"},
		{"slug":"mine","display_name":"Mine","status":"active","created_by_partner":"`+tPartner+`","created_at":"2026-05-02T00:00:00Z"}
	]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)

	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{
		"questions":[
			{"id":"q1","question":"leak?","asker_username":"priya","asker_partner":"p-priya","status":"open","asked_at":"2026-05-10T00:00:00Z"},
			{"id":"q2","question":"other","asker_username":"bob","status":"open","asked_at":"2026-05-09T00:00:00Z"}
		],
		"reviews":[
			{"thread_id":"r1","topic":"Timeline","asker_username":"priya","status":"open","turn_count":2,"last_activity_at":"2026-05-11T00:00:00Z"}
		],
		"consultancy":[
			{"engagement_id":"c1","topic":"Q3 advisory","provider_username":"alice","client_username":"priya","status":"proposed","compensation_amount":"500","compensation_currency":"GBP","last_activity_at":"2026-05-12T00:00:00Z"}
		]
	}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[
		{"discussion_id":"d1","topic":"Catering","started_by_username":"priya","status":"active","message_count":3,"last_activity_at":"2026-05-08T00:00:00Z"},
		{"discussion_id":"d2","topic":"Elsewhere","started_by_username":"bob","status":"active","message_count":1}
	]`)
	// Tickets: t1 created by Priya (kept), t2 by someone else (dropped).
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[
		{"ticket_id":"t1","title":"Confirm skip","status":"todo","created_by":"p-priya","created_by_username":"priya","updated_at":"2026-05-13T00:00:00Z"},
		{"ticket_id":"t2","title":"Unrelated","status":"todo","created_by":"p-bob","created_by_username":"bob","updated_at":"2026-05-07T00:00:00Z"}
	]`)
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusOK, `[]`)
	// Bookings: one with priya (kept — I'm the bookee), one with bob (dropped).
	gw.on(http.MethodGet, "/v1/bookings", http.StatusOK, `[
		{"booking_id":"b1","booker_partner_id":"p-priya","bookee_partner_id":"`+tPartner+`","purpose":"Kick-off sync","status":"hold","updated_at":"2026-05-06T00:00:00Z"},
		{"booking_id":"b2","booker_partner_id":"`+tPartner+`","bookee_partner_id":"p-bob","purpose":"Unrelated meet","status":"confirmed","updated_at":"2026-05-04T00:00:00Z"}
	]`)

	s := newTestServer(t, reg, gw, nil)
	view, notes := s.contextFor(ctxReq(http.MethodGet, "/people/priya", "", nil).Context(), testSession(), "priya")

	if len(notes) != 0 {
		t.Fatalf("expected no degradation notes, got %v", notes)
	}
	if !view.Found() {
		t.Fatalf("expected priya to resolve")
	}
	if view.PartnerID != "p-priya" || view.DisplayName != "Priya Okonkwo" {
		t.Errorf("resolution wrong: id=%q name=%q", view.PartnerID, view.DisplayName)
	}
	if view.Bio != "Renovation client" {
		t.Errorf("bio = %q, want Renovation client", view.Bio)
	}

	// Public agents: only Priya's "Event Photos".
	if len(view.PublicAgents) != 1 || view.PublicAgents[0]["name"] != "Event Photos" {
		t.Errorf("public agents wrong: %+v", view.PublicAgents)
	}

	by := map[string]Collab{}
	for _, c := range view.Collabs {
		by[c.ID] = c
		if c.With != "priya" {
			t.Errorf("every collab's With should be priya, got %+v", c)
		}
	}

	// Kept: q1, rev r1, con c1, disc d1, tkt t1, proj reno, booking b1. Dropped: q2, d2, t2, mine, b2.
	want := []string{"q:q1", "rev:r1", "con:c1", "disc:d1", "tkt:t1", "proj:reno", "booking:b1"}
	for _, id := range want {
		if _, ok := by[id]; !ok {
			t.Errorf("expected collab %q kept, missing", id)
		}
	}
	dropped := []string{"q:q2", "disc:d2", "tkt:t2", "proj:mine", "booking:b2"}
	for _, id := range dropped {
		if _, ok := by[id]; ok {
			t.Errorf("expected collab %q dropped (different counterparty), present", id)
		}
	}

	// Consultancy: I'm the provider → FromMe; talk+tasks+docs; summary "500 GBP".
	if c := by["con:c1"]; !c.FromMe || c.Summary != "500 GBP" || !c.HasMedium("talk") {
		t.Errorf("consultancy mapping wrong: %+v", c)
	}
	// Booking: priya is the booker, I'm the bookee → NeedsMe, not FromMe, the
	// 📅 schedule medium, and the booking's own purpose as its title.
	if c := by["booking:b1"]; c.FromMe || !c.NeedsMe || !c.HasMedium("schedule") || c.Title != "Kick-off sync" {
		t.Errorf("booking mapping wrong: %+v", c)
	}
	// Sorted most-recent first → the 05-13 task leads.
	if len(view.Collabs) == 0 || view.Collabs[0].ID != "tkt:t1" {
		t.Errorf("expected newest (tkt:t1) first, got %v", view.Collabs)
	}
}

// An unknown handle resolves to a not-found view and the handler renders the
// graceful unknown-person state at HTTP 200 (never 500).
func TestHandleContextPage_unknownPersonGraceful(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[{"partner_id":"`+tPartner+`","username":"alice"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"`+tPartner+`","username":"alice"}]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{"questions":[],"reviews":[],"consultancy":[]}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/bookings", http.StatusOK, `[]`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleContextPage(rec, ctxReq(http.MethodGet, "/people/ghost", "", map[string]string{"handle": "ghost"}))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 — unknown/unviewable person is an honest not-found", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "couldn't find") || !strings.Contains(body, "ghost") {
		t.Errorf("expected graceful unknown-person state, got: %s", body)
	}
}

// contextOwnerFrom is a closed allow-list (ADR-0098): known tokens map to their
// owner; anything else — absent, junk, or an injection attempt — degrades to
// the Directory default. The resolver's output never echoes its input.
func TestContextOwnerFrom_closedAllowList(t *testing.T) {
	cases := []struct {
		from        string
		wantSection string
		wantHref    string
	}{
		{"directory", "directory", "/directory"},
		{"network", "network", "/network"},
		{"home", "home", "/"},
		{"", "directory", "/directory"},
		{"bogus", "directory", "/directory"},
		{"javascript:alert(1)", "directory", "/directory"},
		{"https://evil.example", "directory", "/directory"},
	}
	for _, c := range cases {
		r := ctxReq(http.MethodGet, "/people/priya?from="+c.from, "", nil)
		got := contextOwnerFrom(r)
		if got.Section != c.wantSection || got.BackHref != c.wantHref {
			t.Errorf("contextOwnerFrom(%q) = {%s %s}, want {%s %s}",
				c.from, got.Section, got.BackHref, c.wantSection, c.wantHref)
		}
	}
}

// The page's sidebar section and back affordance follow the validated ?from=
// token; an untagged arrival reads as Directory-owned, and a hostile value
// never reaches the markup.
func TestHandleContextPage_provenanceDrivesSectionAndBack(t *testing.T) {
	newFixture := func() (*fakeCaller, *fakeCaller) {
		reg := newFake()
		reg.on(http.MethodGet, "/v1/members", http.StatusOK,
			`[{"partner_id":"`+tPartner+`","username":"alice"},{"partner_id":"p-priya","username":"priya","display_name":"Priya"}]`)
		reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"`+tPartner+`","username":"alice"},{"partner_id":"p-priya","username":"priya","display_name":"Priya"}]}`)
		reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
		reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)
		gw := newFake()
		gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{"questions":[],"reviews":[],"consultancy":[]}`)
		gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
		gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
		gw.on(http.MethodGet, "/v1/bookings", http.StatusOK, `[]`)
		return reg, gw
	}

	render := func(t *testing.T, query string) string {
		t.Helper()
		reg, gw := newFixture()
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		s.handleContextPage(rec, ctxReq(http.MethodGet, "/people/priya"+query, "", map[string]string{"handle": "priya"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		return rec.Body.String()
	}

	// Tagged from Network: back goes to Network, the sidebar highlights Network.
	body := render(t, "?from=network")
	if !strings.Contains(body, `href="/network" class="col-stream-faded">← Network</a>`) {
		t.Errorf("network arrival should offer ← Network")
	}
	if !strings.Contains(body, `href="/network" aria-current="page">`) {
		t.Errorf("network arrival should highlight the Network section")
	}

	// Untagged: the Directory is the default owner (ADR-0098), not the Dashboard.
	body = render(t, "")
	if !strings.Contains(body, `href="/directory" class="col-stream-faded">← Directory</a>`) {
		t.Errorf("untagged arrival should default to ← Directory")
	}
	if !strings.Contains(body, `href="/directory" aria-current="page">`) {
		t.Errorf("untagged arrival should highlight the Directory section")
	}

	// Hostile token: degrades to the default and never reaches the markup.
	body = render(t, "?from=javascript:alert(1)")
	if !strings.Contains(body, `href="/directory" class="col-stream-faded">← Directory</a>`) {
		t.Errorf("hostile token should degrade to the Directory default")
	}
	if strings.Contains(body, "alert(1)") {
		t.Errorf("hostile token must never reach the markup")
	}
}

// The handler honours the within-context ?medium= filter over the assembled rows.
func TestHandleContextPage_mediumFilter(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK,
		`[{"partner_id":"`+tPartner+`","username":"alice"},{"partner_id":"p-priya","username":"priya","display_name":"Priya"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"`+tPartner+`","username":"alice"},{"partner_id":"p-priya","username":"priya","display_name":"Priya"}]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{
		"questions":[{"id":"q1","question":"a talk thing","asker_username":"priya","status":"open","asked_at":"2026-05-10T00:00:00Z"}],
		"reviews":[],"consultancy":[]
	}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[
		{"ticket_id":"t1","title":"a tasks thing","status":"todo","created_by":"p-priya","created_by_username":"priya","updated_at":"2026-05-13T00:00:00Z"}
	]`)
	gw.on(http.MethodGet, "/v1/bookings", http.StatusOK, `[]`)
	s := newTestServer(t, reg, gw, nil)

	// medium=tasks → the task row shows, the talk-only question drops.
	rec := httptest.NewRecorder()
	s.handleContextPage(rec, ctxReq(http.MethodGet, "/people/priya?medium=tasks", "", map[string]string{"handle": "priya"}))
	body := rec.Body.String()
	if !strings.Contains(body, "a tasks thing") {
		t.Errorf("tasks filter should keep the task row")
	}
	if strings.Contains(body, "a talk thing") {
		t.Errorf("tasks filter should drop the talk-only question")
	}
}
