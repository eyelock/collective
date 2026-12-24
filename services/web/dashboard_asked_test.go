package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const tOther = "22222222-2222-2222-2222-222222222222"

// dashboardFakes serves a default inbox (what is asked of the caller) and the
// include=all inbox (that plus what the caller opened).
func dashboardFakes(asked, all string) (reg, gw *fakeCaller) {
	reg = newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)
	gw = newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, asked)
	gw.on(http.MethodGet, "/v1/inbox?include=all", http.StatusOK, all)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/bookings", http.StatusOK, `[]`)
	return reg, gw
}

// review builds one inbox review row between asker and target.
func reviewRow(id, asker, target, lastAuthor string) string {
	return `{"thread_id":"` + id + `","topic":"topic ` + id + `","status":"open","turn_count":2,` +
		`"asker_partner":"` + asker + `","asker_username":"asker-name","target_partner":"` + target +
		`","target_username":"target-name","last_turn_author":"` + lastAuthor + `"}`
}

func questionRow(id, asker, target string) string {
	return `{"id":"` + id + `","question":"question ` + id + `","status":"open",` +
		`"asker_partner":"` + asker + `","asker_username":"asker-name","target_partner":"` + target +
		`","target_username":"target-name"}`
}

// tabsShowing returns which Dashboard tabs list the given title.
func tabsShowing(t *testing.T, s *server, title string) string {
	t.Helper()
	var tabs []string
	for _, tab := range []string{"needs", "waiting", "yours"} {
		rec := httptest.NewRecorder()
		s.handleHome(rec, ctxReq(http.MethodGet, "/?show="+tab, "", nil))
		if strings.Contains(rec.Body.String(), "<strong>"+title+"</strong>") {
			tabs = append(tabs, tab)
		}
	}
	return strings.Join(tabs, ",")
}

func TestDashboard_questionsAndReviewsByWhoseMove(t *testing.T) {
	const none = `{"questions":[],"reviews":[],"consultancy":[]}`
	inbox := func(q, r string) string {
		return `{"questions":[` + q + `],"reviews":[` + r + `],"consultancy":[]}`
	}
	// I am tPartner. In the "asker" cases only include=all returns the row, as
	// the gateway does; in the "owner" cases both reads return it.
	cases := []struct {
		name, asked, all, title, want string
	}{
		{"asker sees own question", none, inbox(questionRow("q1", tPartner, tOther), ""), "question q1", "waiting"},
		{"owner sees question", inbox(questionRow("q1", tOther, tPartner), ""), inbox(questionRow("q1", tOther, tPartner), ""), "question q1", "needs"},
		{"asker sees own review", none, inbox("", reviewRow("r1", tPartner, tOther, tPartner)), "topic r1", "waiting"},
		{"asker was replied to", none, inbox("", reviewRow("r1", tPartner, tOther, tOther)), "topic r1", "needs"},
		{"owner has not replied", inbox("", reviewRow("r1", tOther, tPartner, tOther)), inbox("", reviewRow("r1", tOther, tPartner, tOther)), "topic r1", "needs"},
		{"owner has replied", inbox("", reviewRow("r1", tOther, tPartner, tPartner)), inbox("", reviewRow("r1", tOther, tPartner, tPartner)), "topic r1", "waiting"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg, gw := dashboardFakes(tc.asked, tc.all)
			s := newTestServer(t, reg, gw, nil)
			if got := tabsShowing(t, s, tc.title); got != tc.want {
				t.Errorf("%q listed under %q, want %q", tc.title, got, tc.want)
			}
		})
	}
}

func TestDashboard_askedRowNamesTheOtherSide(t *testing.T) {
	reg, gw := dashboardFakes(`{"questions":[],"reviews":[],"consultancy":[]}`,
		`{"questions":[`+questionRow("q1", tPartner, tOther)+`],"reviews":[`+reviewRow("r1", tPartner, tOther, tPartner)+`],"consultancy":[]}`)
	s := newTestServer(t, reg, gw, nil)
	rows, _ := s.streamForMe(ctxReq(http.MethodGet, "/", "", nil).Context(), testSession())
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2: %+v", len(rows), rows)
	}
	for _, c := range rows {
		if c.With != "target-name" || c.Asker != "you" || !c.FromMe {
			t.Errorf("asked row mapping wrong: %+v", c)
		}
	}
}

func TestDashboard_saysWhenAskedCannotBeRead(t *testing.T) {
	reg, gw := dashboardFakes(`{}`, `{}`)
	gw.on(http.MethodGet, "/v1/inbox?include=all", http.StatusInternalServerError, `{}`)
	s := newTestServer(t, reg, gw, nil)
	_, notes := s.streamForMe(ctxReq(http.MethodGet, "/", "", nil).Context(), testSession())
	if len(notes) != 1 || notes[0] != "What you have asked is unavailable right now." {
		t.Errorf("notes = %v", notes)
	}
}

func TestDashboard_agentAnsweredCountSkipsFailures(t *testing.T) {
	row := func(id, status string) string {
		return `{"id":"` + id + `","owner_partner":"` + tPartner + `","asker_partner":"` + tOther + `","status":"` + status + `"}`
	}
	reg, gw := dashboardFakes(`{}`, `{}`)
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusOK,
		`[`+row("i1", "ok")+`,`+row("i2", "error")+`,`+row("i3", "denied")+`,`+row("i4", "pending_approval")+`]`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleHome(rec, ctxReq(http.MethodGet, "/", "", nil))
	if !strings.Contains(rec.Body.String(), "Your agents answered 1 ask recently") {
		t.Errorf("only the successful ask should be counted")
	}
	// The asker's side never counts: the same rows, seen by the other partner.
	other := testSession()
	other.PartnerID = tOther
	if n := s.agentAnswerCount(ctxReq(http.MethodGet, "/", "", nil).Context(), other); n != 0 {
		t.Errorf("asker's count = %d, want 0", n)
	}
}

// Resolve shows to asker and owner alike, and only while the gateway would
// accept it.
func TestCollabDetail_resolveOnlyWhileUnfinished(t *testing.T) {
	cases := []struct {
		kind, path, status string
		want               bool
	}{
		{"review", "/v1/reviews/x1", "open", true},
		{"review", "/v1/reviews/x1", "resolved", false},
		{"review", "/v1/reviews/x1", "expired", false},
		{"consultancy", "/v1/consultancies/x1", "accepted", true},
		{"consultancy", "/v1/consultancies/x1", "proposed", false},
		{"consultancy", "/v1/consultancies/x1", "resolved", false},
		{"consultancy", "/v1/consultancies/x1", "declined", false},
	}
	for _, tc := range cases {
		for _, viewer := range []string{"asker", "owner"} {
			t.Run(tc.kind+" "+tc.status+" "+viewer, func(t *testing.T) {
				asker, owner := tPartner, tOther
				if viewer == "owner" {
					asker, owner = tOther, tPartner
				}
				reg, gw := dashboardFakes(`{}`, `{}`)
				gw.on(http.MethodGet, tc.path, http.StatusOK, `{"status":"`+tc.status+`","asker_partner":"`+asker+
					`","target_partner":"`+owner+`","client_partner":"`+asker+`","provider_partner":"`+owner+`","turns":[]}`)
				s := newTestServer(t, reg, gw, nil)
				rec := httptest.NewRecorder()
				s.handleCollabDetail(rec, ctxReq(http.MethodGet, "/collab/"+tc.kind+"/x1", "",
					map[string]string{"kind": tc.kind, "id": "x1"}))
				if rec.Code != http.StatusOK {
					t.Fatalf("code = %d", rec.Code)
				}
				if got := strings.Contains(rec.Body.String(), `value="resolve"`); got != tc.want {
					t.Errorf("Resolve offered = %v, want %v", got, tc.want)
				}
			})
		}
	}
}
