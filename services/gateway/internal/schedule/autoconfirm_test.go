package schedule

import (
	"context"
	"testing"
)

func autoConfirmHold() BookingSummary {
	return BookingSummary{
		ID: vUUID, BookerPartnerID: schedBooker, BookeePartnerID: schedBookee,
		StartsAt: "2026-07-07T09:00:00Z", EndsAt: "2026-07-07T10:00:00Z",
		Status: "hold", Purpose: "Kick-off chat",
	}
}

// TestAutoConfirmSweep_ConfirmsClearHold proves the auto-confirm notch
// (ADR-0162 §2): a partner in "auto" mode with a pending hold and no
// conflict gets it confirmed automatically, notifying the booker.
func TestAutoConfirmSweep_ConfirmsClearHold(t *testing.T) {
	fs := &fakeStore{
		settings:    ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 60},
		list:        []BookingSummary{autoConfirmHold()},
		conflict:    false,
		transitionN: 1,
	}
	d, ns := depsFor(fs)

	d.sweepAutoConfirmHolds(context.Background(), "coll-1", schedBookee)

	if fs.transitionTo != "confirmed" {
		t.Fatalf("transitionTo = %q, want confirmed", fs.transitionTo)
	}
	if fs.transitionEv == nil || fs.transitionEv.RecipientPartnerID != schedBooker {
		t.Fatalf("expected the booker to be notified, got %+v", fs.transitionEv)
	}
	if len(ns.seenSubjects) != 1 || ns.seenSubjects[0] != vUUID {
		t.Fatalf("expected the hold's inbox item resolved, got %+v", ns.seenSubjects)
	}
}

// TestAutoConfirmSweep_DeclinesColldingHold proves the race->decline
// conversion (ADR-0162 §1): a poll-refreshed busy interval that collides with
// a hold makes auto-confirm decline it, with a plain-language reason, rather
// than silently double-booking or silently doing nothing.
func TestAutoConfirmSweep_DeclinesCollidingHold(t *testing.T) {
	fs := &fakeStore{
		settings:    ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 60},
		list:        []BookingSummary{autoConfirmHold()},
		conflict:    true,
		transitionN: 1,
	}
	d, _ := depsFor(fs)

	d.sweepAutoConfirmHolds(context.Background(), "coll-1", schedBookee)

	if fs.transitionTo != "declined" {
		t.Fatalf("transitionTo = %q, want declined", fs.transitionTo)
	}
	if fs.transitionEv == nil || fs.transitionEv.Preview == "" {
		t.Fatalf("expected a plain-language decline reason, got %+v", fs.transitionEv)
	}
}

// TestAutoConfirmSweep_SkipsHumanMode proves the sweep is a no-op for a
// partner who never opted into auto-confirm (ADR-0162 §2 default: human).
func TestAutoConfirmSweep_SkipsHumanMode(t *testing.T) {
	fs := &fakeStore{
		settings: ScheduleSettings{ConfirmationMode: "human", SlotDurationMinutes: 60},
		list:     []BookingSummary{autoConfirmHold()},
	}
	d, _ := depsFor(fs)

	d.sweepAutoConfirmHolds(context.Background(), "coll-1", schedBookee)

	if fs.transitionTo != "" {
		t.Fatalf("expected no transition for a human-mode partner, got %q", fs.transitionTo)
	}
}

// TestRevertToHumanConfirmation_FlipsAutoOnly proves the fail-closed revert
// (poll-failure threshold and disconnect both call this) only touches a
// partner who is actually in auto mode.
func TestRevertToHumanConfirmation_FlipsAutoOnly(t *testing.T) {
	fs := &fakeStore{settings: ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 30}}
	d, _ := depsFor(fs)

	d.RevertToHumanConfirmation(context.Background(), "coll-1", schedBookee, "test")

	if fs.upserted == nil || fs.upserted.ConfirmationMode != "human" {
		t.Fatalf("expected confirmation_mode reverted to human, got %+v", fs.upserted)
	}
}

func TestRevertToHumanConfirmation_NoOpForHumanAlready(t *testing.T) {
	fs := &fakeStore{settings: ScheduleSettings{ConfirmationMode: "human", SlotDurationMinutes: 30}}
	d, _ := depsFor(fs)

	d.RevertToHumanConfirmation(context.Background(), "coll-1", schedBookee, "test")

	if fs.upserted != nil {
		t.Fatalf("expected no write for an already-human partner, got %+v", fs.upserted)
	}
}

// TestAutoConfirmSweep_SettingsReadErrorAborts proves a failed settings read
// simply skips the sweep this pass (logged, not fatal) — the next poll tick
// tries again rather than guessing a confirmation mode.
func TestAutoConfirmSweep_SettingsReadErrorAborts(t *testing.T) {
	fs := &fakeStore{settingsErr: errTest}
	d, _ := depsFor(fs)

	d.sweepAutoConfirmHolds(context.Background(), "coll-1", schedBookee)

	if fs.transitionTo != "" {
		t.Errorf("transitionTo = %q, want untouched on a settings-read error", fs.transitionTo)
	}
}

// TestAutoConfirmSweep_HoldListErrorAborts proves a failed hold list simply
// skips this pass rather than panicking or half-processing.
func TestAutoConfirmSweep_HoldListErrorAborts(t *testing.T) {
	fs := &fakeStore{
		settings:        ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 60},
		listBookingsErr: errTest,
	}
	d, _ := depsFor(fs)

	d.sweepAutoConfirmHolds(context.Background(), "coll-1", schedBookee)

	if fs.transitionTo != "" {
		t.Errorf("transitionTo = %q, want untouched on a hold-list error", fs.transitionTo)
	}
}

// TestAutoConfirmOne_InvalidTimestampsSkip proves a corrupt booking timestamp
// never crashes the sweep — it's logged and left alone, same invariant as
// the agent-mode sweep's own timestamp guard.
func TestAutoConfirmOne_InvalidTimestampsSkip(t *testing.T) {
	hold := autoConfirmHold()
	hold.StartsAt = "not-a-time"
	fs := &fakeStore{
		settings:    ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 60},
		list:        []BookingSummary{hold},
		transitionN: 1,
	}
	d, _ := depsFor(fs)

	d.sweepAutoConfirmHolds(context.Background(), "coll-1", schedBookee)

	if fs.transitionTo != "" {
		t.Errorf("transitionTo = %q, want untouched on invalid timestamps", fs.transitionTo)
	}
}

// TestAutoConfirmOne_ConflictCheckErrorSkips proves a failed conflict
// re-check leaves the hold alone this pass rather than confirming blind.
func TestAutoConfirmOne_ConflictCheckErrorSkips(t *testing.T) {
	fs := &fakeStore{
		settings:           ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 60},
		list:               []BookingSummary{autoConfirmHold()},
		bookingConflictErr: errTest,
	}
	d, _ := depsFor(fs)

	d.sweepAutoConfirmHolds(context.Background(), "coll-1", schedBookee)

	if fs.transitionTo != "" {
		t.Errorf("transitionTo = %q, want untouched on a conflict-check error", fs.transitionTo)
	}
}

// TestAutoConfirmOne_TransitionErrorSkips proves a failed transition write is
// logged, not fatal — mirrors the agent-mode sweep's own transition-error case.
func TestAutoConfirmOne_TransitionErrorSkips(t *testing.T) {
	fs := &fakeStore{
		settings:      ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 60},
		list:          []BookingSummary{autoConfirmHold()},
		transitionErr: errTest,
	}
	d, ns := depsFor(fs)

	d.sweepAutoConfirmHolds(context.Background(), "coll-1", schedBookee)

	if fs.transitionTo != "" {
		t.Errorf("transitionTo = %q, want untouched on a transition error", fs.transitionTo)
	}
	if len(ns.seenSubjects) != 0 {
		t.Errorf("inbox item resolved = %v, want none on a transition error", ns.seenSubjects)
	}
}
