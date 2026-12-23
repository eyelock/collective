package schedule

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// handlers_errors_test.go closes the store/dependency error-branch gaps left
// by handlers_test.go's happy/denial-path coverage — every "X failed" 500
// this file's handlers can produce from a faked store or notifier error.

// --- availabilityTarget: the schedule:manage override's own error branch -----

func TestAvailabilityTarget_ManageCheckErrorIs500(t *testing.T) {
	// Targeting someone else's availability routes through
	// canManageAvailability's hasCollectivePerm(manage) call — a registry
	// error there must 500, not silently deny or panic.
	d, _ := depsFor(&fakeStore{})
	d.Perms = &fakePermissionChecker{err: errTest}
	rec := httptest.NewRecorder()
	d.HandleGetAvailability(rec, ctxReq(http.MethodGet, "/v1/schedule/availability?partner_id="+schedBookee, "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- availability CRUD read/write error branches ------------------------------

func TestScheduleGetAvailability_WindowsListErrorIs500(t *testing.T) {
	fs := &fakeStore{windowsErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleGetAvailability(rec, ctxReq(http.MethodGet, "/v1/schedule/availability", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleGetAvailability_ExceptionsListErrorIs500(t *testing.T) {
	fs := &fakeStore{exceptionsErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleGetAvailability(rec, ctxReq(http.MethodGet, "/v1/schedule/availability", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleGetAvailability_SettingsReadErrorIs500(t *testing.T) {
	fs := &fakeStore{settingsErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleGetAvailability(rec, ctxReq(http.MethodGet, "/v1/schedule/availability", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleWindowCreate_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{createWindowErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	body := `{"weekday":2,"start_time":"09:00","end_time":"12:00","timezone":"UTC"}`
	d.HandleCreateWindow(rec, ctxReq(http.MethodPost, "/v1/schedule/availability/windows", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleWindowDelete_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{deleteWindowErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodDelete, "/v1/schedule/availability/windows/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleDeleteWindow(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleExceptionCreate_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{createExceptionErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	body := `{"start_date":"2026-09-14","end_date":"2026-09-18","kind":"block"}`
	d.HandleCreateException(rec, ctxReq(http.MethodPost, "/v1/schedule/availability/exceptions", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleExceptionDelete_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{deleteExceptionErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodDelete, "/v1/schedule/availability/exceptions/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleDeleteException(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- schedule settings: the "auto" notch's calendar-check error branch --------

func TestScheduleSettingsUpdate_AutoCalendarCheckErrorIs500(t *testing.T) {
	fs := &fakeStore{}
	d, _ := depsFor(fs)
	d.PartnerIntegrations = &fakePartnerIntegrations{hasLiveCalendarErr: errTest}
	rec := httptest.NewRecorder()
	d.HandleUpdateScheduleSettings(rec, ctxReq(http.MethodPut, "/v1/schedule/settings",
		`{"slot_duration_minutes":30,"confirmation_mode":"auto"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleSettingsUpdate_UpsertErrorIs500(t *testing.T) {
	fs := &fakeStore{upsertSettingsErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleUpdateScheduleSettings(rec, ctxReq(http.MethodPut, "/v1/schedule/settings",
		`{"slot_duration_minutes":30,"confirmation_mode":"human"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- slots: computeFreeSlots error path ---------------------------------------

func TestScheduleListSlots_ComputeErrorIs500(t *testing.T) {
	fs := &fakeStore{windowsErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/schedule/partners/"+schedBookee+"/slots?from=2030-07-01&to=2030-07-08", "", vCaller, vSlug,
		map[string]string{"partner_id": schedBookee})
	d.HandleListSlots(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- booking create: source_kind vocabulary + downstream error branches ------

func TestBookingCreate_RejectsUnknownSourceKind(t *testing.T) {
	d, _ := depsFor(&fakeStore{windows: tueWindow()})
	rec := httptest.NewRecorder()
	body := `{"bookee_partner_id":"` + schedBookee + `","starts_at":"2030-07-02T09:00:00Z","ends_at":"2030-07-02T10:00:00Z","purpose":"x","source_kind":"not-a-kind","source_id":"` + vUUID + `"}`
	d.HandleCreateBooking(rec, createBookingReq(body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingCreate_SlotValidationErrorIs500(t *testing.T) {
	fs := &fakeStore{windowsErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	body := `{"bookee_partner_id":"` + schedBookee + `","starts_at":"2030-07-02T09:00:00Z","ends_at":"2030-07-02T10:00:00Z","purpose":"x"}`
	d.HandleCreateBooking(rec, createBookingReq(body))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingCreate_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{windows: tueWindow(), createBookingErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	body := `{"bookee_partner_id":"` + schedBookee + `","starts_at":"2030-07-02T09:00:00Z","ends_at":"2030-07-02T10:00:00Z","purpose":"x"}`
	d.HandleCreateBooking(rec, createBookingReq(body))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- booking list: permission-check + store error branches --------------------

func TestBookingList_FilterOnOthersPermissionCheckErrorIs500(t *testing.T) {
	fs := &fakeStore{}
	d, _ := depsFor(fs)
	d.Perms = &fakePermissionChecker{err: errTest}
	rec := httptest.NewRecorder()
	d.HandleListBookings(rec, ctxReq(http.MethodGet, "/v1/bookings?bookee_partner="+schedBookee, "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingList_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{listBookingsErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleListBookings(rec, ctxReq(http.MethodGet, "/v1/bookings", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- hold decision (confirm/decline): re-check, transition, inbox errors -----

func TestBookingConfirm_ConflictRecheckErrorIs500(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), bookingConflictErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleConfirmBooking(rec, decisionReqAs("confirm", schedBookee))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingConfirm_TransitionErrorIs500(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), transitionErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleConfirmBooking(rec, decisionReqAs("confirm", schedBookee))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// A failed inbox-resolve is logged, not fatal — the decision itself already
// committed and must not be undone by a notifications-store hiccup.
func TestBookingConfirm_InboxResolveErrorStillOK(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), transitionN: 1}
	d, ns := depsFor(fs)
	ns.markSeenErr = errTest
	rec := httptest.NewRecorder()
	d.HandleConfirmBooking(rec, decisionReqAs("confirm", schedBookee))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (inbox-resolve failure is best-effort): %s", rec.Code, rec.Body.String())
	}
}

// --- cancel: transition error + hold-status inbox resolution -----------------

func TestBookingCancel_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("confirmed"), transitionErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleCancelBooking(rec, decisionReq("cancel"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// A cancelled HOLD (as opposed to a cancelled confirmed booking) also
// resolves the bookee's inbox item — it no longer needs their attention.
func TestBookingCancel_OfAHoldResolvesInbox(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), transitionN: 1}
	d, ns := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleCancelBooking(rec, decisionReq("cancel"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(ns.seenSubjects) != 1 || ns.seenSubjects[0] != vUUID {
		t.Fatalf("expected the hold's inbox item resolved on cancel, got %+v", ns.seenSubjects)
	}
}
