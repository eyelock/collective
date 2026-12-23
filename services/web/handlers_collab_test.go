package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// streamForMe assembles one filterable pile from inbox + tickets + discussions +
// projects (ADR-0073). This drives every source at once and asserts the per-kind
// mapping (id prefix, depth label, media, NeedsMe/FromMe heuristics, counterparty).
func TestStreamForMe_mapsEverySource(t *testing.T) {
	reg := newFake()
	// partner_id → handle resolution.
	reg.on(http.MethodGet, "/v1/members", http.StatusOK,
		`[{"partner_id":"`+tPartner+`","username":"alice"},{"partner_id":"p-bob","username":"bob"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"`+tPartner+`","username":"alice"},{"partner_id":"p-bob","username":"bob"}]}`)
	// My agents (the agent-assigned half of "My tasks").
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[{"agent_id":"ag-1"}]}`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK,
		`{"projects":[{"slug":"renovation","display_name":"Renovation","status":"active","created_by_partner":"`+tPartner+`","created_at":"2026-05-01T00:00:00Z"}]}`)

	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{
		"questions":[{"id":"q1","question":"leak?","asker_username":"sam","status":"open","asked_at":"2026-05-10T00:00:00Z"}],
		"reviews":[{"thread_id":"r1","topic":"Timeline","asker_username":"priya","status":"open","turn_count":3,"last_activity_at":"2026-05-11T00:00:00Z"}],
		"consultancy":[{"engagement_id":"c1","topic":"Q3 advisory","provider_username":"alice","client_username":"acme","status":"proposed","compensation_amount":"500","compensation_currency":"GBP","last_activity_at":"2026-05-12T00:00:00Z"}]
	}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK,
		`[{"discussion_id":"d1","topic":"Catering","started_by_username":"bob","status":"active","message_count":4,"last_activity_at":"2026-05-09T00:00:00Z"}]`)
	// Both /v1/tickets calls hit the query-stripped route in the fake.
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[{"ticket_id":"t1","title":"Call the caterer","status":"todo","lifecycle":"draft","created_by":"`+tPartner+`","updated_at":"2026-05-13T00:00:00Z"}]`)
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusOK, `[]`)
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

	// Question — directed at me, talk, NeedsMe (open), counterparty = asker.
	q := by["q:q1"]
	if q.Kind != "question" || q.Depth != "question" || q.With != "sam" || !q.NeedsMe || q.FromMe {
		t.Errorf("question mapping wrong: %+v", q)
	}
	if !q.HasMedium("talk") {
		t.Errorf("question should carry talk medium: %+v", q)
	}

	// Review — open → NeedsMe, counterparty = asker, 3 turns summary.
	r := by["rev:r1"]
	if r.Kind != "review" || r.With != "priya" || !r.NeedsMe || r.Summary != "3 turns" {
		t.Errorf("review mapping wrong: %+v", r)
	}

	// Consultancy — I'm the provider (FromMe), counterparty = client, talk+tasks+docs.
	c := by["con:c1"]
	if c.Kind != "consultancy" || c.With != "acme" || !c.FromMe || !c.NeedsMe {
		t.Errorf("consultancy mapping wrong: %+v", c)
	}
	if !c.HasMedium("talk") || !c.HasMedium("tasks") {
		t.Errorf("consultancy should carry talk+tasks+docs: %+v", c)
	}
	if c.Summary != "500 GBP" {
		t.Errorf("consultancy summary = %q, want 500 GBP", c.Summary)
	}

	// Task — created by me + draft → self (With empty), FromMe, draft summary, NeedsMe (not done).
	tk := by["tkt:t1"]
	if tk.Kind != "task" || tk.With != "" || !tk.FromMe || tk.Summary != "draft" || !tk.NeedsMe {
		t.Errorf("task mapping wrong: %+v", tk)
	}
	if !tk.HasMedium("tasks") {
		t.Errorf("task should carry tasks medium: %+v", tk)
	}

	// Discussion — started by bob (not me) → counterparty bob, never NeedsMe.
	d := by["disc:d1"]
	if d.Kind != "discussion" || d.With != "bob" || d.FromMe || d.NeedsMe {
		t.Errorf("discussion mapping wrong: %+v", d)
	}

	// Project — created by me → FromMe, owner handle resolved via /v1/members.
	p := by["proj:renovation"]
	if p.Kind != "project" || p.Depth != "project" || !p.FromMe || p.With != "alice" {
		t.Errorf("project mapping wrong: %+v", p)
	}
	if !p.HasMedium("tasks") || !p.HasMedium("talk") {
		t.Errorf("project should carry tasks+talk+docs: %+v", p)
	}

	// Sorted most-recent-first by Updated (the task at 05-13 leads).
	if len(collabs) == 0 || collabs[0].ID != "tkt:t1" {
		t.Errorf("expected newest (task) first, got %v", collabs[0].ID)
	}
}

// Booking holds (ADR-0162) project into the stream: the bookee sees NeedsMe
// (confirm/decline is their move), the booker is just waiting on the other
// party, and the counterparty handle is whichever side I'm not.
func TestStreamForMe_bookingHold(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK,
		`{"names":[{"partner_id":"`+tPartner+`","username":"alice"},{"partner_id":"p-bob","username":"bob"}]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)

	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{"questions":[],"reviews":[],"consultancy":[]}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/bookings", http.StatusOK,
		`[{"booking_id":"bk1","booker_partner_id":"p-bob","bookee_partner_id":"`+tPartner+`","purpose":"Kick-off","status":"hold","updated_at":"2026-05-14T00:00:00Z"}]`)

	s := newTestServer(t, reg, gw, nil)
	collabs, notes := s.streamForMe(ctxReq(http.MethodGet, "/home", "", nil).Context(), testSession())
	if len(notes) != 0 {
		t.Fatalf("expected no degradation notes, got %v", notes)
	}
	var b *Collab
	for i := range collabs {
		if collabs[i].ID == "booking:bk1" {
			b = &collabs[i]
		}
	}
	if b == nil {
		t.Fatalf("expected a booking:bk1 row, got %v", collabs)
	}
	if b.Kind != "booking" || b.With != "bob" || b.FromMe || !b.NeedsMe {
		t.Errorf("booking mapping wrong (bookee should NeedMe, counterparty=booker): %+v", b)
	}
	if b.Title != "Kick-off" || b.Href != "/bookings/bk1" {
		t.Errorf("booking title/href wrong: %+v", b)
	}
}

// A failing bookings source degrades to a note, same as the other pile sources.
func TestStreamForMe_bookingSourceFailureDegrades(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{"questions":[],"reviews":[],"consultancy":[]}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/bookings", http.StatusInternalServerError, `{}`)
	s := newTestServer(t, reg, gw, nil)

	_, notes := s.streamForMe(ctxReq(http.MethodGet, "/home", "", nil).Context(), testSession())
	if !strings.Contains(strings.Join(notes, " | "), "bookings are unavailable") {
		t.Errorf("expected a bookings-unavailable note, got %v", notes)
	}
}

// A failing source must degrade to a Note and contribute no rows, never erroring.
func TestStreamForMe_sourceFailureDegrades(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusInternalServerError, `{}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	reg := newFake()
	reg.on(http.MethodGet, "/v1/projects", http.StatusInternalServerError, `{}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	s := newTestServer(t, reg, gw, nil)

	collabs, notes := s.streamForMe(ctxReq(http.MethodGet, "/home", "", nil).Context(), testSession())
	if len(collabs) != 0 {
		t.Errorf("expected no rows when all populated sources are down/empty, got %d", len(collabs))
	}
	joined := strings.Join(notes, " | ")
	if !strings.Contains(joined, "queue is unavailable") || !strings.Contains(joined, "Projects are unavailable") {
		t.Errorf("expected degradation notes for queue + projects, got %v", notes)
	}
}

// The /home handler applies the three "mine" filters and always renders 200.
func TestHandleHome_filtersAndRenders(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{
		"questions":[{"id":"q1","question":"needs-me question","asker_username":"sam","status":"open","asked_at":"2026-05-10T00:00:00Z"}],
		"reviews":[],
		"consultancy":[{"engagement_id":"c1","topic":"waiting consultancy","provider_username":"alice","client_username":"acme","status":"resolved","last_activity_at":"2026-05-12T00:00:00Z"}]
	}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	s := newTestServer(t, reg, gw, nil)

	// Default ?show=needs: the open question shows, the resolved consultancy does not.
	rec := httptest.NewRecorder()
	s.handleHome(rec, ctxReq(http.MethodGet, "/home", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "needs-me question") {
		t.Errorf("needs filter should include the open question")
	}
	if strings.Contains(body, "waiting consultancy") {
		t.Errorf("needs filter should exclude the resolved (waiting) consultancy")
	}
	// The three pills and the contextual footer person render.
	for _, want := range []string{"Needs you", "Waiting on others", "Yours", "Open a context", "sam"} {
		if !strings.Contains(body, want) {
			t.Errorf("home page missing %q", want)
		}
	}

	// ?show=waiting: I originated the consultancy and it's off my plate → shows;
	// the question (not mine) drops out.
	rec2 := httptest.NewRecorder()
	s.handleHome(rec2, ctxReq(http.MethodGet, "/home?show=waiting", "", nil))
	body2 := rec2.Body.String()
	if !strings.Contains(body2, "waiting consultancy") {
		t.Errorf("waiting filter should include the resolved consultancy I started")
	}
	if strings.Contains(body2, "needs-me question") {
		t.Errorf("waiting filter should exclude the question directed at me")
	}
}

// D5 — the agent-activity strip renders with N when the caller OWNS agents that
// answered recently (owner_partner == me on /v1/me/interactions), linking to the
// asks view. Absent when the count is 0 or the read fails.
func TestHandleHome_agentActivityStrip(t *testing.T) {
	baseReg := func() *fakeCaller {
		reg := newFake()
		reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
		reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
		reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[{"agent_id":"a1","name":"guide"}]}`)
		reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)
		return reg
	}
	baseGw := func() *fakeCaller {
		gw := newFake()
		gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{"questions":[],"reviews":[],"consultancy":[]}`)
		gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
		gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
		return gw
	}

	// Two asks my agent answered (owner_partner == me) + one I merely asked (owner
	// is someone else) → strip shows "2".
	gw := baseGw()
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusOK, `[
		{"id":"i1","owner_partner":"`+tPartner+`","asker_partner":"p-priya","agent_name":"guide","question":"q1","status":"ok","occurred_at":"2026-06-01T00:00:00Z"},
		{"id":"i2","owner_partner":"`+tPartner+`","asker_partner":"p-noor","agent_name":"guide","question":"q2","status":"ok","occurred_at":"2026-06-01T00:00:00Z"},
		{"id":"i3","owner_partner":"p-kai","asker_partner":"`+tPartner+`","agent_name":"helper","question":"q3","status":"ok","occurred_at":"2026-06-01T00:00:00Z"}
	]`)
	s := newTestServer(t, baseReg(), gw, nil)
	rec := httptest.NewRecorder()
	s.handleHome(rec, ctxReq(http.MethodGet, "/home", "", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "Your agents answered 2 asks recently") {
		t.Errorf("strip should show owner-count 2, body:\n%s", body)
	}
	if !strings.Contains(body, `href="/?show=yours&depth=ask"`) {
		t.Errorf("strip should link to the asks view")
	}

	// No owned answers (only asks I made) → strip absent.
	gw2 := baseGw()
	gw2.on(http.MethodGet, "/v1/me/interactions", http.StatusOK, `[
		{"id":"i3","owner_partner":"p-kai","asker_partner":"`+tPartner+`","agent_name":"helper","question":"q3","status":"ok","occurred_at":"2026-06-01T00:00:00Z"}
	]`)
	s2 := newTestServer(t, baseReg(), gw2, nil)
	rec2 := httptest.NewRecorder()
	s2.handleHome(rec2, ctxReq(http.MethodGet, "/home", "", nil))
	if strings.Contains(rec2.Body.String(), "Your agents answered") {
		t.Errorf("strip must be absent when no owned agent answered")
	}

	// A failing /v1/me/interactions read omits the strip, never erroring the page.
	gw3 := baseGw()
	gw3.on(http.MethodGet, "/v1/me/interactions", http.StatusInternalServerError, `{}`)
	s3 := newTestServer(t, baseReg(), gw3, nil)
	rec3 := httptest.NewRecorder()
	s3.handleHome(rec3, ctxReq(http.MethodGet, "/home", "", nil))
	if rec3.Code != http.StatusOK {
		t.Fatalf("home must still render 200 on a failed interactions read, got %d", rec3.Code)
	}
	if strings.Contains(rec3.Body.String(), "Your agents answered") {
		t.Errorf("strip must be absent on a failed read")
	}
}

// The "Open a context →" footer only offers handles the registry still knows —
// stream history outlives its counterparties (a deleted e2e agent kept serving
// a /people/ link that 404'd). With registry reads down the filter fails open
// (covered by TestHandleHome_filtersAndRenders' unstubbed /v1/agents).
func TestHandleHome_footerDropsUnresolvableCounterparties(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[{"username":"sam"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"username":"sam"}]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{
		"questions":[
			{"id":"q1","question":"from sam","asker_username":"sam","status":"open","asked_at":"2026-05-10T00:00:00Z"},
			{"id":"q2","question":"from a ghost","asker_username":"poem-of-the-day-e2e","status":"open","asked_at":"2026-05-11T00:00:00Z"}],
		"reviews":[],
		"consultancy":[]
	}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleHome(rec, ctxReq(http.MethodGet, "/home", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `/people/sam`) {
		t.Errorf("footer must keep the resolvable counterparty")
	}
	if strings.Contains(body, `/people/poem-of-the-day-e2e`) {
		t.Errorf("footer must drop the unresolvable counterparty")
	}
}
