// autoconfirm.go — the auto-confirm notch (ADR-0162 §2, epic #494 item 5):
// re-checks free/busy and confirms a hold automatically, or declines it with
// a plain-language reason, for partners who have opted into the "auto"
// confirmation mode. Only reachable while a live calendar integration backs
// the partner's full-visibility grant — the sweep runs right after that
// integration's poll succeeds (calendar_adapters.go), so it always acts on
// freshly-refreshed busy data.
package schedule

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// scheduleAutoDeclineReason is the plain-language preview shown to the
// booker when auto-confirm declines a hold — never a bare status code.
const scheduleAutoDeclineReason = "Declined automatically: the calendar shows a conflicting event at this time."

// sweepAutoConfirmHolds re-checks every pending hold for one bookee whose
// confirmation_mode is "auto", confirming the clear ones and declining the
// colliding ones. Called after a successful poll refreshes that partner's
// external busy data (never on a stale poll — see the caller).
func (d *Deps) sweepAutoConfirmHolds(ctx context.Context, collectiveID, partnerID string) {
	settings, err := d.Store.GetSettings(ctx, collectiveID, partnerID)
	if err != nil {
		d.Logger.Error("schedule settings read failed during auto-confirm sweep", "partner_id", partnerID, "err", err)
		return
	}
	if settings.ConfirmationMode != "auto" {
		return
	}
	// Internal sweep, not user-paginated (ADR-0139 background-consumer rule) —
	// a generous bound rather than a paginated walk, since one bookee's
	// simultaneous pending holds realistically number in the tens, not
	// thousands.
	holds, err := d.Store.ListBookings(ctx, collectiveID, bookingFilter{BookeePartnerID: partnerID, Status: "hold"}, 10000)
	if err != nil {
		d.Logger.Error("hold list failed during auto-confirm sweep", "partner_id", partnerID, "err", err)
		return
	}
	for _, hold := range holds {
		d.autoConfirmOne(ctx, collectiveID, hold)
	}
}

// autoConfirmOne applies the SAME re-check the human confirm path uses
// (handleHoldDecision) to one hold — auto-confirm is not a shortcut, it is
// the identical decision, just made by the system instead of a click.
func (d *Deps) autoConfirmOne(ctx context.Context, collectiveID string, hold BookingSummary) {
	starts, errS := time.Parse(time.RFC3339, hold.StartsAt)
	ends, errE := time.Parse(time.RFC3339, hold.EndsAt)
	if errS != nil || errE != nil {
		d.Logger.Error("auto-confirm: booking has invalid timestamps", "booking_id", hold.ID)
		return
	}
	conflict, err := d.Store.BookingConflict(ctx, collectiveID, hold.BookeePartnerID, hold.ID, starts, ends)
	if err != nil {
		d.Logger.Error("auto-confirm conflict re-check failed", "booking_id", hold.ID, "err", err)
		return
	}

	decision := "confirmed"
	preview := truncatePreview(hold.Purpose)
	if conflict {
		decision = "declined"
		preview = scheduleAutoDeclineReason
	}

	outboxID := uuid.NewString()
	n, err := d.Store.TransitionBooking(ctx, collectiveID, hold.ID, "hold", decision, outboxID,
		buildBookingEventPayload(outboxID, collectiveID, hold.ID, hold.BookeePartnerID),
		scheduleEvent{EventType: decision, RecipientPartnerID: hold.BookerPartnerID, Preview: preview}, "")
	if err != nil {
		d.Logger.Error("auto-confirm transition failed", "booking_id", hold.ID, "decision", decision, "err", err)
		return
	}
	if n == 0 {
		// Someone else (the bookee, by hand) already resolved it between the
		// list and this transition — not an error, just a lost race.
		return
	}
	d.resolveHoldInboxItem(ctx, collectiveID, hold.ID, hold.BookeePartnerID)
	d.Logger.Info("auto-confirm decided a hold", "booking_id", hold.ID, "decision", decision)
}
