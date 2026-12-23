// handlers_ics.go — HTTP handlers for the Schedule spine's ICS output
// (ADR-0162 §6, S3): the per-booking "add to calendar" download, the
// token-gated outbound feed, and self-serve feed-token management. Reuses
// S1's anchor-decides authz (authz.go) for the download; the feed route is
// deliberately outside authn.Middleware — the token IS the auth.
package schedule

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/ical"
)

// ScheduleFeedHostFrom names both the ical UID domain and the booking-detail
// link host. Configurable (WEB_PUBLIC_URL, stripped of scheme) — never
// hardcoded, so a single build serves every environment.
func ScheduleFeedHostFrom(webPublicURL string) string {
	h := strings.TrimPrefix(strings.TrimPrefix(webPublicURL, "https://"), "http://")
	return strings.TrimSuffix(h, "/")
}

// ScheduleFeedSchemeFrom reads the scheme WEB_PUBLIC_URL actually carries
// (ADR-0155: that scalar is the source of truth per environment — plain http
// in dev/acceptance, https in production) rather than hardcoding one scheme
// for every deployment. Defaults to https when no scheme is present.
func ScheduleFeedSchemeFrom(webPublicURL string) string {
	if strings.HasPrefix(webPublicURL, "http://") {
		return "http"
	}
	return "https"
}

// bookingTitle builds the calendar SUMMARY from both parties' display
// handles ("Sam / Kai Collective Meeting") rather than the freetext Purpose
// — found during the S6 walkthrough: a purpose like "just want to talk
// about X" makes an unreadable, sometimes awkward calendar-app title.
// Purpose still rides DESCRIPTION in full (icsBooking below). Missing
// handles fall back to the raw partner id rather than blocking the render.
func bookingTitle(b BookingSummary, handles map[string]string) string {
	booker := b.BookerPartnerID
	if h, ok := handles[b.BookerPartnerID]; ok {
		booker = h
	}
	bookee := b.BookeePartnerID
	if h, ok := handles[b.BookeePartnerID]; ok {
		bookee = h
	}
	return booker + " / " + bookee + " Collective Meeting"
}

// icsBooking adapts a gateway BookingSummary to ical.Booking, parsing the
// RFC3339 strings the store already normalizes to UTC.
func icsBooking(b BookingSummary, title string) (ical.Booking, error) {
	starts, err := time.Parse(time.RFC3339, b.StartsAt)
	if err != nil {
		return ical.Booking{}, fmt.Errorf("invalid starts_at: %w", err)
	}
	ends, err := time.Parse(time.RFC3339, b.EndsAt)
	if err != nil {
		return ical.Booking{}, fmt.Errorf("invalid ends_at: %w", err)
	}
	return ical.Booking{
		ID:       b.ID,
		Title:    title,
		StartsAt: starts,
		EndsAt:   ends,
		Status:   b.Status,
		Purpose:  b.Purpose,
	}, nil
}

// ---- GET /v1/bookings/{id}/ics --------------------------------------------

// HandleBookingICSDownload returns a single-VEVENT .ics for one booking — the
// day-one "add to calendar" export, available to booker and bookee alike
// under the exact same visibility gate as the booking detail view.
//
//	@Summary      Download booking as .ics
//	@Tags         schedule
//	@Produce      text/calendar
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Booking UUID"
//	@Success      200  {file}    file
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/bookings/{id}/ics [get]
func (d *Deps) HandleBookingICSDownload(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	bookingID := r.PathValue("id")
	if _, err := uuid.Parse(bookingID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid booking id"})
		return
	}
	b, ok := d.requireBookingVisible(w, r, d.newAuthz(r.Context(), collectiveID, callerID), bookingID)
	if !ok {
		return
	}
	// Best-effort: a failed handle lookup falls back to the raw partner id
	// (bookingTitle's own fallback) rather than blocking the download.
	handles, err := d.Store.PartnerDisplayNames(r.Context(), []string{b.BookerPartnerID, b.BookeePartnerID})
	if err != nil {
		d.Logger.Error("partner display name lookup failed", "err", err)
		handles = map[string]string{}
	}
	bk, err := icsBooking(b, bookingTitle(b, handles))
	if err != nil {
		d.Logger.Error("booking ics render failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "render failed"})
		return
	}
	raw := ical.Feed([]ical.Booking{bk}, d.FeedHost, time.Now())
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="booking-%s.ics"`, b.ID))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(raw))
}

// ---- GET /schedule/feed/{token}.ics (public, token-gated) ------------------

// HandleScheduleFeed serves a partner's confirmed + cancelled bookings over
// the fixed 60-day horizon (OQ4) as a public .ics feed. Not wrapped in
// authn.Middleware — the token is the only credential a calendar client
// presents, and it is treated as a bearer secret: hashed before lookup,
// never logged, and a miss/revoke both 404 identically (no oracle for
// "does this token exist").
//
//	@Summary      Outbound iCal feed
//	@Tags         schedule
//	@Produce      text/calendar
//	@Param        token  path      string  true  "Feed token"
//	@Success      200    {file}    file
//	@Failure      404    {object}  map[string]string
//	@Router       /schedule/feed/{token}.ics [get]
func (d *Deps) HandleScheduleFeed(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSuffix(r.PathValue("token"), ".ics")
	if raw == "" {
		http.NotFound(w, r)
		return
	}
	tok, err := d.Store.LookupFeedToken(r.Context(), hashFeedToken(raw))
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		d.Logger.Error("feed token lookup failed", "err", err)
		http.Error(w, "lookup failed", http.StatusInternalServerError)
		return
	}
	horizon := time.Now().UTC().AddDate(0, 0, scheduleFeedHorizonDays)
	bookings, err := d.Store.ListFeedBookings(r.Context(), tok.CollectiveID, tok.PartnerID, horizon)
	if err != nil {
		d.Logger.Error("feed bookings list failed", "token_id", tok.ID, "err", err)
		http.Error(w, "query failed", http.StatusInternalServerError)
		return
	}
	// One batched lookup across every booking in the feed rather than one
	// query per event — best-effort, same fallback-to-raw-id as the
	// per-booking download on a failed read.
	partnerIDs := make([]string, 0, len(bookings)*2)
	for _, b := range bookings {
		partnerIDs = append(partnerIDs, b.BookerPartnerID, b.BookeePartnerID)
	}
	handles, err := d.Store.PartnerDisplayNames(r.Context(), partnerIDs)
	if err != nil {
		d.Logger.Error("partner display name lookup failed", "err", err)
		handles = map[string]string{}
	}
	icsBookings := make([]ical.Booking, 0, len(bookings))
	for _, b := range bookings {
		bk, err := icsBooking(b, bookingTitle(b, handles))
		if err != nil {
			d.Logger.Error("feed booking render skipped", "booking_id", b.ID, "err", err)
			continue
		}
		icsBookings = append(icsBookings, bk)
	}
	body := ical.Feed(icsBookings, d.FeedHost, time.Now())
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="collective-schedule.ics"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}

// ---- Feed token management (authenticated, self-serve) ---------------------

// hashFeedToken is the one place a raw feed token touches sha256 — the same
// hash-then-compare-by-unique-column idiom used for partner PATs
// (services/registry/tokens.go): the token itself is never persisted or
// logged, only this hash.
func hashFeedToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// newRawFeedToken mints a 32-byte random token, hex-encoded — long enough
// that guessing is infeasible even without rate limiting, matching the
// registry PAT generator's entropy budget.
func newRawFeedToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// feedSubscribeURL builds the URL a calendar client subscribes to.
func (d *Deps) feedSubscribeURL(raw string) string {
	return d.FeedScheme + "://" + d.FeedHost + "/schedule/feed/" + raw + ".ics"
}

type feedTokenResponse struct {
	Status    string `json:"status"`
	FeedURL   string `json:"feed_url,omitempty"`
	Token     string `json:"token,omitempty"` // raw token; present only at create/rotate, once
	HasToken  bool   `json:"has_token"`
	CreatedAt string `json:"created_at,omitempty"`
}

// ---- POST /v1/schedule/feed-token -------------------------------------------

// HandleCreateFeedToken creates the caller's feed token if none is active
// yet, or returns the existing one's URL (without the raw value — a repeat
// POST is not a way to re-read a lost token; rotate is).
//
//	@Summary      Create (or fetch) feed token
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  feedTokenResponse
//	@Router       /v1/schedule/feed-token [post]
func (d *Deps) HandleCreateFeedToken(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	if _, err := d.Store.GetActiveFeedToken(r.Context(), collectiveID, callerID); err == nil {
		// Already has one — the raw value is not recoverable from the stored
		// hash, so a repeat create reports status only; rotate is the way to
		// get a fresh URL.
		httpx.RespondJSON(w, http.StatusOK, feedTokenResponse{Status: "ok", HasToken: true})
		return
	} else if !errors.Is(err, pgx.ErrNoRows) {
		d.Logger.Error("feed token lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	raw, err := newRawFeedToken()
	if err != nil {
		d.Logger.Error("feed token generation failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "token generation failed"})
		return
	}
	if _, err := d.Store.CreateFeedToken(r.Context(), collectiveID, callerID, hashFeedToken(raw)); err != nil {
		d.Logger.Error("feed token create failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, feedTokenResponse{
		Status:   "ok",
		HasToken: true,
		Token:    raw,
		FeedURL:  d.feedSubscribeURL(raw),
	})
}

// ---- POST /v1/schedule/feed-token/rotate ------------------------------------

// HandleRotateFeedToken revokes the caller's current token (if any) and
// issues a new one in the same transaction — the old feed URL 404s on its
// very next fetch (OQ5: no grace period).
//
//	@Summary      Rotate feed token
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  feedTokenResponse
//	@Router       /v1/schedule/feed-token/rotate [post]
func (d *Deps) HandleRotateFeedToken(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	raw, err := newRawFeedToken()
	if err != nil {
		d.Logger.Error("feed token generation failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "token generation failed"})
		return
	}
	if _, err := d.Store.RotateFeedToken(r.Context(), collectiveID, callerID, hashFeedToken(raw)); err != nil {
		d.Logger.Error("feed token rotate failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "rotate failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, feedTokenResponse{
		Status:   "ok",
		HasToken: true,
		Token:    raw,
		FeedURL:  d.feedSubscribeURL(raw),
	})
}

// ---- GET /v1/schedule/feed-token ---------------------------------------------

// HandleGetFeedToken reports whether the caller has an active feed token and,
// if so, its subscribe URL — never the raw token (only ever returned once, at
// creation/rotation time).
//
//	@Summary      Get feed token status
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  feedTokenResponse
//	@Router       /v1/schedule/feed-token [get]
func (d *Deps) HandleGetFeedToken(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	_, err := d.Store.GetActiveFeedToken(r.Context(), collectiveID, callerID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusOK, feedTokenResponse{Status: "ok", HasToken: false})
		return
	}
	if err != nil {
		d.Logger.Error("feed token lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	// The URL's token segment is not reconstructable from the hash — only
	// "you have one configured" is reportable without the raw value.
	httpx.RespondJSON(w, http.StatusOK, feedTokenResponse{Status: "ok", HasToken: true})
}
