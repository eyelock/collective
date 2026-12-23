package schedule

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ADR-0162 §3: the anchor decides. Linked booking → source-collaboration
// parties; unlinked → booker + bookee only (ADR-0099); invisible → 404;
// visible-but-unwritable → 403 with a plain-language reason.

// strangerBooking is a booking the test caller is NOT a party to.
func strangerBooking(sourceKind, sourceID string) BookingSummary {
	return BookingSummary{
		ID: vUUID, BookerPartnerID: authzStranger, BookeePartnerID: schedBookee,
		StartsAt: "2026-07-07T09:00:00Z", EndsAt: "2026-07-07T10:00:00Z",
		Status: "hold", Purpose: "private", SourceKind: sourceKind, SourceID: sourceID,
	}
}

func getBookingReq(caller string) *http.Request {
	return ctxReq(http.MethodGet, "/v1/bookings/"+vUUID, "", caller, vSlug, map[string]string{"id": vUUID})
}

func TestScheduleAuthz_UnlinkedBooking_StrangerGets404(t *testing.T) {
	fs := &fakeStore{booking: strangerBooking("", "")}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleGetBooking(rec, getBookingReq(vCaller))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("stranger GET = %d, want 404 (silent denial): %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleAuthz_UnlinkedBooking_PartiesSee(t *testing.T) {
	for _, caller := range []string{authzStranger /* booker */, schedBookee /* bookee */} {
		fs := &fakeStore{booking: strangerBooking("", "")}
		d, _ := depsFor(fs)
		rec := httptest.NewRecorder()
		d.HandleGetBooking(rec, getBookingReq(caller))
		if rec.Code != http.StatusOK {
			t.Fatalf("party %s GET = %d, want 200: %s", caller, rec.Code, rec.Body.String())
		}
	}
}

func TestScheduleAuthz_LinkedBooking_SourcePartySees(t *testing.T) {
	// The caller is neither booker nor bookee but IS a party to the linked
	// review — the anchor admits them.
	fs := &fakeStore{booking: strangerBooking("review", authzSource)}
	d, _ := depsFor(fs)
	d.Parties = &fakePartyChecker{parties: map[string][]string{
		"review|" + authzSource: {vCaller},
	}}
	rec := httptest.NewRecorder()
	d.HandleGetBooking(rec, getBookingReq(vCaller))
	if rec.Code != http.StatusOK {
		t.Fatalf("source party GET = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleAuthz_LinkedBooking_NonPartyGets404(t *testing.T) {
	fs := &fakeStore{booking: strangerBooking("review", authzSource)}
	d, _ := depsFor(fs)
	d.Parties = &fakePartyChecker{parties: map[string][]string{
		"review|" + authzSource: {authzStranger},
	}}
	rec := httptest.NewRecorder()
	d.HandleGetBooking(rec, getBookingReq(vCaller))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-party GET = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleAuthz_SourceParty_SeesButCannotDecide(t *testing.T) {
	// A source party can SEE the linked booking, but deciding a hold is the
	// bookee's move alone — visible-but-unwritable is a plain-language 403.
	fs := &fakeStore{booking: strangerBooking("review", authzSource)}
	d, _ := depsFor(fs)
	d.Parties = &fakePartyChecker{parties: map[string][]string{
		"review|" + authzSource: {vCaller},
	}}
	rec := httptest.NewRecorder()
	d.HandleConfirmBooking(rec, decisionReq("confirm"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("source-party confirm = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "schedule:") {
		t.Errorf("denial leaked a permission slug: %s", rec.Body.String())
	}
}

func TestScheduleAuthz_ReadOverride_AdminSees(t *testing.T) {
	// schedule:read at collective scope is the admin-override path.
	fs := &fakeStore{booking: strangerBooking("", "")}
	d, _ := depsFor(fs)
	d.Perms = &fakePermissionChecker{allowed: map[string]bool{
		permScheduleRead + "|collective|c-uuid": true,
	}}
	rec := httptest.NewRecorder()
	d.HandleGetBooking(rec, getBookingReq(vCaller))
	if rec.Code != http.StatusOK {
		t.Fatalf("schedule:read GET = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleAuthz_WriteOverride_AdminPassesGateButCancelStaysPersonal(t *testing.T) {
	// schedule:manage at collective scope satisfies canWriteBooking's admin
	// override (requireBookingWrite lets the admin through) — but cancel is
	// symmetric-and-personal on top of that anchor gate, so the admin still
	// gets turned away by the handler's own booker/bookee-only check.
	fs := &fakeStore{booking: strangerBooking("", "")}
	d, _ := depsFor(fs)
	d.Perms = &fakePermissionChecker{allowed: map[string]bool{
		permScheduleManage + "|collective|c-uuid": true,
		permScheduleRead + "|collective|c-uuid":   true,
	}}
	rec := httptest.NewRecorder()
	d.HandleCancelBooking(rec, decisionReq("cancel"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("admin-override cancel = %d, want 403 (anchor passes, personal-only check still denies): %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "only the booker or bookee") {
		t.Errorf("expected personal-only denial reason, got: %s", rec.Body.String())
	}
}

func TestScheduleAuthz_PermissionCheckErrorIsFiveHundred(t *testing.T) {
	// hasCollectivePerm surfacing a registry error must not panic or leak a
	// silent 404 — it's a genuine 500, distinct from "denied".
	fs := &fakeStore{booking: strangerBooking("", "")}
	d, _ := depsFor(fs)
	d.Perms = &fakePermissionChecker{err: errors.New("registry unreachable")}
	rec := httptest.NewRecorder()
	d.HandleGetBooking(rec, getBookingReq(vCaller))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("perm-check error GET = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleAuthz_PartyCheckErrorIsFiveHundred(t *testing.T) {
	// isSourceParty surfacing an error on a linked booking must 500, not 404.
	fs := &fakeStore{booking: strangerBooking("review", authzSource)}
	d, _ := depsFor(fs)
	d.Parties = &fakePartyChecker{err: errors.New("party resolver unreachable")}
	rec := httptest.NewRecorder()
	d.HandleGetBooking(rec, getBookingReq(vCaller))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("party-check error GET = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// TestScheduleAuthz_GetBookingStoreErrorIsFiveHundred proves a genuine store
// failure (distinct from pgx.ErrNoRows's silent-denial 404) surfaces as a
// 500 from requireBookingVisible's own lookup branch.
func TestScheduleAuthz_GetBookingStoreErrorIsFiveHundred(t *testing.T) {
	fs := &fakeStore{getErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleGetBooking(rec, getBookingReq(vCaller))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("store-error GET = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// permCheckerErrsOnManage grants the read override but errors on the manage
// override — the only way to reach requireBookingWrite's own error branch
// (canWriteBooking erroring) without also tripping requireBookingVisible's
// earlier one first, since both branches would otherwise share one generic
// "the permission checker errored" fake and short-circuit at the read gate.
type permCheckerErrsOnManage struct{}

func (permCheckerErrsOnManage) HasPermission(_ context.Context, _, _, permission, _, _ string) (bool, error) {
	if permission == permScheduleManage {
		return false, errTest
	}
	return true, nil
}

func TestScheduleAuthz_WriteCheckErrorIsFiveHundred(t *testing.T) {
	// Unlinked booking, stranger caller: canSeeBooking is admitted via the
	// read override (no error); canWriteBooking then reaches its own
	// hasCollectivePerm(manage) call and errors — requireBookingWrite's own
	// "booking write check failed" branch, not requireBookingVisible's.
	fs := &fakeStore{booking: strangerBooking("", "")}
	d, _ := depsFor(fs)
	d.Perms = permCheckerErrsOnManage{}
	rec := httptest.NewRecorder()
	d.HandleConfirmBooking(rec, decisionReq("confirm"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("write-check error confirm = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}
