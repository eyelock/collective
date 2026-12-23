package schedule

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// --- availability CRUD --------------------------------------------------------

func TestScheduleWindowCreate_OK(t *testing.T) {
	fs := &fakeStore{}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	body := `{"weekday":2,"start_time":"09:00","end_time":"12:00","timezone":"Europe/London"}`
	d.HandleCreateWindow(rec, ctxReq(http.MethodPost, "/v1/schedule/availability/windows", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fs.createdWindow == nil || fs.createdWindow.Timezone != "Europe/London" || fs.createdWindow.StartTime != "09:00:00" {
		t.Errorf("stored window = %+v", fs.createdWindow)
	}
}

func TestScheduleWindowCreate_RejectsBadTimezone(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	body := `{"weekday":2,"start_time":"09:00","end_time":"12:00","timezone":"UTC+2"}`
	d.HandleCreateWindow(rec, ctxReq(http.MethodPost, "/v1/schedule/availability/windows", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleWindowCreate_ForAnotherPartnerDeniedWithoutManage(t *testing.T) {
	// Writing someone ELSE's availability needs schedule:manage — owner-only
	// writes otherwise.
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	body := `{"weekday":2,"start_time":"09:00","end_time":"12:00","timezone":"UTC"}`
	d.HandleCreateWindow(rec, ctxReq(http.MethodPost, "/v1/schedule/availability/windows?partner_id="+schedBookee, body, vCaller, vSlug, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleWindowCreate_ForAnotherPartnerAllowedWithManage(t *testing.T) {
	fs := &fakeStore{}
	d, _ := depsFor(fs)
	d.Perms = &fakePermissionChecker{allowed: map[string]bool{
		permScheduleManage + "|collective|c-uuid": true,
	}}
	rec := httptest.NewRecorder()
	body := `{"weekday":2,"start_time":"09:00","end_time":"12:00","timezone":"UTC"}`
	d.HandleCreateWindow(rec, ctxReq(http.MethodPost, "/v1/schedule/availability/windows?partner_id="+schedBookee, body, vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleSettingsUpdate_ValidatesDuration(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	d.HandleUpdateScheduleSettings(rec, ctxReq(http.MethodPut, "/v1/schedule/settings", `{"slot_duration_minutes":3}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

// TestScheduleSettingsUpdate_AutoRequiresCalendar proves capability-by-
// exposure (ADR-0162 §2): "auto" is rejected without a live calendar
// integration, and accepted once one exists.
func TestScheduleSettingsUpdate_AutoRequiresCalendar(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	d.PartnerIntegrations = &fakePartnerIntegrations{hasLiveCalendar: false}
	rec := httptest.NewRecorder()
	d.HandleUpdateScheduleSettings(rec, ctxReq(http.MethodPut, "/v1/schedule/settings", `{"slot_duration_minutes":30,"confirmation_mode":"auto"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 without a calendar: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleSettingsUpdate_AutoAllowedWithCalendar(t *testing.T) {
	fs := &fakeStore{}
	d, _ := depsFor(fs)
	d.PartnerIntegrations = &fakePartnerIntegrations{hasLiveCalendar: true}
	rec := httptest.NewRecorder()
	d.HandleUpdateScheduleSettings(rec, ctxReq(http.MethodPut, "/v1/schedule/settings", `{"slot_duration_minutes":30,"confirmation_mode":"auto"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 with a calendar connected: %s", rec.Code, rec.Body.String())
	}
	if fs.upserted == nil || fs.upserted.ConfirmationMode != "auto" {
		t.Fatalf("expected upserted confirmation_mode=auto, got %+v", fs.upserted)
	}
}

func TestScheduleExceptionCreate_OK(t *testing.T) {
	fs := &fakeStore{}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	body := `{"start_date":"2026-09-14","end_date":"2026-09-18","kind":"block","note":"out"}`
	d.HandleCreateException(rec, ctxReq(http.MethodPost, "/v1/schedule/availability/exceptions", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fs.createdException == nil || fs.createdException.Kind != "block" {
		t.Errorf("stored exception = %+v", fs.createdException)
	}
}

func TestScheduleGetAvailability_OK(t *testing.T) {
	fs := &fakeStore{windows: tueWindow(), settings: ScheduleSettings{SlotDurationMinutes: 30, ConfirmationMode: "human"}}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleGetAvailability(rec, ctxReq(http.MethodGet, "/v1/schedule/availability", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := body["windows"]; !ok {
		t.Errorf("response missing windows: %s", rec.Body.String())
	}
	if _, ok := body["settings"]; !ok {
		t.Errorf("response missing settings: %s", rec.Body.String())
	}
}

func TestScheduleGetAvailability_ForAnotherPartnerDeniedWithoutManage(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	d.HandleGetAvailability(rec, ctxReq(http.MethodGet, "/v1/schedule/availability?partner_id="+schedBookee, "", vCaller, vSlug, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleWindowDelete_OK(t *testing.T) {
	fs := &fakeStore{deleteN: 1}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodDelete, "/v1/schedule/availability/windows/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleDeleteWindow(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleWindowDelete_InvalidID(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodDelete, "/v1/schedule/availability/windows/not-a-uuid", "", vCaller, vSlug, map[string]string{"id": "not-a-uuid"})
	d.HandleDeleteWindow(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleWindowDelete_NotFoundIs404(t *testing.T) {
	fs := &fakeStore{deleteN: 0}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodDelete, "/v1/schedule/availability/windows/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleDeleteWindow(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleExceptionDelete_OK(t *testing.T) {
	fs := &fakeStore{deleteN: 1}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodDelete, "/v1/schedule/availability/exceptions/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleDeleteException(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleExceptionDelete_NotFoundIs404(t *testing.T) {
	fs := &fakeStore{deleteN: 0}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodDelete, "/v1/schedule/availability/exceptions/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleDeleteException(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleSettingsUpdate_OKAndRejectsBadConfirmationMode(t *testing.T) {
	fs := &fakeStore{}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleUpdateScheduleSettings(rec, ctxReq(http.MethodPut, "/v1/schedule/settings", `{"slot_duration_minutes":30,"confirmation_mode":"human"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if fs.upserted == nil || fs.upserted.ConfirmationMode != "human" {
		t.Errorf("upserted = %+v", fs.upserted)
	}

	rec2 := httptest.NewRecorder()
	d.HandleUpdateScheduleSettings(rec2, ctxReq(http.MethodPut, "/v1/schedule/settings", `{"slot_duration_minutes":30,"confirmation_mode":"telepathic"}`, vCaller, vSlug, nil))
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec2.Code, rec2.Body.String())
	}
}

// --- slots ---------------------------------------------------------------------

func TestScheduleListSlots_PaginatesWithLinkHeader(t *testing.T) {
	// 3 hourly slots, limit=2 → 2 returned + RFC 8288 rel=next (ADR-0139).
	fs := &fakeStore{windows: tueWindow()}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/schedule/partners/"+schedBookee+"/slots?from=2030-07-01&to=2030-07-08&limit=2", "", vCaller, vSlug,
		map[string]string{"partner_id": schedBookee})
	d.HandleListSlots(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var slots []Slot
	if err := json.Unmarshal(rec.Body.Bytes(), &slots); err != nil {
		t.Fatalf("body: %v", err)
	}
	if len(slots) != 2 {
		t.Fatalf("slots = %d, want 2", len(slots))
	}
	link := rec.Header().Get("Link")
	if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
		t.Errorf("Link header = %q", link)
	}
}

// A day with no windows computes zero slots — the wire body must still be the
// bare array "[]", not JSON null (a nil slice's zero value), or an ADR-0139
// list client that always json.Unmarshals into a slice breaks on the empty
// case (caught live: T68.05 in tests/e2e/68-schedule-spine.sh).
func TestScheduleListSlots_EmptyResultIsBareArrayNotNull(t *testing.T) {
	d, _ := depsFor(&fakeStore{}) // no windows configured
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/schedule/partners/"+schedBookee+"/slots?from=2030-07-01&to=2030-07-08", "", vCaller, vSlug,
		map[string]string{"partner_id": schedBookee})
	d.HandleListSlots(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != "[]" {
		t.Fatalf("body = %q, want the bare-array literal \"[]\"", got)
	}
}

func TestScheduleListSlots_RangeCapEnforced(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/schedule/partners/"+schedBookee+"/slots?from=2030-07-01&to=2030-12-31", "", vCaller, vSlug,
		map[string]string{"partner_id": schedBookee})
	d.HandleListSlots(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

// --- booking create -------------------------------------------------------------

func createBookingReq(body string) *http.Request {
	return ctxReq(http.MethodPost, "/v1/bookings", body, vCaller, vSlug, nil)
}

func TestBookingCreate_HoldOnFreeSlot(t *testing.T) {
	fs := &fakeStore{windows: tueWindow()}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	body := `{"bookee_partner_id":"` + schedBookee + `","starts_at":"2030-07-02T09:00:00Z","ends_at":"2030-07-02T10:00:00Z","purpose":"Kick-off\n\n- agenda item"}`
	d.HandleCreateBooking(rec, createBookingReq(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fs.createdBooking == nil || fs.createdBooking.BookerPartnerID != vCaller || fs.createdBooking.BookeePartnerID != schedBookee {
		t.Fatalf("stored booking = %+v", fs.createdBooking)
	}
	// The hold's inbox event targets the bookee and carries the purpose.
	if fs.createdEvent == nil || fs.createdEvent.EventType != "hold" || fs.createdEvent.RecipientPartnerID != schedBookee {
		t.Errorf("schedule event = %+v", fs.createdEvent)
	}
	if !strings.Contains(fs.createdEvent.Preview, "Kick-off") {
		t.Errorf("preview lost the purpose: %q", fs.createdEvent.Preview)
	}
}

func TestBookingCreate_RequiresPurpose(t *testing.T) {
	d, _ := depsFor(&fakeStore{windows: tueWindow()})
	rec := httptest.NewRecorder()
	body := `{"bookee_partner_id":"` + schedBookee + `","starts_at":"2030-07-02T09:00:00Z","ends_at":"2030-07-02T10:00:00Z","purpose":"  "}`
	d.HandleCreateBooking(rec, createBookingReq(body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingCreate_OutsideComputedSlotsRejected(t *testing.T) {
	// 09:30 is off-grid for a 60-min duration anchored at 09:00 (OQ1: grid
	// enforced at request time).
	d, _ := depsFor(&fakeStore{windows: tueWindow()})
	rec := httptest.NewRecorder()
	body := `{"bookee_partner_id":"` + schedBookee + `","starts_at":"2030-07-02T09:30:00Z","ends_at":"2030-07-02T10:30:00Z","purpose":"off grid"}`
	d.HandleCreateBooking(rec, createBookingReq(body))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingCreate_DoubleBookRejected(t *testing.T) {
	// The 09:00 slot is already held/confirmed (busy) → the same request 409s.
	fs := &fakeStore{
		windows: tueWindow(),
		busy:    []Slot{{StartsAt: "2030-07-02T09:00:00Z", EndsAt: "2030-07-02T10:00:00Z"}},
	}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	body := `{"bookee_partner_id":"` + schedBookee + `","starts_at":"2030-07-02T09:00:00Z","ends_at":"2030-07-02T10:00:00Z","purpose":"clash"}`
	d.HandleCreateBooking(rec, createBookingReq(body))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingCreate_SelfBookingRejected(t *testing.T) {
	d, _ := depsFor(&fakeStore{windows: tueWindow()})
	rec := httptest.NewRecorder()
	body := `{"bookee_partner_id":"` + vCaller + `","starts_at":"2030-07-02T09:00:00Z","ends_at":"2030-07-02T10:00:00Z","purpose":"me"}`
	d.HandleCreateBooking(rec, createBookingReq(body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingCreate_SourcePairMustBeTogether(t *testing.T) {
	d, _ := depsFor(&fakeStore{windows: tueWindow()})
	rec := httptest.NewRecorder()
	body := `{"bookee_partner_id":"` + schedBookee + `","starts_at":"2030-07-02T09:00:00Z","ends_at":"2030-07-02T10:00:00Z","purpose":"x","source_kind":"review"}`
	d.HandleCreateBooking(rec, createBookingReq(body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

// --- lifecycle -------------------------------------------------------------------

func decisionReq(action string) *http.Request {
	return ctxReq(http.MethodPost, "/v1/bookings/"+vUUID+"/"+action, "", vCaller, vSlug, map[string]string{"id": vUUID})
}

func decisionReqAs(action, caller string) *http.Request {
	return ctxReq(http.MethodPost, "/v1/bookings/"+vUUID+"/"+action, "", caller, vSlug, map[string]string{"id": vUUID})
}

func TestBookingConfirm_BookeeOnly(t *testing.T) {
	// The booker (caller) may SEE the booking but cannot confirm it.
	fs := &fakeStore{booking: holdBooking("hold"), transitionN: 1}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleConfirmBooking(rec, decisionReq("confirm"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("booker confirm = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingConfirm_ByBookeeResolvesInboxAndNotifiesBooker(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), transitionN: 1}
	d, ns := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleConfirmBooking(rec, decisionReqAs("confirm", schedBookee))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fs.transitionTo != "confirmed" {
		t.Errorf("transition = %q, want confirmed", fs.transitionTo)
	}
	if fs.transitionEv == nil || fs.transitionEv.RecipientPartnerID != schedBooker {
		t.Errorf("confirm event = %+v, want recipient booker", fs.transitionEv)
	}
	if len(ns.seenSubjects) != 1 || ns.seenSubjects[0] != vUUID {
		t.Errorf("inbox item not resolved: %v", ns.seenSubjects)
	}
}

func TestBookingConfirm_ConflictAtRecheck409(t *testing.T) {
	// The hold→confirm re-check (ADR-0162 §1): the slot was taken meanwhile.
	fs := &fakeStore{booking: holdBooking("hold"), conflict: true}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleConfirmBooking(rec, decisionReqAs("confirm", schedBookee))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if fs.transitionTo != "" {
		t.Errorf("conflicted confirm still transitioned to %q", fs.transitionTo)
	}
}

func TestBookingDecline_NotifiesBooker(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), transitionN: 1}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleDeclineBooking(rec, decisionReqAs("decline", schedBookee))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fs.transitionTo != "declined" || fs.transitionEv.RecipientPartnerID != schedBooker {
		t.Errorf("decline: to=%q event=%+v", fs.transitionTo, fs.transitionEv)
	}
}

func TestBookingCancel_EitherPartyNotifiesCounterparty(t *testing.T) {
	// Booker cancels a confirmed booking → bookee is notified (OQ3 symmetric
	// cancel, any time after confirm).
	fs := &fakeStore{booking: holdBooking("confirmed"), transitionN: 1}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleCancelBooking(rec, decisionReq("cancel"))
	if rec.Code != http.StatusOK {
		t.Fatalf("booker cancel = %d: %s", rec.Code, rec.Body.String())
	}
	if fs.transitionTo != "cancelled" || fs.transitionEv.RecipientPartnerID != schedBookee {
		t.Errorf("cancel: to=%q event=%+v", fs.transitionTo, fs.transitionEv)
	}

	// Bookee cancels → booker is notified.
	fs2 := &fakeStore{booking: holdBooking("confirmed"), transitionN: 1}
	d2, _ := depsFor(fs2)
	rec2 := httptest.NewRecorder()
	d2.HandleCancelBooking(rec2, decisionReqAs("cancel", schedBookee))
	if rec2.Code != http.StatusOK {
		t.Fatalf("bookee cancel = %d: %s", rec2.Code, rec2.Body.String())
	}
	if fs2.transitionEv.RecipientPartnerID != schedBooker {
		t.Errorf("bookee cancel notified %q, want booker", fs2.transitionEv.RecipientPartnerID)
	}
}

func TestBookingCancel_DeclinedBookingIs409(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("declined")}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleCancelBooking(rec, decisionReq("cancel"))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingConfirm_ExpiredHoldIs409(t *testing.T) {
	// Lazy expiry ran inside GetBooking — the handler sees status=expired.
	fs := &fakeStore{booking: holdBooking("expired")}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleConfirmBooking(rec, decisionReqAs("confirm", schedBookee))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

// --- list -------------------------------------------------------------------------

func TestBookingList_DefaultsToCallerInvolvement(t *testing.T) {
	fs := &fakeStore{list: []BookingSummary{holdBooking("hold")}}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleListBookings(rec, ctxReq(http.MethodGet, "/v1/bookings", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingList_FilterOnOthersNeedsReadPerm(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	d.HandleListBookings(rec, ctxReq(http.MethodGet, "/v1/bookings?bookee_partner="+schedBookee, "", vCaller, vSlug, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingList_PaginatesWithLinkHeader(t *testing.T) {
	list := make([]BookingSummary, 3)
	for i := range list {
		list[i] = holdBooking("hold")
	}
	fs := &fakeStore{list: list}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleListBookings(rec, ctxReq(http.MethodGet, "/v1/bookings?limit=2", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if link := rec.Header().Get("Link"); !strings.Contains(link, `rel="next"`) {
		t.Errorf("Link header = %q", link)
	}
}

// --- pgx sentinel plumbed through ---------------------------------------------

func TestBookingGet_AbsentIs404(t *testing.T) {
	fs := &fakeStore{getErr: pgx.ErrNoRows}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleGetBooking(rec, ctxReq(http.MethodGet, "/v1/bookings/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}
