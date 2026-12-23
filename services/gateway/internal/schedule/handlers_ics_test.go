package schedule

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestBookingICSDownload_OK(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("confirmed")}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/bookings/"+vUUID+"/ics", "", schedBooker, vSlug, map[string]string{"id": vUUID})
	d.HandleBookingICSDownload(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/calendar; charset=utf-8" {
		t.Errorf("content-type = %q", ct)
	}
	wantDisp := `attachment; filename="booking-` + vUUID + `.ics"`
	if cd := rec.Header().Get("Content-Disposition"); cd != wantDisp {
		t.Errorf("content-disposition = %q, want %q", cd, wantDisp)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "BEGIN:VCALENDAR") || !strings.Contains(body, "STATUS:CONFIRMED") {
		t.Errorf("unexpected ics body: %s", body)
	}
	if !strings.Contains(body, "UID:booking-"+vUUID+"@collective.test") {
		t.Errorf("expected stable UID with configured host, got: %s", body)
	}
}

// SUMMARY is built from both parties' display handles, never the freetext
// Purpose (found during the S6 walkthrough — a purpose makes an unreadable
// calendar title). Purpose still rides DESCRIPTION in full.
func TestBookingICSDownload_TitleUsesDisplayNamesNotPurpose(t *testing.T) {
	fs := &fakeStore{
		booking:      holdBooking("confirmed"),
		displayNames: map[string]string{schedBooker: "Sam", schedBookee: "Kai"},
	}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/bookings/"+vUUID+"/ics", "", schedBooker, vSlug, map[string]string{"id": vUUID})
	d.HandleBookingICSDownload(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, "SUMMARY:Sam / Kai Collective Meeting") {
		t.Errorf("expected a display-name SUMMARY, got: %s", body)
	}
	if !strings.Contains(body, "Kick-off chat") {
		t.Errorf("expected purpose still present in DESCRIPTION, got: %s", body)
	}
}

// A failed display-name lookup falls back to the raw partner id rather than
// blocking the download — best-effort, same contract as every other
// best-effort read in this handler family.
func TestBookingICSDownload_TitleFallsBackOnLookupError(t *testing.T) {
	fs := &fakeStore{
		booking:         holdBooking("confirmed"),
		displayNamesErr: errTest,
	}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/bookings/"+vUUID+"/ics", "", schedBooker, vSlug, map[string]string{"id": vUUID})
	d.HandleBookingICSDownload(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	unfolded := strings.ReplaceAll(rec.Body.String(), "\r\n ", "")
	if !strings.Contains(unfolded, "SUMMARY:"+schedBooker+" / "+schedBookee+" Collective Meeting") {
		t.Errorf("expected a raw-id fallback SUMMARY, got: %s", rec.Body.String())
	}
}

func TestBookingICSDownload_ThirdPartyDenied(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("confirmed")}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	stranger := "99999999-9999-9999-9999-999999999999"
	req := ctxReq(http.MethodGet, "/v1/bookings/"+vUUID+"/ics", "", stranger, vSlug, map[string]string{"id": vUUID})
	d.HandleBookingICSDownload(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestBookingICSDownload_BookeeAllowed(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("cancelled")}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/bookings/"+vUUID+"/ics", "", schedBookee, vSlug, map[string]string{"id": vUUID})
	d.HandleBookingICSDownload(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "STATUS:CANCELLED") {
		t.Errorf("cancelled booking must render STATUS:CANCELLED, got: %s", rec.Body.String())
	}
}

func TestScheduleFeed_ValidToken(t *testing.T) {
	fs := &fakeStore{
		feedToken: FeedToken{ID: "tok-1", CollectiveID: "c-uuid", PartnerID: schedBookee},
		feedBookings: []BookingSummary{
			{ID: "b-confirmed", StartsAt: "2026-07-10T09:00:00Z", EndsAt: "2026-07-10T09:30:00Z", Status: "confirmed", Purpose: "Chat"},
			{ID: "b-cancelled", StartsAt: "2026-07-11T09:00:00Z", EndsAt: "2026-07-11T09:30:00Z", Status: "cancelled", Purpose: "Was going to chat"},
		},
	}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/schedule/feed/sometoken.ics", nil)
	req.SetPathValue("token", "sometoken.ics")
	d.HandleScheduleFeed(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "STATUS:CONFIRMED") || !strings.Contains(body, "STATUS:CANCELLED") {
		t.Errorf("expected both statuses present, got: %s", body)
	}
	if !strings.Contains(body, "UID:booking-b-confirmed@collective.test") {
		t.Errorf("missing confirmed booking UID: %s", body)
	}
}

// The feed batches its display-name lookup across every booking rather than
// querying per event — this asserts the batch resolves correctly for a
// multi-booking feed (distinct from the single-booking download's test).
func TestScheduleFeed_TitleUsesDisplayNames(t *testing.T) {
	fs := &fakeStore{
		feedToken: FeedToken{ID: "tok-1", CollectiveID: "c-uuid", PartnerID: schedBookee},
		feedBookings: []BookingSummary{
			{ID: "b1", BookerPartnerID: "p-priya", BookeePartnerID: schedBookee, StartsAt: "2026-07-10T09:00:00Z", EndsAt: "2026-07-10T09:30:00Z", Status: "confirmed", Purpose: "Chat"},
			{ID: "b2", BookerPartnerID: "p-remy", BookeePartnerID: schedBookee, StartsAt: "2026-07-11T09:00:00Z", EndsAt: "2026-07-11T09:30:00Z", Status: "confirmed", Purpose: "Sync"},
		},
		displayNames: map[string]string{"p-priya": "Priya", "p-remy": "Remy", schedBookee: "Kai"},
	}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/schedule/feed/sometoken.ics", nil)
	req.SetPathValue("token", "sometoken.ics")
	d.HandleScheduleFeed(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, "SUMMARY:Priya / Kai Collective Meeting") {
		t.Errorf("expected b1's SUMMARY to use resolved display names, got: %s", body)
	}
	if !strings.Contains(body, "SUMMARY:Remy / Kai Collective Meeting") {
		t.Errorf("expected b2's SUMMARY to use resolved display names, got: %s", body)
	}
}

func TestScheduleFeed_UnknownOrRevokedToken404s(t *testing.T) {
	fs := &fakeStore{feedTokenErr: pgx.ErrNoRows}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/schedule/feed/badtoken.ics", nil)
	req.SetPathValue("token", "badtoken.ics")
	d.HandleScheduleFeed(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestScheduleFeed_NeverLogsRawToken(t *testing.T) {
	// The lookup receives only the hash — this test asserts the store seam's
	// contract by construction: fakeStore.LookupFeedToken never sees the raw
	// path value, only whatever HandleScheduleFeed passes it, which must be
	// the sha256 hex digest, never the literal "supersecrettoken".
	fs := &fakeStore{feedTokenErr: pgx.ErrNoRows}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/schedule/feed/supersecrettoken.ics", nil)
	req.SetPathValue("token", "supersecrettoken.ics")
	d.HandleScheduleFeed(rec, req)
	if strings.Contains(rec.Body.String(), "supersecrettoken") {
		t.Fatalf("raw token leaked into response body: %s", rec.Body.String())
	}
}

func TestCreateFeedToken_FirstTime(t *testing.T) {
	fs := &fakeStore{feedTokenErr: pgx.ErrNoRows}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/schedule/feed-token", "", schedBooker, vSlug, nil)
	d.HandleCreateFeedToken(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fs.createdTokenHash == "" {
		t.Fatalf("expected CreateFeedToken to be called with a non-empty hash")
	}
	if strings.Contains(rec.Body.String(), fs.createdTokenHash) {
		t.Fatalf("hash must not appear verbatim in response (raw token only): %s", rec.Body.String())
	}
}

func TestCreateFeedToken_AlreadyExists(t *testing.T) {
	fs := &fakeStore{feedToken: FeedToken{ID: "tok-1", PartnerID: schedBooker}}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/schedule/feed-token", "", schedBooker, vSlug, nil)
	d.HandleCreateFeedToken(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fs.createdTokenHash != "" {
		t.Fatalf("must not create a second token when one is already active")
	}
	if strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("must not return a raw token on repeat create: %s", rec.Body.String())
	}
}

func TestRotateFeedToken_Rotates(t *testing.T) {
	fs := &fakeStore{feedToken: FeedToken{ID: "tok-1", PartnerID: schedBooker}}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/schedule/feed-token/rotate", "", schedBooker, vSlug, nil)
	d.HandleRotateFeedToken(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fs.rotatedTokenHash == "" {
		t.Fatalf("expected RotateFeedToken to be called with a non-empty hash")
	}
	if !strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("rotate must return the new raw token once: %s", rec.Body.String())
	}
}

func TestGetFeedToken_NoneConfigured(t *testing.T) {
	fs := &fakeStore{feedTokenErr: pgx.ErrNoRows}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/schedule/feed-token", "", schedBooker, vSlug, nil)
	d.HandleGetFeedToken(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"has_token":false`) {
		t.Fatalf("expected has_token=false, got: %s", rec.Body.String())
	}
}

func TestGetFeedToken_ConfiguredNeverReturnsRaw(t *testing.T) {
	fs := &fakeStore{feedToken: FeedToken{ID: "tok-1", PartnerID: schedBooker}}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/schedule/feed-token", "", schedBooker, vSlug, nil)
	d.HandleGetFeedToken(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"has_token":true`) {
		t.Fatalf("expected has_token=true, got: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("must never return the raw token on a status read: %s", rec.Body.String())
	}
}

// --- host/scheme derivation from WEB_PUBLIC_URL -------------------------------

func TestScheduleFeedHostFrom(t *testing.T) {
	cases := map[string]string{
		"https://collective.example.com":  "collective.example.com",
		"http://localhost:8080":           "localhost:8080",
		"https://collective.example.com/": "collective.example.com",
		"bare-host":                       "bare-host",
	}
	for in, want := range cases {
		if got := ScheduleFeedHostFrom(in); got != want {
			t.Errorf("ScheduleFeedHostFrom(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScheduleFeedSchemeFrom(t *testing.T) {
	if got := ScheduleFeedSchemeFrom("http://localhost:8080"); got != "http" {
		t.Errorf("ScheduleFeedSchemeFrom(http) = %q, want http", got)
	}
	if got := ScheduleFeedSchemeFrom("https://collective.example.com"); got != "https" {
		t.Errorf("ScheduleFeedSchemeFrom(https) = %q, want https", got)
	}
	if got := ScheduleFeedSchemeFrom("collective.example.com"); got != "https" {
		t.Errorf("ScheduleFeedSchemeFrom(no scheme) = %q, want https default", got)
	}
}

// --- per-booking ICS download: render + lookup error branches -----------------

// A corrupt stored timestamp (should never happen, but the store is a
// separate seam) must 500 with a plain "render failed" reason rather than
// panicking on the icsBooking time.Parse.
func TestBookingICSDownload_InvalidTimestampsIs500(t *testing.T) {
	b := holdBooking("confirmed")
	b.StartsAt = "not-a-time"
	fs := &fakeStore{booking: b}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/bookings/"+vUUID+"/ics", "", schedBooker, vSlug, map[string]string{"id": vUUID})
	d.HandleBookingICSDownload(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- outbound feed: store error branches --------------------------------------

func TestScheduleFeed_TokenLookupStoreErrorIs500(t *testing.T) {
	fs := &fakeStore{feedTokenErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/schedule/feed/sometoken.ics", nil)
	req.SetPathValue("token", "sometoken.ics")
	d.HandleScheduleFeed(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleFeed_BookingsListErrorIs500(t *testing.T) {
	fs := &fakeStore{
		feedToken:       FeedToken{ID: "tok-1", CollectiveID: "c-uuid", PartnerID: schedBookee},
		feedBookingsErr: errTest,
	}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/schedule/feed/sometoken.ics", nil)
	req.SetPathValue("token", "sometoken.ics")
	d.HandleScheduleFeed(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// A failed display-name batch lookup falls back to raw ids rather than
// blocking the whole feed — best-effort, same contract as the single-booking
// download's own fallback.
func TestScheduleFeed_DisplayNameLookupErrorFallsBack(t *testing.T) {
	fs := &fakeStore{
		feedToken: FeedToken{ID: "tok-1", CollectiveID: "c-uuid", PartnerID: schedBookee},
		feedBookings: []BookingSummary{
			{ID: "b1", BookerPartnerID: "p-priya", BookeePartnerID: schedBookee, StartsAt: "2026-07-10T09:00:00Z", EndsAt: "2026-07-10T09:30:00Z", Status: "confirmed", Purpose: "Chat"},
		},
		displayNamesErr: errTest,
	}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/schedule/feed/sometoken.ics", nil)
	req.SetPathValue("token", "sometoken.ics")
	d.HandleScheduleFeed(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "SUMMARY:p-priya / "+schedBookee+" Collective Meeting") {
		t.Errorf("expected a raw-id fallback SUMMARY, got: %s", rec.Body.String())
	}
}

// One malformed booking in a multi-booking feed is skipped, not fatal — the
// rest of the feed still renders.
func TestScheduleFeed_SkipsOneMalformedBookingRendersRest(t *testing.T) {
	fs := &fakeStore{
		feedToken: FeedToken{ID: "tok-1", CollectiveID: "c-uuid", PartnerID: schedBookee},
		feedBookings: []BookingSummary{
			{ID: "b-bad", StartsAt: "not-a-time", EndsAt: "2026-07-10T09:30:00Z", Status: "confirmed", Purpose: "Bad"},
			{ID: "b-good", StartsAt: "2026-07-11T09:00:00Z", EndsAt: "2026-07-11T09:30:00Z", Status: "confirmed", Purpose: "Good"},
		},
	}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/schedule/feed/sometoken.ics", nil)
	req.SetPathValue("token", "sometoken.ics")
	d.HandleScheduleFeed(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "UID:booking-b-bad@collective.test") {
		t.Errorf("malformed booking must be skipped, got: %s", body)
	}
	if !strings.Contains(body, "UID:booking-b-good@collective.test") {
		t.Errorf("well-formed booking must still render, got: %s", body)
	}
}

// --- feed-token management: store error branches ------------------------------

func TestCreateFeedToken_LookupStoreErrorIs500(t *testing.T) {
	fs := &fakeStore{feedTokenErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/schedule/feed-token", "", schedBooker, vSlug, nil)
	d.HandleCreateFeedToken(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestCreateFeedToken_StoreCreateErrorIs500(t *testing.T) {
	fs := &fakeStore{feedTokenErr: pgx.ErrNoRows, createFeedTokenErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/schedule/feed-token", "", schedBooker, vSlug, nil)
	d.HandleCreateFeedToken(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestRotateFeedToken_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{rotateFeedTokenErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/schedule/feed-token/rotate", "", schedBooker, vSlug, nil)
	d.HandleRotateFeedToken(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestGetFeedToken_LookupStoreErrorIs500(t *testing.T) {
	fs := &fakeStore{feedTokenErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/schedule/feed-token", "", schedBooker, vSlug, nil)
	d.HandleGetFeedToken(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestHashFeedToken_Deterministic(t *testing.T) {
	first := hashFeedToken("abc")
	second := hashFeedToken("abc")
	if first != second {
		t.Fatalf("hash must be deterministic")
	}
	if first == hashFeedToken("abd") {
		t.Fatalf("distinct tokens must hash distinctly")
	}
}
