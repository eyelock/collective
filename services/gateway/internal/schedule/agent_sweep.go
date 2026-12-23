// agent_sweep.go — the confirm-within-policy half of the agent-mediated
// notch (ADR-0162 §2/§4, epic #494 S5): re-checks every hold whose bookee is
// in confirmation_mode="agent", and for any booker relationship explicitly
// granted "confirm_within_policy" (OQ7's settled grain), applies the SAME
// slot re-check the human/auto paths use and issues the decision attributed
// to the designated agent. Relationships left at the answer_only default are
// left alone here — a human still confirms those; this sweep only ever
// narrows what needs a human, never widens what an agent can decide silently.
package schedule

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// sweepAgentModeHolds is the agent-mode counterpart of sweepAutoConfirmHolds,
// riding the calendar poll loop's cadence (no calendar requirement of its
// own). Runs across every collective in one pass, mirroring
// ExpireAllStaleHolds' cross-tenant sweep shape.
func (d *Deps) sweepAgentModeHolds(ctx context.Context) {
	holds, err := d.Store.ListAgentModeHolds(ctx)
	if err != nil {
		d.Logger.Error("agent-mode hold list failed", "err", err)
		return
	}
	// Revert-once-per-partner: several holds can share a bookee whose grant
	// just died; only act on the first and skip the rest of that partner's
	// holds this pass (the next tick picks them up as ordinary human holds).
	reverted := map[string]bool{}
	for _, hold := range holds {
		key := hold.CollectiveID + "|" + hold.Booking.BookeePartnerID
		if reverted[key] {
			continue
		}
		grantOK, err := d.Store.AgentHasScheduleGrant(ctx, hold.CollectiveID, hold.AgentID)
		if err != nil {
			d.Logger.Error("agent grant re-check failed", "booking_id", hold.Booking.ID, "err", err)
			continue
		}
		if !grantOK {
			d.revertModeToHuman(ctx, hold.CollectiveID, hold.Booking.BookeePartnerID, "agent",
				"the designated agent's scheduling grant was revoked")
			reverted[key] = true
			continue
		}
		d.agentConfirmOne(ctx, hold)
	}
}

// agentConfirmOne acts on one hold if (and only if) the bookee has granted
// this specific booker "confirm_within_policy" (OQ7). answer_only
// relationships are untouched — the agent may still be answering questions on
// the thread (HandleCreateBookingMessage), but only a human decides.
func (d *Deps) agentConfirmOne(ctx context.Context, hold AgentModeHold) {
	level, err := d.Store.GetAgentPolicyLevel(ctx, hold.CollectiveID, hold.Booking.BookeePartnerID, hold.Booking.BookerPartnerID)
	if err != nil {
		d.Logger.Error("agent policy read failed", "booking_id", hold.Booking.ID, "err", err)
		return
	}
	if level != "confirm_within_policy" {
		return
	}

	b := hold.Booking
	starts, errS := time.Parse(time.RFC3339, b.StartsAt)
	ends, errE := time.Parse(time.RFC3339, b.EndsAt)
	if errS != nil || errE != nil {
		d.Logger.Error("agent-confirm: booking has invalid timestamps", "booking_id", b.ID)
		return
	}
	conflict, err := d.Store.BookingConflict(ctx, hold.CollectiveID, b.BookeePartnerID, b.ID, starts, ends)
	if err != nil {
		d.Logger.Error("agent-confirm conflict re-check failed", "booking_id", b.ID, "err", err)
		return
	}
	if conflict {
		// Not clear enough for the agent to decide alone — leave it for the
		// human notch this booking already fell back to (the hold is still
		// visible in the bookee's inbox exactly as any human-mode hold is).
		return
	}

	outboxID := uuid.NewString()
	n, err := d.Store.TransitionBooking(ctx, hold.CollectiveID, b.ID, "hold", "confirmed", outboxID,
		buildBookingEventPayload(outboxID, hold.CollectiveID, b.ID, hold.AgentID),
		scheduleEvent{EventType: "confirmed", RecipientPartnerID: b.BookerPartnerID, Preview: truncatePreview(b.Purpose)},
		hold.AgentID)
	if err != nil {
		d.Logger.Error("agent-confirm transition failed", "booking_id", b.ID, "err", err)
		return
	}
	if n == 0 {
		// Lost the race to a human decision or the requester's own escalate+
		// human-confirm between the list and this transition — not an error.
		return
	}
	d.resolveHoldInboxItem(ctx, hold.CollectiveID, b.ID, b.BookeePartnerID)
	d.Logger.Info("agent confirmed a hold within policy", "booking_id", b.ID, "agent_id", hold.AgentID)
}
