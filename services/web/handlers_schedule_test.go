package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ---- pure helpers ------------------------------------------------------

func TestWeekdayName(t *testing.T) {
	if weekdayName(2) != "Tuesday" {
		t.Errorf("weekdayName(2) = %q, want Tuesday", weekdayName(2))
	}
	if weekdayName(-1) != "?" || weekdayName(7) != "?" {
		t.Error("weekdayName should return ? for out-of-range weekdays")
	}
}

func TestAtoiHelpers(t *testing.T) {
	if atoiOrZero("") != 0 || atoiOrZero("abc") != 0 || atoiOrZero("42") != 42 {
		t.Error("atoiOrZero should default to 0 on blank/non-numeric input")
	}
	if v := atoiOrNil(""); v != nil {
		t.Errorf("atoiOrNil('') = %v, want nil", v)
	}
	if v := atoiOrNil("3"); v != 3 {
		t.Errorf("atoiOrNil('3') = %v, want 3", v)
	}
}

func TestGroupSlotsByDay_SkipsMalformedStart(t *testing.T) {
	days := groupSlotsByDay([]map[string]any{
		{"starts_at": "bad"},
		{"starts_at": "2026-08-04T09:00:00Z"},
	})
	if len(days) != 1 || days[0].Date != "2026-08-04" {
		t.Fatalf("expected the malformed slot skipped, got %+v", days)
	}
	if want := "Tuesday, 4 August 2026"; days[0].Label != want {
		t.Errorf("Label = %q, want %q", days[0].Label, want)
	}
}

// dayLabel backs the day heading that now carries the weekday/date the slot
// buttons used to repeat individually (found repetitive during the S6
// walkthrough).
func TestDayLabel(t *testing.T) {
	if got := dayLabel("2026-07-28"); got != "Tuesday, 28 July 2026" {
		t.Errorf("dayLabel = %q, want %q", got, "Tuesday, 28 July 2026")
	}
	if got := dayLabel("not-a-date"); got != "not-a-date" {
		t.Errorf("dayLabel should fall back to the raw string on malformed input, got %q", got)
	}
}

// ---- cardScheduleSummary ------------------------------------------------

func TestCardScheduleSummary(t *testing.T) {
	t.Run("empty partner id short-circuits", func(t *testing.T) {
		s := newTestServer(t, nil, nil, nil)
		if got := s.cardScheduleSummary(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), ""); got != "" {
			t.Errorf("got %q, want empty", got)
		}
	})
	t.Run("no slots yields empty summary", func(t *testing.T) {
		gw := newFake().onList(http.MethodGet, "/v1/schedule/partners/p-dev/slots", 200, `[]`, "")
		s := newTestServer(t, nil, gw, nil)
		if got := s.cardScheduleSummary(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), "p-dev"); got != "" {
			t.Errorf("got %q, want empty", got)
		}
	})
	t.Run("gateway error yields empty summary", func(t *testing.T) {
		gw := newFake()
		gw.onErr(http.MethodGet, "/v1/schedule/partners/p-dev/slots", errMeterDown)
		s := newTestServer(t, nil, gw, nil)
		if got := s.cardScheduleSummary(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), "p-dev"); got != "" {
			t.Errorf("got %q, want empty", got)
		}
	})
	t.Run("afternoon-weighted slots label afternoons", func(t *testing.T) {
		gw := newFake().onList(http.MethodGet, "/v1/schedule/partners/p-dev/slots", 200,
			`[{"starts_at":"2026-08-04T14:00:00Z"},{"starts_at":"2026-08-06T15:00:00Z"}]`, "")
		s := newTestServer(t, nil, gw, nil)
		got := s.cardScheduleSummary(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), "p-dev")
		if !strings.Contains(got, "afternoons") {
			t.Errorf("got %q, want afternoons", got)
		}
	})
	t.Run("evening-weighted slots label evenings", func(t *testing.T) {
		gw := newFake().onList(http.MethodGet, "/v1/schedule/partners/p-dev/slots", 200,
			`[{"starts_at":"2026-08-04T19:00:00Z"}]`, "")
		s := newTestServer(t, nil, gw, nil)
		got := s.cardScheduleSummary(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), "p-dev")
		if !strings.Contains(got, "evenings") {
			t.Errorf("got %q, want evenings", got)
		}
	})
	t.Run("malformed slot timestamps are skipped", func(t *testing.T) {
		gw := newFake().onList(http.MethodGet, "/v1/schedule/partners/p-dev/slots", 200,
			`[{"starts_at":"not-a-time"},{"starts_at":"2026-08-04T09:00:00Z"}]`, "")
		s := newTestServer(t, nil, gw, nil)
		got := s.cardScheduleSummary(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), "p-dev")
		if !strings.Contains(got, "Tue") {
			t.Errorf("got %q, want the valid slot's day", got)
		}
	})
}

// ---- fetchSchedule -------------------------------------------------------

func TestFetchSchedule_ErrorDegradesToEmpty(t *testing.T) {
	gw := newFake()
	gw.onErr(http.MethodGet, "/v1/schedule/availability", errMeterDown)
	s := newTestServer(t, nil, gw, nil)
	got := s.fetchSchedule(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession())
	if len(got) != 0 {
		t.Errorf("got %v, want empty map on gateway error", got)
	}
}

// agentPoliciesWithNames enriches the caller's per-relationship overrides
// with the booker's display name — never a bare UUID in the UI (ADR-0073).
func TestFetchSchedule_AgentPoliciesResolveBookerNames(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/schedule/availability", 200, `{"windows":[],"exceptions":[],"settings":{}}`)
	gw.onList(http.MethodGet, "/v1/schedule/agent-policies", 200,
		`[{"booker_partner_id":"p-kai","level":"confirm_within_policy"}]`, "")
	reg := newFake().on(http.MethodGet, "/v1/members", 200,
		`[{"partner_id":"p-kai","username":"kai"}]`)
	s := newTestServer(t, reg, gw, nil)
	got := s.fetchSchedule(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession())
	policies, _ := got["agent_policies"].([]map[string]any)
	if len(policies) != 1 || policies[0]["booker_handle"] != "kai" {
		t.Fatalf("agent_policies = %+v, want booker_handle=kai", policies)
	}
}

func TestFetchSchedule_AgentPoliciesEmptyOnGatewayError(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/schedule/availability", 200, `{"windows":[],"exceptions":[],"settings":{}}`)
	gw.onErr(http.MethodGet, "/v1/schedule/agent-policies", errMeterDown)
	s := newTestServer(t, nil, gw, nil)
	got := s.fetchSchedule(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession())
	policies, _ := got["agent_policies"].([]map[string]any)
	if len(policies) != 0 {
		t.Errorf("agent_policies = %v, want empty on a failed read", policies)
	}
}

// ---- Bookings tab (found missing in the S6 walkthrough) -------------------

func TestHandleSchedule_BookingsTab(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/members", 200,
		`[{"partner_id":"p-priya","username":"priya","display_name":"Priya Okonkwo"}]`)
	gw := newFake().on(http.MethodGet, "/v1/schedule/availability", 200, `{"windows":[],"exceptions":[],"settings":{}}`)
	gw.onList(http.MethodGet, "/v1/schedule/agent-policies", 200, `[]`, "")
	// b1: priya booked me (I'm the bookee). b2: I booked priya, and it's the
	// most recently updated — it must render first.
	gw.onList(http.MethodGet, "/v1/bookings", 200, `[
		{"booking_id":"b1","booker_partner_id":"p-priya","bookee_partner_id":"`+tPartner+`","purpose":"Kick-off","status":"hold","updated_at":"2026-05-01T00:00:00Z"},
		{"booking_id":"b2","booker_partner_id":"`+tPartner+`","bookee_partner_id":"p-priya","purpose":"Follow-up","status":"confirmed","updated_at":"2026-05-02T00:00:00Z"}
	]`, "")

	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	s.handleSchedule(rec, ctxReq(http.MethodGet, "/schedule", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	tabStart := strings.Index(body, `id="bookings"`)
	if tabStart < 0 {
		t.Fatalf("expected a Bookings tabpanel, body:\n%s", body)
	}
	bookingsTab := body[tabStart:]

	iKickoff := strings.Index(bookingsTab, "Kick-off")
	iFollowup := strings.Index(bookingsTab, "Follow-up")
	if iKickoff < 0 || iFollowup < 0 {
		t.Fatalf("expected both bookings rendered, bookings tab:\n%s", bookingsTab)
	}
	if iFollowup > iKickoff {
		t.Errorf("expected the more-recently-updated booking (b2) to render first")
	}
	if !strings.Contains(bookingsTab, "Priya Okonkwo") {
		t.Errorf("expected the counterparty resolved to a name, not a raw partner id: %s", bookingsTab)
	}
	if strings.Contains(bookingsTab, "p-priya") {
		t.Errorf("raw partner id leaked into the bookings table")
	}
}

// ---- availability editor proxy writes -----------------------------------

func TestHandleScheduleWindowCreate(t *testing.T) {
	gw := newFake()
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleWindowCreate, ctxReq(http.MethodPost, "/schedule/windows",
		"weekday=2&start_time=09:00&end_time=12:00&timezone=Europe%2FLondon", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=saved") {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	req := gw.lastTo(http.MethodPost, "/v1/schedule/availability/windows")
	if req == nil || !strings.Contains(string(req.body), `"Europe/London"`) {
		t.Fatalf("expected the window POST to carry the timezone, got %+v", req)
	}
}

func TestHandleScheduleWindowCreate_Unreachable(t *testing.T) {
	gw := newFake()
	gw.onErr(http.MethodPost, "/v1/schedule/availability/windows", errMeterDown)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleWindowCreate, ctxReq(http.MethodPost, "/schedule/windows", "weekday=2", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=unreachable") {
		t.Fatalf("code=%d loc=%q, want unreachable notice", rec.Code, rec.Header().Get("Location"))
	}
}

func TestHandleScheduleWindowCreate_Denied(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/schedule/availability/windows", http.StatusBadRequest, `{"reason":"nope"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleWindowCreate, ctxReq(http.MethodPost, "/schedule/windows", "weekday=2", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want an error flash", rec.Code, rec.Header().Get("Location"))
	}
}

func TestHandleScheduleWindowDelete(t *testing.T) {
	gw := newFake()
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleWindowDelete, ctxReq(http.MethodPost, "/schedule/windows/w1/delete", "", map[string]string{"id": "w1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	if gw.lastTo(http.MethodDelete, "/v1/schedule/availability/windows/w1") == nil {
		t.Error("expected a DELETE to the window endpoint")
	}
}

func TestHandleScheduleExceptionCreate(t *testing.T) {
	gw := newFake()
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleExceptionCreate, ctxReq(http.MethodPost, "/schedule/exceptions",
		"start_date=2026-08-10&end_date=2026-08-10&kind=block&note=holiday", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	req := gw.lastTo(http.MethodPost, "/v1/schedule/availability/exceptions")
	if req == nil || !strings.Contains(string(req.body), "holiday") {
		t.Fatalf("expected the exception POST to carry the note, got %+v", req)
	}
}

func TestHandleScheduleExceptionDelete(t *testing.T) {
	gw := newFake()
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleExceptionDelete, ctxReq(http.MethodPost, "/schedule/exceptions/e1/delete", "", map[string]string{"id": "e1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	if gw.lastTo(http.MethodDelete, "/v1/schedule/availability/exceptions/e1") == nil {
		t.Error("expected a DELETE to the exception endpoint")
	}
}

func TestHandleScheduleSettingsUpdate(t *testing.T) {
	gw := newFake()
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleSettingsUpdate, ctxReq(http.MethodPost, "/schedule/settings", "slot_duration_minutes=45", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	req := gw.lastTo(http.MethodPut, "/v1/schedule/settings")
	if req == nil || !strings.Contains(string(req.body), `"slot_duration_minutes":45`) {
		t.Fatalf("expected the settings PUT to carry the duration, got %+v", req)
	}
}

// ---- booking flow: error paths + collaboration link options -------------

func TestHandleBookingNew_SlotsLoadFailure(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/members", 200,
		`[{"partner_id":"p-kai","username":"kai"}]`)
	gw := newFake()
	gw.onErr(http.MethodGet, "/v1/schedule/partners/p-kai/slots", errMeterDown)
	gw.on(http.MethodGet, "/v1/inbox", 200, `{"questions":[],"reviews":[],"consultancy":[]}`)
	gw.on(http.MethodGet, "/v1/me/discussions", 200, `[]`)
	s := newTestServer(t, reg, gw, nil)
	rec := run(t, s.handleBookingNew, ctxReq(http.MethodGet, "/people/kai/book", "", map[string]string{"handle": "kai"}))
	if rec.Code != 200 {
		t.Fatalf("code = %d, want 200 (degraded, not failed)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "load their availability right now") {
		t.Error("expected a degraded-availability notice in the page")
	}
}

func TestHandleBookingNew_WithCollaborationLinks(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/members", 200,
		`[{"partner_id":"p-kai","username":"kai"}]`)
	gw := newFake().onList(http.MethodGet, "/v1/schedule/partners/p-kai/slots", 200, `[]`, "")
	gw.on(http.MethodGet, "/v1/inbox", 200, `{
		"questions":[],
		"reviews":[{"thread_id":"r1","topic":"Timeline","asker_username":"priya","status":"open","last_activity_at":"2026-05-11T00:00:00Z"}],
		"consultancy":[]
	}`)
	gw.on(http.MethodGet, "/v1/me/discussions", 200, `[]`)
	s := newTestServer(t, reg, gw, nil)
	rec := run(t, s.handleBookingNew, ctxReq(http.MethodGet, "/people/kai/book", "", map[string]string{"handle": "kai"}))
	if rec.Code != 200 {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Timeline") {
		t.Error("expected the open review to appear as a collaboration link option")
	}
}

func TestHandleBookingCreate(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/bookings", 200, `{"booking_id":"bk1"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingCreate, ctxReq(http.MethodPost, "/bookings",
		"handle=kai&bookee_partner_id=p-kai&starts_at=2026-08-04T09:00:00Z&ends_at=2026-08-04T09:30:00Z&purpose=Chat&link=review%7Cr1", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "/bookings/bk1?notice=requested") {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	req := gw.lastTo(http.MethodPost, "/v1/bookings")
	if req == nil || !strings.Contains(string(req.body), `"source_kind":"review"`) || !strings.Contains(string(req.body), `"source_id":"r1"`) {
		t.Fatalf("expected the link to split into source_kind/source_id, got %+v", req)
	}
}

func TestHandleBookingCreate_Unreachable(t *testing.T) {
	gw := newFake()
	gw.onErr(http.MethodPost, "/v1/bookings", errMeterDown)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingCreate, ctxReq(http.MethodPost, "/bookings", "handle=kai&bookee_partner_id=p-kai&purpose=x", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want an unreachable error flash", rec.Code, rec.Header().Get("Location"))
	}
}

func TestHandleBookingCreate_Denied(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/bookings", http.StatusConflict, `{"reason":"slot taken"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingCreate, ctxReq(http.MethodPost, "/bookings", "handle=kai&bookee_partner_id=p-kai&purpose=x", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want a denial error flash", rec.Code, rec.Header().Get("Location"))
	}
}

// ---- booking detail: not-found, bookee tz, collab link -------------------

func TestHandleBookingDetail_NotFound(t *testing.T) {
	gw := newFake()
	gw.onErr(http.MethodGet, "/v1/bookings/missing", errMeterDown)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingDetail, ctxReq(http.MethodGet, "/bookings/missing", "", map[string]string{"id": "missing"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404", rec.Code)
	}
}

func TestHandleBookingDetail_BookeeTZAndCollabLink(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/bookings/bk1", 200,
		`{"booking_id":"bk1","booker_partner_id":"p-other","bookee_partner_id":"`+tPartner+`","starts_at":"2026-08-04T09:00:00Z","ends_at":"2026-08-04T09:30:00Z","status":"confirmed","purpose":"Kick-off","source_kind":"review","source_id":"r1"}`)
	gw.on(http.MethodGet, "/v1/schedule/availability", 200,
		`{"windows":[{"window_id":"w1","weekday":2,"start_time":"09:00:00","end_time":"12:00:00","timezone":"Europe/London"}]}`)
	reg := newFake().on(http.MethodGet, "/v1/members", 200,
		`[{"partner_id":"p-other","username":"sam"},{"partner_id":"`+tPartner+`","username":"alice"}]`)
	s := newTestServer(t, reg, gw, nil)
	rec := run(t, s.handleBookingDetail, ctxReq(http.MethodGet, "/bookings/bk1", "", map[string]string{"id": "bk1"}))
	if rec.Code != 200 {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Europe/London") {
		t.Error("expected the bookee's timezone to render")
	}
	if !strings.Contains(body, "/collab/review/r1") {
		t.Errorf("expected the anchored review's collab link, got body: %s", body)
	}
}

// ---- booking lifecycle transitions ---------------------------------------

func TestHandleBookingTransitions(t *testing.T) {
	for _, c := range []struct {
		name, verb string
		handler    func(*server) http.HandlerFunc
	}{
		{"confirm", "confirm", func(s *server) http.HandlerFunc { return s.handleBookingConfirm }},
		{"decline", "decline", func(s *server) http.HandlerFunc { return s.handleBookingDecline }},
		{"escalate", "escalate", func(s *server) http.HandlerFunc { return s.handleBookingEscalate }},
	} {
		t.Run(c.name, func(t *testing.T) {
			gw := newFake().on(http.MethodPost, "/v1/bookings/bk1/"+c.verb, 200, `{}`)
			s := newTestServer(t, nil, gw, nil)
			rec := run(t, c.handler(s), ctxReq(http.MethodPost, "/bookings/bk1/"+c.verb, "", map[string]string{"id": "bk1"}))
			wantLoc := "/bookings/bk1?notice=" + c.verb + "ed"
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != wantLoc {
				t.Fatalf("code=%d loc=%q, want 303 to %q", rec.Code, rec.Header().Get("Location"), wantLoc)
			}
		})
	}
}

// Cancel requires a reason (found missing during the S6 walkthrough): it's
// posted as an ordinary booking_messages entry — visible to both parties —
// before the cancel transition itself runs, so no schema change is needed.
func TestHandleBookingCancel_BlankReasonRejected(t *testing.T) {
	gw := newFake()
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingCancel, ctxReq(http.MethodPost, "/bookings/bk1/cancel", "reason=+++", map[string]string{"id": "bk1"}))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want an error flash", rec.Code, rec.Header().Get("Location"))
	}
	if len(gw.seen) != 0 {
		t.Fatalf("expected no gateway calls for a blank reason, got %v", gw.seen)
	}
}

func TestHandleBookingCancel_PostsReasonThenCancels(t *testing.T) {
	gw := newFake().
		on(http.MethodPost, "/v1/bookings/bk1/messages", 200, `{"status":"ok"}`).
		on(http.MethodPost, "/v1/bookings/bk1/cancel", 200, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingCancel, ctxReq(http.MethodPost, "/bookings/bk1/cancel", "reason=schedule+conflict", map[string]string{"id": "bk1"}))
	wantLoc := "/bookings/bk1?notice=cancelled"
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != wantLoc {
		t.Fatalf("code=%d loc=%q, want 303 to %q", rec.Code, rec.Header().Get("Location"), wantLoc)
	}
	if len(gw.seen) != 2 {
		t.Fatalf("want 2 gateway calls (message then cancel), got %d: %v", len(gw.seen), gw.seen)
	}
	if gw.seen[0].path != "/v1/bookings/bk1/messages" || !strings.Contains(string(gw.seen[0].body), "schedule conflict") {
		t.Fatalf("first call should post the reason as a message, got %+v", gw.seen[0])
	}
	if gw.seen[1].path != "/v1/bookings/bk1/cancel" {
		t.Fatalf("second call should cancel the booking, got %+v", gw.seen[1])
	}
}

func TestHandleBookingCancel_MessagePostFailureSkipsCancel(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/bookings/bk1/messages", 403, `{"reason":"only the booker or bookee can post"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingCancel, ctxReq(http.MethodPost, "/bookings/bk1/cancel", "reason=schedule+conflict", map[string]string{"id": "bk1"}))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want an error flash", rec.Code, rec.Header().Get("Location"))
	}
	if len(gw.seen) != 1 {
		t.Fatalf("cancel should not be attempted after a failed message post, got %v", gw.seen)
	}
}

func TestHandleBookingCancel_CancelFailureAfterMessagePosted(t *testing.T) {
	gw := newFake().
		on(http.MethodPost, "/v1/bookings/bk1/messages", 200, `{"status":"ok"}`).
		on(http.MethodPost, "/v1/bookings/bk1/cancel", 409, `{"reason":"booking already resolved"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingCancel, ctxReq(http.MethodPost, "/bookings/bk1/cancel", "reason=schedule+conflict", map[string]string{"id": "bk1"}))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want an error flash", rec.Code, rec.Header().Get("Location"))
	}
	if len(gw.seen) != 2 {
		t.Fatalf("want both calls attempted, got %d: %v", len(gw.seen), gw.seen)
	}
}

// The per-booking .ics download (ADR-0162 S3) streams the gateway's
// text/calendar body straight through — a plain proxy, no rendering.
func TestHandleBookingICSDownload(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/bookings/bk1/ics", 200, "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n")
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingICSDownload, ctxReq(http.MethodGet, "/bookings/bk1/ics", "", map[string]string{"id": "bk1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "BEGIN:VCALENDAR") {
		t.Errorf("expected the gateway's ics body to stream through, got %q", rec.Body.String())
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "booking-bk1.ics") {
		t.Errorf("Content-Disposition should name the booking, got %q", cd)
	}
}

func TestHandleBookingICSDownload_NotFound(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/bookings/bk1/ics", 404, `{"reason":"not found"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingICSDownload, ctxReq(http.MethodGet, "/bookings/bk1/ics", "", map[string]string{"id": "bk1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code=%d, want 404", rec.Code)
	}
}

// Feed-token create/rotate (ADR-0162 S3): the raw URL is only ever returned
// once, and is never put in the redirect's address.
func TestHandleScheduleFeedTokenCreate_KeepsURLOutOfRedirect(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/schedule/feed-token", 200, `{"status":"ok","has_token":true,"token":"raw123","feed_url":"https://example.com/schedule/feed/raw123.ics"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleFeedTokenCreate, ctxReq(http.MethodPost, "/schedule/feed-token", "", nil))
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || loc != "/schedule?tab=bookings" {
		t.Fatalf("code=%d loc=%q, want a redirect with no feed address", rec.Code, loc)
	}
}

func TestHandleScheduleFeedTokenCreate_AlreadyActiveNoURL(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/schedule/feed-token", 200, `{"status":"ok","has_token":true}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleFeedTokenCreate, ctxReq(http.MethodPost, "/schedule/feed-token", "", nil))
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.Contains(loc, "notice=saved") {
		t.Fatalf("code=%d loc=%q, want the saved notice when no URL was returned", rec.Code, loc)
	}
}

func TestHandleScheduleFeedTokenRotate_KeepsURLOutOfRedirect(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/schedule/feed-token/rotate", 200, `{"status":"ok","has_token":true,"token":"raw456","feed_url":"https://example.com/schedule/feed/raw456.ics"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleFeedTokenRotate, ctxReq(http.MethodPost, "/schedule/feed-token/rotate", "", nil))
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || loc != "/schedule?tab=bookings" {
		t.Fatalf("code=%d loc=%q, want a redirect with no feed address", rec.Code, loc)
	}
}

func TestHandleScheduleFeedTokenAction_Unreachable(t *testing.T) {
	gw := newFake()
	gw.onErr(http.MethodPost, "/v1/schedule/feed-token", errMeterDown)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleFeedTokenCreate, ctxReq(http.MethodPost, "/schedule/feed-token", "", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=unreachable") {
		t.Fatalf("code=%d loc=%q, want an unreachable notice", rec.Code, rec.Header().Get("Location"))
	}
}

func TestScheduleFeedHasToken(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/schedule/feed-token", 200, `{"status":"ok","has_token":true}`)
	s := newTestServer(t, nil, gw, nil)
	if got := s.scheduleFeedHasToken(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession()); !got {
		t.Errorf("got false, want true")
	}
}

func TestScheduleFeedHasToken_ErrorDegradesToFalse(t *testing.T) {
	gw := newFake()
	gw.onErr(http.MethodGet, "/v1/schedule/feed-token", errMeterDown)
	s := newTestServer(t, nil, gw, nil)
	if got := s.scheduleFeedHasToken(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession()); got {
		t.Errorf("got true, want false on a failed read")
	}
}

// Front-desk picker on the Agent policy tab (found missing during the S6
// walkthrough): a shortcut to the same PUT the agent's own detail page uses.
func TestHandleScheduleAgentGrantSet_OK(t *testing.T) {
	gw := newFake().on(http.MethodPut, "/v1/agents/a1/schedule-grant", 200, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleAgentGrantSet, ctxReq(http.MethodPost, "/schedule/agent-grant", "agent_id=a1", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=saved") {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	if c := gw.lastTo(http.MethodPut, "/v1/agents/a1/schedule-grant"); c == nil || !strings.Contains(string(c.body), `"granted":true`) {
		t.Fatalf("expected a granted:true PUT, got %+v", c)
	}
}

func TestHandleScheduleAgentGrantSet_BlankAgentRejected(t *testing.T) {
	gw := newFake()
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleAgentGrantSet, ctxReq(http.MethodPost, "/schedule/agent-grant", "agent_id=", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want an error flash", rec.Code, rec.Header().Get("Location"))
	}
	if len(gw.seen) != 0 {
		t.Fatalf("expected no gateway call for a blank agent, got %v", gw.seen)
	}
}

func TestHandleScheduleAgentGrantSet_Denied(t *testing.T) {
	gw := newFake().on(http.MethodPut, "/v1/agents/a1/schedule-grant", 403, `{"reason":"not yours"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleAgentGrantSet, ctxReq(http.MethodPost, "/schedule/agent-grant", "agent_id=a1", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want an error flash", rec.Code, rec.Header().Get("Location"))
	}
}

func TestHandleScheduleAgentGrantUnset_OK(t *testing.T) {
	gw := newFake().
		on(http.MethodGet, "/v1/schedule/agent-grant", 200, `{"status":"ok","agent_id":"a1"}`).
		on(http.MethodPut, "/v1/agents/a1/schedule-grant", 200, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleAgentGrantUnset, ctxReq(http.MethodPost, "/schedule/agent-grant/unset", "", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=saved") {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	if c := gw.lastTo(http.MethodPut, "/v1/agents/a1/schedule-grant"); c == nil || !strings.Contains(string(c.body), `"granted":false`) {
		t.Fatalf("expected a granted:false PUT, got %+v", c)
	}
}

func TestHandleScheduleAgentGrantUnset_NoneGrantedIsNoop(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/schedule/agent-grant", 200, `{"status":"ok","agent_id":""}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleScheduleAgentGrantUnset, ctxReq(http.MethodPost, "/schedule/agent-grant/unset", "", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=saved") {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	for _, c := range gw.seen {
		if c.method == http.MethodPut {
			t.Fatalf("expected no PUT when nothing is granted, got %+v", c)
		}
	}
}

func TestHandleBookingMessageCreate(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/bookings/bk1/messages", 200, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingMessageCreate, ctxReq(http.MethodPost, "/bookings/bk1/messages", "body=what+should+I+prep", map[string]string{"id": "bk1"}))
	wantLoc := "/bookings/bk1?notice=messaged"
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != wantLoc {
		t.Fatalf("code=%d loc=%q, want 303 to %q", rec.Code, rec.Header().Get("Location"), wantLoc)
	}
}

func TestHandleBookingMessageCreate_Denied(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/bookings/bk1/messages", 403, `{"reason":"only the booker or bookee can post"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingMessageCreate, ctxReq(http.MethodPost, "/bookings/bk1/messages", "body=hi", map[string]string{"id": "bk1"}))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want an error flash", rec.Code, rec.Header().Get("Location"))
	}
}

func TestHandleBookingMessageCreate_Unreachable(t *testing.T) {
	gw := newFake()
	gw.onErr(http.MethodPost, "/v1/bookings/bk1/messages", errMeterDown)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingMessageCreate, ctxReq(http.MethodPost, "/bookings/bk1/messages", "body=hi", map[string]string{"id": "bk1"}))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want an unreachable error flash", rec.Code, rec.Header().Get("Location"))
	}
}

// The booking detail page's Q&A thread labels each turn by role — "their
// agent" for an agent-mediated reply, the counterparty's handle otherwise.
func TestHandleBookingDetail_MessagesLabelled(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/bookings/bk1", 200,
		`{"booking_id":"bk1","booker_partner_id":"p-other","bookee_partner_id":"`+tPartner+`","starts_at":"2026-08-04T09:00:00Z","ends_at":"2026-08-04T09:30:00Z","status":"hold","purpose":"Kick-off sync"}`)
	gw.onList(http.MethodGet, "/v1/bookings/bk1/messages", 200,
		`[{"sender_kind":"requester","sender_partner_id":"p-other","body":"what should I prep?"},`+
			`{"sender_kind":"agent","sender_partner_id":"`+tPartner+`","body":"here's an agenda"}]`, "")
	reg := newFake().on(http.MethodGet, "/v1/members", 200,
		`[{"partner_id":"p-other","username":"sam"},{"partner_id":"`+tPartner+`","username":"alice"}]`)
	s := newTestServer(t, reg, gw, nil)
	rec := run(t, s.handleBookingDetail, ctxReq(http.MethodGet, "/bookings/bk1", "", map[string]string{"id": "bk1"}))
	if rec.Code != 200 {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "what should I prep") || !strings.Contains(body, "here's an agenda") {
		t.Errorf("expected both Q&A turns to render, got: %s", body)
	}
	if !strings.Contains(body, "their agent") {
		t.Error("expected the agent-sent turn labelled 'their agent'")
	}
}

// ---- agent schedule-grant designation (ADR-0162 S5) -----------------------

func TestHandleAgentScheduleGrantSet(t *testing.T) {
	gw := newFake().on(http.MethodPut, "/v1/agents/a1/schedule-grant", 200, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleAgentScheduleGrantSet, ctxReq(http.MethodPost, "/workspace/agents/a1/schedule-grant", "", map[string]string{"id": "a1"}))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/workspace/agents/a1" {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	req := gw.lastTo(http.MethodPut, "/v1/agents/a1/schedule-grant")
	if req == nil || !strings.Contains(string(req.body), `"granted":true`) {
		t.Fatalf("expected granted:true in the PUT body, got %+v", req)
	}
}

func TestHandleAgentScheduleGrantUnset(t *testing.T) {
	gw := newFake().on(http.MethodPut, "/v1/agents/a1/schedule-grant", 200, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleAgentScheduleGrantUnset, ctxReq(http.MethodPost, "/workspace/agents/a1/schedule-grant/unset", "", map[string]string{"id": "a1"}))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/workspace/agents/a1" {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	req := gw.lastTo(http.MethodPut, "/v1/agents/a1/schedule-grant")
	if req == nil || !strings.Contains(string(req.body), `"granted":false`) {
		t.Fatalf("expected granted:false in the PUT body, got %+v", req)
	}
}

func TestHandleAgentScheduleGrantSet_Unreachable(t *testing.T) {
	gw := newFake()
	gw.onErr(http.MethodPut, "/v1/agents/a1/schedule-grant", errMeterDown)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleAgentScheduleGrantSet, ctxReq(http.MethodPost, "/workspace/agents/a1/schedule-grant", "", map[string]string{"id": "a1"}))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("code = %d, want 502", rec.Code)
	}
}

func TestHandleAgentScheduleGrantSet_Denied(t *testing.T) {
	gw := newFake().on(http.MethodPut, "/v1/agents/a1/schedule-grant", 404, `{"reason":"agent not found"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleAgentScheduleGrantSet, ctxReq(http.MethodPost, "/workspace/agents/a1/schedule-grant", "", map[string]string{"id": "a1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404", rec.Code)
	}
}

func TestHandleAgentPolicyUpsertAndDelete(t *testing.T) {
	gw := newFake().
		on(http.MethodPut, "/v1/schedule/agent-policies", 200, `{"status":"ok"}`).
		on(http.MethodDelete, "/v1/schedule/agent-policies/booker1", 200, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)

	rec := run(t, s.handleAgentPolicyUpsert, ctxReq(http.MethodPost, "/schedule/agent-policies", "booker_partner_id=booker1&level=confirm_within_policy", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("upsert code=%d, want 303", rec.Code)
	}

	rec2 := run(t, s.handleAgentPolicyDelete, ctxReq(http.MethodPost, "/schedule/agent-policies/booker1/delete", "", map[string]string{"booker_partner_id": "booker1"}))
	if rec2.Code != http.StatusSeeOther {
		t.Fatalf("delete code=%d, want 303", rec2.Code)
	}
}

func TestHandleBookingTransition_Unreachable(t *testing.T) {
	gw := newFake()
	gw.onErr(http.MethodPost, "/v1/bookings/bk1/confirm", errMeterDown)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingConfirm, ctxReq(http.MethodPost, "/bookings/bk1/confirm", "", map[string]string{"id": "bk1"}))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want an unreachable error flash", rec.Code, rec.Header().Get("Location"))
	}
}

func TestHandleBookingTransition_Denied(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/bookings/bk1/confirm", http.StatusForbidden, `{"reason":"not the bookee"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleBookingConfirm, ctxReq(http.MethodPost, "/bookings/bk1/confirm", "", map[string]string{"id": "bk1"}))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("code=%d loc=%q, want a denial error flash", rec.Code, rec.Header().Get("Location"))
	}
}

// The booking flow's day/slot picker renders from the gateway's bare-array
// slots response (ADR-0139), grouped by day, with the purpose form beneath.
func TestHandleBookingNew(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/members", 200,
		`[{"partner_id":"p-kai","username":"kai","display_name":"Kai"}]`)
	gw := newFake().onList(http.MethodGet, "/v1/schedule/partners/p-kai/slots", 200,
		`[{"starts_at":"2026-08-04T09:00:00Z","ends_at":"2026-08-04T09:30:00Z"}]`, "")
	gw.on(http.MethodGet, "/v1/inbox", 200, `{"questions":[],"reviews":[],"consultancy":[]}`)
	gw.on(http.MethodGet, "/v1/me/discussions", 200, `[]`)
	s := newTestServer(t, reg, gw, nil)
	rec := run(t, s.handleBookingNew, ctxReq(http.MethodGet, "/people/kai/book", "", map[string]string{"handle": "kai"}))
	if rec.Code != 200 {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Book time with Kai") {
		t.Error("booking page should greet the bookee by display name, not raw handle")
	}
	if !strings.Contains(body, `name="purpose"`) {
		t.Error("booking page should carry the required purpose textarea")
	}
}

// An unresolvable handle renders the graceful not-found state, HTTP 404.
func TestHandleBookingNew_unknownHandle(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/members", 200, `[]`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleBookingNew, ctxReq(http.MethodGet, "/people/ghost/book", "", map[string]string{"handle": "ghost"}))
	if rec.Code != 404 {
		t.Fatalf("code = %d, want 404", rec.Code)
	}
}

// The booking detail page renders status, purpose, and the lifecycle actions
// gated by the viewer's role (bookee sees confirm/decline on a hold).
func TestHandleBookingDetail(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/bookings/bk1", 200,
		`{"booking_id":"bk1","booker_partner_id":"p-other","bookee_partner_id":"`+tPartner+`","starts_at":"2026-08-04T09:00:00Z","ends_at":"2026-08-04T09:30:00Z","status":"hold","purpose":"Kick-off sync"}`)
	reg := newFake().on(http.MethodGet, "/v1/members", 200,
		`[{"partner_id":"p-other","username":"sam"},{"partner_id":"`+tPartner+`","username":"alice"}]`)
	s := newTestServer(t, reg, gw, nil)
	rec := run(t, s.handleBookingDetail, ctxReq(http.MethodGet, "/bookings/bk1", "", map[string]string{"id": "bk1"}))
	if rec.Code != 200 {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Kick-off sync") {
		t.Error("booking detail should render the purpose")
	}
	if !strings.Contains(body, "/bookings/bk1/confirm") || !strings.Contains(body, "/bookings/bk1/decline") {
		t.Error("the bookee should see confirm/decline while the booking is a hold")
	}
}

// The Profile page's Availability tab renders the caller's own windows,
// exceptions, and slot-duration setting from the schedule read.
func TestHandleSchedule_windowsTab(t *testing.T) {
	reg := newFake()
	gw := newFake().on(http.MethodGet, "/v1/schedule/availability", 200,
		`{"windows":[{"window_id":"w1","weekday":2,"start_time":"09:00:00","end_time":"12:00:00","timezone":"Europe/London"}],"exceptions":[],"settings":{"slot_duration_minutes":30,"confirmation_mode":"human"}}`)
	s := newTestServer(t, reg, gw, nil)
	rec := run(t, s.handleSchedule, ctxReq(http.MethodGet, "/schedule", "", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Tuesday") || !strings.Contains(body, "Europe/London") {
		t.Error("windows tab should render the weekly window")
	}
}
