// handlers_agent.go — the agent-mediated confirm notch (ADR-0162 S5, epic
// #494 item 7): the schedule-grant designation, per-relationship policy CRUD
// (OQ7's settled grain), the hold Q&A thread, and the requester's
// always-available "ask for a human" escalation.
package schedule

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
)

// ---- PUT /v1/agents/{id}/schedule-grant ----------------------------------

type setScheduleGrantRequest struct {
	Granted bool `json:"granted"`
}

// HandleSetAgentScheduleGrant designates (or un-designates) one of the
// caller's own agents as their scheduling front desk. Ownership is checked
// and enforced atomically in the store write, never via a separate lookup a
// second request could race — granting flips off any other agent the same
// owner has already granted (ONE front desk, a database invariant).
//
//	@Summary      Set an agent's schedule grant
//	@Tags         schedule
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string                    true  "Agent UUID"
//	@Param        body  body      setScheduleGrantRequest  true  "Grant payload"
//	@Success      200   {object}  map[string]string
//	@Failure      404   {object}  map[string]string
//	@Router       /v1/agents/{id}/schedule-grant [put]
func (d *Deps) HandleSetAgentScheduleGrant(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid agent id"})
		return
	}
	var req setScheduleGrantRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	n, err := d.Store.SetAgentScheduleGrant(r.Context(), collectiveID, agentID, callerID, req.Granted)
	if err != nil {
		d.Logger.Error("schedule grant update failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	if n == 0 {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "agent not found"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- GET /v1/schedule/agent-grant -----------------------------------------

// HandleGetAgentScheduleGrant reports the caller's own currently-designated
// scheduling front desk, if any — found missing during the S6 walkthrough:
// clicking "Designate" gave no feedback, since nothing anywhere read this
// back (the write endpoint above is deliberately state-blind by design, but
// the agent detail page still needs a state READ to show the current grant).
//
//	@Summary      Get the caller's designated scheduling front-desk agent
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]string
//	@Router       /v1/schedule/agent-grant [get]
func (d *Deps) HandleGetAgentScheduleGrant(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	agentID, granted, err := d.Store.ResolveGrantedAgent(r.Context(), collectiveID, callerID)
	if err != nil {
		d.Logger.Error("schedule grant lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if !granted {
		httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "agent_id": ""})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "agent_id": agentID})
}

// ---- Per-relationship agent policy (OQ7's settled grain) -----------------

type agentPolicyRequest struct {
	BookerPartnerID string `json:"booker_partner_id"`
	Level           string `json:"level"` // "answer_only" | "confirm_within_policy"
}

// HandleListAgentPolicies returns the caller's explicit bookee->booker
// overrides — a relationship with no row here is "answer_only" by
// construction (fail-closed default), not represented as a row.
//
//	@Summary      List agent policy overrides
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {array}  RelationshipAgentPolicy
//	@Router       /v1/schedule/agent-policies [get]
func (d *Deps) HandleListAgentPolicies(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	policies, err := d.Store.ListAgentPolicies(r.Context(), collectiveID, callerID)
	if err != nil {
		d.Logger.Error("agent policy list failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, policies)
}

// HandleUpsertAgentPolicy grants (or tightens) one specific booker's level —
// a bookee always opts in a specific relationship, never their whole inbox.
//
//	@Summary      Set an agent policy override
//	@Tags         schedule
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      agentPolicyRequest  true  "Policy payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Router       /v1/schedule/agent-policies [put]
func (d *Deps) HandleUpsertAgentPolicy(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	var req agentPolicyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	if _, err := uuid.Parse(req.BookerPartnerID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid booker_partner_id"})
		return
	}
	switch req.Level {
	case "answer_only", "confirm_within_policy":
	default:
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "level must be answer_only or confirm_within_policy"})
		return
	}
	if err := d.Store.UpsertAgentPolicy(r.Context(), collectiveID, callerID, req.BookerPartnerID, req.Level); err != nil {
		d.Logger.Error("agent policy upsert failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// HandleDeleteAgentPolicy reverts one relationship to the answer_only default.
//
//	@Summary      Delete an agent policy override
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        booker_partner_id  path      string  true  "Booker partner UUID"
//	@Success      200                {object}  map[string]string
//	@Failure      404                {object}  map[string]string
//	@Router       /v1/schedule/agent-policies/{booker_partner_id} [delete]
func (d *Deps) HandleDeleteAgentPolicy(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	bookerID := r.PathValue("booker_partner_id")
	if _, err := uuid.Parse(bookerID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid booker_partner_id"})
		return
	}
	n, err := d.Store.DeleteAgentPolicy(r.Context(), collectiveID, callerID, bookerID)
	if err != nil {
		d.Logger.Error("agent policy delete failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	if n == 0 {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "no override for that relationship"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- POST /v1/bookings/{id}/escalate --------------------------------------

// HandleEscalateBooking is the §2 fail-open invariant a requester can always
// pull: it never reverts and it never requires agreement from the bookee or
// their agent — the requester alone decides they want a human. Reachable on
// any live hold, agent-mediated or not (a no-op-but-harmless call on a
// human-mode hold, so the web tier never has to hide the button per-mode).
//
//	@Summary      Ask for a human on a hold
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Booking UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      409  {object}  map[string]string
//	@Router       /v1/bookings/{id}/escalate [post]
func (d *Deps) HandleEscalateBooking(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	bookingID := r.PathValue("id")
	if _, err := uuid.Parse(bookingID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid booking id"})
		return
	}
	a := d.newAuthz(r.Context(), collectiveID, callerID)
	b, ok := d.requireBookingWrite(w, r, a, bookingID)
	if !ok {
		return
	}
	if b.Status != "hold" {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "this booking is no longer awaiting confirmation (status: " + b.Status + ")"})
		return
	}
	n, err := d.Store.EscalateToHuman(r.Context(), collectiveID, bookingID)
	if err != nil {
		d.Logger.Error("booking escalate failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	if n == 0 {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "this booking was already resolved"})
		return
	}
	// Notify the bookee directly — 'escalated' rides the same feed as
	// hold/confirmed/declined/cancelled (the migration's notifier wiring) so
	// it lands in their inbox exactly like the original hold did.
	if err := d.Store.RecordScheduleEvent(r.Context(), collectiveID, bookingID, scheduleEvent{
		EventType:          "escalated",
		RecipientPartnerID: b.BookeePartnerID,
		Preview:            truncatePreview(b.Purpose),
	}); err != nil {
		d.Logger.Error("escalate notification failed", "err", err)
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- Booking Q&A thread -----------------------------------------------------

type createBookingMessageRequest struct {
	Body string `json:"body"`
}

// HandleListBookingMessages returns a hold's Q&A thread — visible to anyone
// who can see the booking (the anchor-decides gate, same as the booking
// itself).
//
//	@Summary      List a booking's Q&A thread
//	@Tags         schedule
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Booking UUID"
//	@Success      200  {array}   BookingMessage
//	@Router       /v1/bookings/{id}/messages [get]
func (d *Deps) HandleListBookingMessages(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	bookingID := r.PathValue("id")
	if _, err := uuid.Parse(bookingID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid booking id"})
		return
	}
	a := d.newAuthz(r.Context(), collectiveID, callerID)
	if _, ok := d.requireBookingVisible(w, r, a, bookingID); !ok {
		return
	}
	msgs, err := d.Store.ListBookingMessages(r.Context(), collectiveID, bookingID)
	if err != nil {
		d.Logger.Error("booking message list failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, msgs)
}

// HandleCreateBookingMessage posts one turn as the caller — always attributed
// to whichever party (requester/bookee) they are, never as "agent": that
// sender_kind is reserved for the agent-mediation path itself (not reachable
// through this human-facing endpoint), matching booking_messages'
// sender_pair CHECK.
//
//	@Summary      Post a message on a hold
//	@Tags         schedule
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string                       true  "Booking UUID"
//	@Param        body  body      createBookingMessageRequest  true  "Message payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Router       /v1/bookings/{id}/messages [post]
func (d *Deps) HandleCreateBookingMessage(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, ok := d.callerIDs(w, r)
	if !ok {
		return
	}
	bookingID := r.PathValue("id")
	if _, err := uuid.Parse(bookingID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid booking id"})
		return
	}
	a := d.newAuthz(r.Context(), collectiveID, callerID)
	b, ok := d.requireBookingWrite(w, r, a, bookingID)
	if !ok {
		return
	}
	var req createBookingMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	if strings.TrimSpace(req.Body) == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "body cannot be empty"})
		return
	}
	senderKind := "requester"
	if callerID == b.BookeePartnerID {
		senderKind = "bookee"
	}
	id, err := d.Store.CreateBookingMessage(r.Context(), collectiveID, BookingMessage{
		BookingID:       bookingID,
		SenderKind:      senderKind,
		SenderPartnerID: callerID,
		Body:            req.Body,
	})
	if err != nil {
		d.Logger.Error("booking message create failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "message_id": id})
}
