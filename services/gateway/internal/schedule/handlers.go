// handlers.go — HTTP handlers for the Schedule domain (ADR-0162 S1):
// availability CRUD, bookable-slot computation, and the booking lifecycle
// (hold → confirmed | declined | expired | cancelled). API-only in this slice.
package schedule

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
)

// buildBookingEventPayload is the booking outbox payload (audit trail; the
// logger skips unknown event types by design — notification fan-out rides
// schedule_events, not interactions).
func buildBookingEventPayload(outboxID, collectiveID, bookingID, actorPartnerID string) []byte {
	payload, _ := json.Marshal(map[string]any{
		"outbox_id":     outboxID,
		"collective_id": collectiveID,
		"booking_id":    bookingID,
		"actor_partner": actorPartnerID,
		"occurred_at":   time.Now().UTC().Format(time.RFC3339Nano),
	})
	return payload
}

// callerIDs resolves caller identity + collective UUID, writing the error
// response itself. ok=false means the response is already written.
func (d *Deps) callerIDs(w http.ResponseWriter, r *http.Request) (callerID, collectiveID string, ok bool) {
	callerID = authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return "", "", false
	}
	collectiveID = collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return "", "", false
	}
	return callerID, collectiveID, true
}

// availabilityTarget resolves whose availability a CRUD call targets: the
// caller by default, or ?partner_id= under the schedule:manage override.
// Writes the 403 itself when the override is denied.
func (d *Deps) availabilityTarget(w http.ResponseWriter, r *http.Request, a *authz) (string, bool) {
	target := strings.TrimSpace(r.URL.Query().Get("partner_id"))
	if target == "" {
		return a.callerID, true
	}
	if _, err := uuid.Parse(target); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid partner_id"})
		return "", false
	}
	allowed, err := a.canManageAvailability(r.Context(), target)
	if err != nil {
		d.Logger.Error("availability manage check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return "", false
	}
	if !allowed {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only the partner can manage their own availability"})
		return "", false
	}
	return target, true
}

// ---- GET /v1/schedule/availability -------------------------------------------

// HandleGetAvailability returns a partner's windows + exceptions + settings.
//
//	@Summary      Get availability configuration
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        partner_id  query     string  false  "Manage another partner's availability (requires schedule:manage)"
//	@Success      200         {object}  map[string]interface{}
//	@Router       /v1/schedule/availability [get]
func (d *Deps) HandleGetAvailability(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	a := d.newAuthz(r.Context(), collectiveID, callerID)
	target, ok := d.availabilityTarget(w, r, a)
	if !ok {
		return
	}
	windows, err := d.Store.ListWindows(r.Context(), collectiveID, target)
	if err != nil {
		d.Logger.Error("availability windows list failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	// Exceptions over the bookable horizon only — history is not availability.
	now := time.Now().UTC()
	exceptions, err := d.Store.ListExceptions(r.Context(), collectiveID, target, now, now.AddDate(0, 0, slotHorizonDays))
	if err != nil {
		d.Logger.Error("availability exceptions list failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	settings, err := d.Store.GetSettings(r.Context(), collectiveID, target)
	if err != nil {
		d.Logger.Error("schedule settings read failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{
		"windows":    windows,
		"exceptions": exceptions,
		"settings":   settings,
	})
}

// ---- POST /v1/schedule/availability/windows -----------------------------------

type createWindowRequest struct {
	Weekday   *int   `json:"weekday"`
	StartTime string `json:"start_time"`
	EndTime   string `json:"end_time"`
	Timezone  string `json:"timezone"`
}

// HandleCreateWindow adds one weekly availability window (owner-only write).
//
//	@Summary      Create availability window
//	@Tags         schedule
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      createWindowRequest  true  "Window payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Router       /v1/schedule/availability/windows [post]
func (d *Deps) HandleCreateWindow(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	a := d.newAuthz(r.Context(), collectiveID, callerID)
	target, ok := d.availabilityTarget(w, r, a)
	if !ok {
		return
	}
	var req createWindowRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	if req.Weekday == nil || *req.Weekday < 0 || *req.Weekday > 6 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "weekday must be 0 (Sunday) through 6 (Saturday)"})
		return
	}
	startT, errS := time.Parse("15:04", req.StartTime)
	endT, errE := time.Parse("15:04", req.EndTime)
	if errS != nil || errE != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "start_time and end_time must be HH:MM"})
		return
	}
	if !endT.After(startT) {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "end_time must be after start_time"})
		return
	}
	// IANA zone, never a fixed offset — DST must follow the person (ADR-0162 §5).
	if req.Timezone == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "timezone is required (IANA name, e.g. Europe/London)"})
		return
	}
	if _, err := time.LoadLocation(req.Timezone); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "timezone must be a valid IANA zone name"})
		return
	}
	id, err := d.Store.CreateWindow(r.Context(), collectiveID, target, AvailabilityWindow{
		Weekday:   *req.Weekday,
		StartTime: req.StartTime + ":00",
		EndTime:   req.EndTime + ":00",
		Timezone:  req.Timezone,
	})
	if err != nil {
		d.Logger.Error("availability window create failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "window_id": id})
}

// ---- DELETE /v1/schedule/availability/windows/{id} ----------------------------

// HandleDeleteWindow removes one weekly window (owner-only write).
//
//	@Summary      Delete availability window
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Window UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/schedule/availability/windows/{id} [delete]
func (d *Deps) HandleDeleteWindow(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	windowID := r.PathValue("id")
	if _, err := uuid.Parse(windowID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid window id"})
		return
	}
	a := d.newAuthz(r.Context(), collectiveID, callerID)
	target, ok := d.availabilityTarget(w, r, a)
	if !ok {
		return
	}
	n, err := d.Store.DeleteWindow(r.Context(), collectiveID, target, windowID)
	if err != nil {
		d.Logger.Error("availability window delete failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	if n == 0 {
		// Absent and not-owned are the same 404 (silent denial, ADR-0099).
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "window not found"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- POST /v1/schedule/availability/exceptions --------------------------------

type createExceptionRequest struct {
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	Kind      string `json:"kind"`
	Note      string `json:"note"`
}

// HandleCreateException adds one dated block/open exception (owner-only write).
//
//	@Summary      Create availability exception
//	@Tags         schedule
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      createExceptionRequest  true  "Exception payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Router       /v1/schedule/availability/exceptions [post]
func (d *Deps) HandleCreateException(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	a := d.newAuthz(r.Context(), collectiveID, callerID)
	target, ok := d.availabilityTarget(w, r, a)
	if !ok {
		return
	}
	var req createExceptionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	start, errS := time.Parse("2006-01-02", req.StartDate)
	end, errE := time.Parse("2006-01-02", req.EndDate)
	if errS != nil || errE != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "start_date and end_date must be YYYY-MM-DD"})
		return
	}
	if end.Before(start) {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "end_date must not be before start_date"})
		return
	}
	if req.Kind != "block" && req.Kind != "open" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "kind must be block or open"})
		return
	}
	id, err := d.Store.CreateException(r.Context(), collectiveID, target, AvailabilityException{
		StartDate: req.StartDate,
		EndDate:   req.EndDate,
		Kind:      req.Kind,
		Note:      strings.TrimSpace(req.Note),
	})
	if err != nil {
		d.Logger.Error("availability exception create failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "exception_id": id})
}

// ---- DELETE /v1/schedule/availability/exceptions/{id} -------------------------

// HandleDeleteException removes one dated exception (owner-only write).
//
//	@Summary      Delete availability exception
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Exception UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/schedule/availability/exceptions/{id} [delete]
func (d *Deps) HandleDeleteException(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	exceptionID := r.PathValue("id")
	if _, err := uuid.Parse(exceptionID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid exception id"})
		return
	}
	a := d.newAuthz(r.Context(), collectiveID, callerID)
	target, ok := d.availabilityTarget(w, r, a)
	if !ok {
		return
	}
	n, err := d.Store.DeleteException(r.Context(), collectiveID, target, exceptionID)
	if err != nil {
		d.Logger.Error("availability exception delete failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	if n == 0 {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "exception not found"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- PUT /v1/schedule/settings -------------------------------------------------

type updateScheduleSettingsRequest struct {
	SlotDurationMinutes int    `json:"slot_duration_minutes"`
	ConfirmationMode    string `json:"confirmation_mode"`
}

// HandleUpdateScheduleSettings upserts the caller's slot duration + dial notch.
//
//	@Summary      Update schedule settings
//	@Tags         schedule
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      updateScheduleSettingsRequest  true  "Settings payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Router       /v1/schedule/settings [put]
func (d *Deps) HandleUpdateScheduleSettings(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	a := d.newAuthz(r.Context(), collectiveID, callerID)
	target, ok := d.availabilityTarget(w, r, a)
	if !ok {
		return
	}
	var req updateScheduleSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	if req.SlotDurationMinutes < 5 || req.SlotDurationMinutes > 480 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "slot_duration_minutes must be between 5 and 480"})
		return
	}
	// Only "human" was reachable in S1; S4 unlocks "auto" — but only while a
	// live calendar integration backs it (capability-by-exposure, ADR-0162 §2:
	// auto is earned by exposing full calendar visibility, never a default).
	// S5 unlocks "agent" the same way: only while target has a live
	// schedule_grant agent. agentID is resolved here, never taken from the
	// client, so a later grant revocation can't be spoofed by a stale request.
	var agentID string
	switch req.ConfirmationMode {
	case "", "human":
		req.ConfirmationMode = "human"
	case "agent":
		id, ok, err := d.Store.ResolveGrantedAgent(r.Context(), collectiveID, target)
		if err != nil {
			d.Logger.Error("granted-agent resolution failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
			return
		}
		if !ok {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "agent-mediated confirm requires designating one of your agents as your scheduling front desk first"})
			return
		}
		agentID = id
	case "auto":
		hasCalendar, err := d.PartnerIntegrations.HasLiveCalendarIntegration(r.Context(), collectiveID, target)
		if err != nil {
			d.Logger.Error("calendar integration check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
			return
		}
		if !hasCalendar {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "auto-confirm requires a connected calendar (iCal feed or CalDAV) first — connect one, then switch the dial"})
			return
		}
	default:
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "confirmation_mode must be human, agent, or auto"})
		return
	}
	if err := d.Store.UpsertSettings(r.Context(), collectiveID, target, ScheduleSettings{
		SlotDurationMinutes: req.SlotDurationMinutes,
		ConfirmationMode:    req.ConfirmationMode,
		AgentID:             agentID,
	}); err != nil {
		d.Logger.Error("schedule settings upsert failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- GET /v1/schedule/partners/{partner_id}/slots ------------------------------

// computeFreeSlots assembles a bookee's free discrete slots over [from, to):
// windows − exception blocks − external busy − live bookings, sliced to the
// bookee's configured duration (ADR-0162 §5).
func (d *Deps) computeFreeSlots(r *http.Request, collectiveID, bookeeID string, from, to time.Time) ([]Slot, error) {
	// Minimum lead time (epic #494 item 6): a slot starting sooner than this
	// from right now never appears, in either the browse listing or the exact-
	// range check booking-create/confirm-recheck run through this same path.
	if leadFloor := time.Now().UTC().Add(scheduleMinLeadTimeHours * time.Hour); leadFloor.After(from) {
		from = leadFloor
	}
	windows, err := d.Store.ListWindows(r.Context(), collectiveID, bookeeID)
	if err != nil {
		return nil, err
	}
	exceptions, err := d.Store.ListExceptions(r.Context(), collectiveID, bookeeID, from, to)
	if err != nil {
		return nil, err
	}
	settings, err := d.Store.GetSettings(r.Context(), collectiveID, bookeeID)
	if err != nil {
		return nil, err
	}
	busyBookings, err := d.Store.BusyBookings(r.Context(), collectiveID, bookeeID, from, to)
	if err != nil {
		return nil, err
	}
	busyExternal, err := d.Store.BusyExternalIntervals(r.Context(), collectiveID, bookeeID, from, to)
	if err != nil {
		return nil, err
	}
	return computeSlots(windows, exceptions, append(busyBookings, busyExternal...), settings.SlotDurationMinutes, from, to)
}

// HandleListSlots returns a partner's bookable slots over a date range. This is
// the booking front door — open to any authenticated member of the collective.
//
//	@Summary      List bookable slots
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        partner_id  path      string  true   "Bookee partner UUID"
//	@Param        from        query     string  false  "Range start date YYYY-MM-DD (default today)"
//	@Param        to          query     string  false  "Range end date YYYY-MM-DD exclusive (default from+14d)"
//	@Success      200         {array}   Slot
//	@Failure      400         {object}  map[string]string
//	@Router       /v1/schedule/partners/{partner_id}/slots [get]
func (d *Deps) HandleListSlots(w http.ResponseWriter, r *http.Request) {
	_, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	bookeeID := r.PathValue("partner_id")
	if _, err := uuid.Parse(bookeeID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid partner_id"})
		return
	}
	from := time.Now().UTC()
	if v := r.URL.Query().Get("from"); v != "" {
		t, err := time.Parse("2006-01-02", v)
		if err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "from must be YYYY-MM-DD"})
			return
		}
		from = t
	}
	to := from.AddDate(0, 0, 14)
	if v := r.URL.Query().Get("to"); v != "" {
		t, err := time.Parse("2006-01-02", v)
		if err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "to must be YYYY-MM-DD"})
			return
		}
		to = t
	}
	if !to.After(from) {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "to must be after from"})
		return
	}
	if to.Sub(from) > slotHorizonDays*24*time.Hour {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "range must be " + strconv.Itoa(slotHorizonDays) + " days or fewer"})
		return
	}
	slots, err := d.computeFreeSlots(r, collectiveID, bookeeID, from, to)
	if err != nil {
		d.Logger.Error("slot computation failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "slot computation failed"})
		return
	}
	// RFC 8288 Link-header pagination (ADR-0139): bare array body, rel=next.
	limit, offset := httpx.ParseLimitOffset(r)
	if offset > 0 {
		if offset >= len(slots) {
			slots = slots[:0]
		} else {
			slots = slots[offset:]
		}
	}
	if len(slots) > limit {
		slots = slots[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	httpx.RespondJSON(w, http.StatusOK, slots)
}

// ---- POST /v1/bookings ---------------------------------------------------------

type createBookingRequest struct {
	BookeePartnerID string `json:"bookee_partner_id"`
	StartsAt        string `json:"starts_at"`
	EndsAt          string `json:"ends_at"`
	// Purpose is required, multi-line markdown — the thing the bookee decides on
	// when the hold lands in their inbox (ADR-0162 §3).
	Purpose string `json:"purpose"`
	// Optional collaboration link (ADR-0073 paired source_kind/source_id).
	SourceKind string `json:"source_kind"`
	SourceID   string `json:"source_id"`
}

// HandleCreateBooking creates a booking hold against a bookee's availability.
// The requested range must be exactly one currently-free discrete slot —
// grid enforcement lives here, not in the schema (epic #494 OQ1).
//
//	@Summary      Create booking hold
//	@Tags         schedule
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      createBookingRequest  true  "Booking payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      409   {object}  map[string]string
//	@Router       /v1/bookings [post]
func (d *Deps) HandleCreateBooking(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	var req createBookingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	req.Purpose = strings.TrimSpace(req.Purpose)
	req.SourceKind = strings.TrimSpace(req.SourceKind)
	req.SourceID = strings.TrimSpace(req.SourceID)
	if _, err := uuid.Parse(req.BookeePartnerID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid bookee_partner_id"})
		return
	}
	if req.BookeePartnerID == callerID {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "you cannot book your own time"})
		return
	}
	if req.Purpose == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "purpose is required — say what the time is for"})
		return
	}
	starts, errS := time.Parse(time.RFC3339, req.StartsAt)
	ends, errE := time.Parse(time.RFC3339, req.EndsAt)
	if errS != nil || errE != nil || !ends.After(starts) {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "starts_at and ends_at must be RFC3339 timestamps with ends_at after starts_at"})
		return
	}
	// Source pair (ADR-0073): same vocabulary and pairing rule as tasks; the DB
	// CHECK (bookings_source_pair) is the source of truth.
	if (req.SourceKind == "") != (req.SourceID == "") {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "source_kind and source_id must be set together"})
		return
	}
	if req.SourceKind != "" {
		if !validSourceKinds[req.SourceKind] {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "source_kind must be review, consultancy, or discussion"})
			return
		}
		if _, err := uuid.Parse(req.SourceID); err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid source_id"})
			return
		}
	}

	// Grid enforcement (OQ1): the requested range must be exactly one free slot
	// as computed right now — which folds in windows, exceptions, external busy,
	// and existing holds/confirmed bookings (no double-booking) in one check.
	free, err := d.computeFreeSlots(r, collectiveID, req.BookeePartnerID, starts, ends)
	if err != nil {
		d.Logger.Error("booking slot validation failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "slot validation failed"})
		return
	}
	wantStart := starts.UTC().Format(time.RFC3339)
	wantEnd := ends.UTC().Format(time.RFC3339)
	matched := false
	for _, sl := range free {
		if sl.StartsAt == wantStart && sl.EndsAt == wantEnd {
			matched = true
			break
		}
	}
	if !matched {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "that time is not an available slot — pick one from the slot listing"})
		return
	}

	bookingID := uuid.NewString()
	outboxID := uuid.NewString()
	if err := d.Store.CreateBooking(r.Context(), bookingInsert{
		BookingID:       bookingID,
		CollectiveID:    collectiveID,
		BookerPartnerID: callerID,
		BookeePartnerID: req.BookeePartnerID,
		StartsAt:        starts.UTC(),
		EndsAt:          ends.UTC(),
		Purpose:         req.Purpose,
		SourceKind:      req.SourceKind,
		SourceID:        req.SourceID,
		OutboxID:        outboxID,
	}, buildBookingEventPayload(outboxID, collectiveID, bookingID, callerID), scheduleEvent{
		// The hold lands in the bookee's inbox showing the purpose (ADR-0122).
		EventType:          "hold",
		RecipientPartnerID: req.BookeePartnerID,
		Preview:            truncatePreview(req.Purpose),
	}); err != nil {
		d.Logger.Error("booking create failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "booking_id": bookingID, "booking_status": "hold"})
}

// ---- GET /v1/bookings ----------------------------------------------------------

// HandleListBookings returns bookings involving the caller (booker or bookee),
// newest first. schedule:read holders may pass explicit filters to see others'.
//
//	@Summary      List bookings
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        status          query     string  false  "Filter by status (hold, confirmed, declined, expired, cancelled)"
//	@Param        booker_partner  query     string  false  "Filter by booker partner UUID (requires schedule:read unless it is you)"
//	@Param        bookee_partner  query     string  false  "Filter by bookee partner UUID (requires schedule:read unless it is you)"
//	@Success      200             {array}   BookingSummary
//	@Router       /v1/bookings [get]
func (d *Deps) HandleListBookings(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	f := bookingFilter{
		BookerPartnerID: strings.TrimSpace(r.URL.Query().Get("booker_partner")),
		BookeePartnerID: strings.TrimSpace(r.URL.Query().Get("bookee_partner")),
		Status:          strings.TrimSpace(r.URL.Query().Get("status")),
	}
	// Default view = bookings the caller is party to (identity visibility,
	// ADR-0099). Explicit filters naming someone else need the read override.
	filtersOnOthers := (f.BookerPartnerID != "" && f.BookerPartnerID != callerID) ||
		(f.BookeePartnerID != "" && f.BookeePartnerID != callerID)
	if filtersOnOthers {
		a := d.newAuthz(r.Context(), collectiveID, callerID)
		allowed, err := a.hasCollectivePerm(r.Context(), permScheduleRead)
		if err != nil {
			d.Logger.Error("booking list permission check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
			return
		}
		if !allowed {
			httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "you can only list your own bookings"})
			return
		}
	} else if f.BookerPartnerID == "" && f.BookeePartnerID == "" {
		f.InvolvedPartnerID = callerID
	}
	// RFC 8288 Link-header pagination (ADR-0139). Fetch one row past the
	// requested page so hasMore below reflects the real total instead of a
	// query-time cap — this endpoint previously hardcoded LIMIT 200 in the
	// store and silently dropped rows past it with no Link header.
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := d.Store.ListBookings(r.Context(), collectiveID, f, offset+limit+1)
	if err != nil {
		d.Logger.Error("booking list failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	if offset > 0 {
		if offset >= len(out) {
			out = out[:0]
		} else {
			out = out[offset:]
		}
	}
	if len(out) > limit {
		out = out[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	httpx.RespondJSON(w, http.StatusOK, out)
}

// ---- GET /v1/bookings/{id} -----------------------------------------------------

// HandleGetBooking returns one booking under the anchor-decides gate.
//
//	@Summary      Get booking
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Booking UUID"
//	@Success      200  {object}  BookingSummary
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/bookings/{id} [get]
func (d *Deps) HandleGetBooking(w http.ResponseWriter, r *http.Request) {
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
	httpx.RespondJSON(w, http.StatusOK, b)
}

// ---- POST /v1/bookings/{id}/confirm | decline | cancel -------------------------

// resolveHoldInboxItem marks the bookee's booking_hold notification seen once
// the hold is decided — confirming or declining IS handling the inbox item.
// Takes a bare context (not *http.Request) so the auto-confirm sweep, which
// has no request of its own, shares this exact seam with the HTTP handlers.
func (d *Deps) resolveHoldInboxItem(ctx context.Context, collectiveID, bookingID, bookeeID string) {
	if _, err := d.Notifications.MarkSeenBySubject(ctx, collectiveID, bookingID, bookeeID); err != nil {
		d.Logger.Error("booking inbox resolve failed", "booking_id", bookingID, "err", err)
	}
}

// HandleConfirmBooking: bookee accepts a hold. Re-checks the slot is still
// free at confirm time (ADR-0162 §1) — in S1 that means exceptions + other
// bookings; external busy joins the check in S4.
//
//	@Summary      Confirm booking
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Booking UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      403  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Failure      409  {object}  map[string]string
//	@Router       /v1/bookings/{id}/confirm [post]
func (d *Deps) HandleConfirmBooking(w http.ResponseWriter, r *http.Request) {
	d.handleHoldDecision(w, r, "confirmed")
}

// HandleDeclineBooking: bookee declines a hold.
//
//	@Summary      Decline booking
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Booking UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      403  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Failure      409  {object}  map[string]string
//	@Router       /v1/bookings/{id}/decline [post]
func (d *Deps) HandleDeclineBooking(w http.ResponseWriter, r *http.Request) {
	d.handleHoldDecision(w, r, "declined")
}

// handleHoldDecision is the shared confirm/decline path: bookee-only, hold-only
// (lazy expiry has already run inside GetBooking), counterparty notified.
func (d *Deps) handleHoldDecision(w http.ResponseWriter, r *http.Request, decision string) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	bookingID := r.PathValue("id")
	if _, err := uuid.Parse(bookingID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid booking id"})
		return
	}
	b, ok := d.requireBookingWrite(w, r, d.newAuthz(r.Context(), collectiveID, callerID), bookingID)
	if !ok {
		return
	}
	// Deciding a hold is the bookee's move alone — it is their time.
	if callerID != b.BookeePartnerID {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only the person being booked can confirm or decline a hold"})
		return
	}
	if b.Status != "hold" {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "this booking is no longer awaiting confirmation (status: " + b.Status + ")"})
		return
	}
	if decision == "confirmed" {
		starts, errS := time.Parse(time.RFC3339, b.StartsAt)
		ends, errE := time.Parse(time.RFC3339, b.EndsAt)
		if errS != nil || errE != nil {
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "booking has invalid timestamps"})
			return
		}
		conflict, err := d.Store.BookingConflict(r.Context(), collectiveID, b.BookeePartnerID, bookingID, starts, ends)
		if err != nil {
			d.Logger.Error("booking confirm re-check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "conflict check failed"})
			return
		}
		if conflict {
			httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "the slot is no longer free — decline this hold or clear the conflict first"})
			return
		}
	}
	outboxID := uuid.NewString()
	n, err := d.Store.TransitionBooking(r.Context(), collectiveID, bookingID, "hold", decision, outboxID,
		buildBookingEventPayload(outboxID, collectiveID, bookingID, callerID), scheduleEvent{
			EventType:          decision,
			RecipientPartnerID: b.BookerPartnerID,
			Preview:            truncatePreview(b.Purpose),
		}, "")
	if err != nil {
		d.Logger.Error("booking transition failed", "decision", decision, "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	if n == 0 {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "this booking was already resolved"})
		return
	}
	d.resolveHoldInboxItem(r.Context(), collectiveID, bookingID, b.BookeePartnerID)
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "booking_status": decision})
}

// HandleCancelBooking: either party cancels a hold or a confirmed booking at
// any time (OQ3 cancel-only v1); the other party is notified.
//
//	@Summary      Cancel booking
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Booking UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      403  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Failure      409  {object}  map[string]string
//	@Router       /v1/bookings/{id}/cancel [post]
func (d *Deps) HandleCancelBooking(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	bookingID := r.PathValue("id")
	if _, err := uuid.Parse(bookingID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid booking id"})
		return
	}
	b, ok := d.requireBookingWrite(w, r, d.newAuthz(r.Context(), collectiveID, callerID), bookingID)
	if !ok {
		return
	}
	// Cancel is symmetric but personal: booker or bookee, never a source party
	// acting for them.
	if callerID != b.BookerPartnerID && callerID != b.BookeePartnerID {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only the booker or bookee can cancel a booking"})
		return
	}
	if b.Status != "hold" && b.Status != "confirmed" {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "this booking cannot be cancelled (status: " + b.Status + ")"})
		return
	}
	// Notify whichever party did NOT cancel.
	recipient := b.BookerPartnerID
	if callerID == b.BookerPartnerID {
		recipient = b.BookeePartnerID
	}
	outboxID := uuid.NewString()
	n, err := d.Store.TransitionBooking(r.Context(), collectiveID, bookingID, b.Status, "cancelled", outboxID,
		buildBookingEventPayload(outboxID, collectiveID, bookingID, callerID), scheduleEvent{
			EventType:          "cancelled",
			RecipientPartnerID: recipient,
			Preview:            truncatePreview(b.Purpose),
		}, "")
	if err != nil {
		d.Logger.Error("booking cancel failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	if n == 0 {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "this booking was already resolved"})
		return
	}
	// A cancelled hold no longer needs the bookee's attention.
	if b.Status == "hold" {
		d.resolveHoldInboxItem(r.Context(), collectiveID, bookingID, b.BookeePartnerID)
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "booking_status": "cancelled"})
}
