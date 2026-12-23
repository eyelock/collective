package schedule

import (
	"testing"
	"time"
)

// computeSlots is the pure heart of ADR-0162 §5: windows − exceptions − busy,
// sliced into discrete slots, DST-correct via the IANA zone on each window.

func mustSlots(t *testing.T, windows []AvailabilityWindow, exceptions []AvailabilityException, busy []Slot, slotMinutes int, from, to time.Time) []Slot {
	t.Helper()
	out, err := computeSlots(windows, exceptions, busy, slotMinutes, from, to)
	if err != nil {
		t.Fatalf("computeSlots: %v", err)
	}
	return out
}

func utc(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, time.UTC)
}

func TestComputeSlots_SlicesWindowIntoDiscreteSlots(t *testing.T) {
	// One Tuesday 09:00–12:00 UTC window, 60-min slots → exactly 3 slots.
	w := []AvailabilityWindow{{ID: "w1", Weekday: 2, StartTime: "09:00:00", EndTime: "12:00:00", Timezone: "UTC"}}
	from := utc(2026, time.July, 6, 0, 0) // Monday
	to := utc(2026, time.July, 13, 0, 0)
	slots := mustSlots(t, w, nil, nil, 60, from, to)
	if len(slots) != 3 {
		t.Fatalf("slots = %d, want 3: %v", len(slots), slots)
	}
	if slots[0].StartsAt != "2026-07-07T09:00:00Z" || slots[2].EndsAt != "2026-07-07T12:00:00Z" {
		t.Errorf("unexpected slot bounds: %v", slots)
	}
}

func TestComputeSlots_PartialSlotAtWindowEndDropped(t *testing.T) {
	// 09:00–10:30 with 60-min slots → only 09:00–10:00 fits.
	w := []AvailabilityWindow{{ID: "w1", Weekday: 2, StartTime: "09:00:00", EndTime: "10:30:00", Timezone: "UTC"}}
	slots := mustSlots(t, w, nil, nil, 60, utc(2026, time.July, 6, 0, 0), utc(2026, time.July, 13, 0, 0))
	if len(slots) != 1 {
		t.Fatalf("slots = %d, want 1: %v", len(slots), slots)
	}
}

func TestComputeSlots_DSTSpringForward_FollowsIANAZone(t *testing.T) {
	// Europe/London springs forward Sunday 2026-03-29. A Tue/Thu-agnostic
	// daily-checkable probe: Friday 09:00 local is 09:00Z before the change
	// (GMT) and 08:00Z after (BST). Never a fixed offset.
	w := []AvailabilityWindow{{ID: "w1", Weekday: 5, StartTime: "09:00:00", EndTime: "10:00:00", Timezone: "Europe/London"}}

	before := mustSlots(t, w, nil, nil, 60, utc(2026, time.March, 23, 0, 0), utc(2026, time.March, 28, 0, 0))
	if len(before) != 1 || before[0].StartsAt != "2026-03-27T09:00:00Z" {
		t.Fatalf("pre-DST slot = %v, want 2026-03-27T09:00:00Z", before)
	}
	after := mustSlots(t, w, nil, nil, 60, utc(2026, time.March, 30, 0, 0), utc(2026, time.April, 4, 0, 0))
	if len(after) != 1 || after[0].StartsAt != "2026-04-03T08:00:00Z" {
		t.Fatalf("post-DST slot = %v, want 2026-04-03T08:00:00Z", after)
	}
}

func TestComputeSlots_DSTFallBack_FollowsIANAZone(t *testing.T) {
	// America/New_York falls back Sunday 2026-11-01: 09:00 local is 13:00Z
	// (EDT) before and 14:00Z (EST) after.
	w := []AvailabilityWindow{{ID: "w1", Weekday: 5, StartTime: "09:00:00", EndTime: "10:00:00", Timezone: "America/New_York"}}

	before := mustSlots(t, w, nil, nil, 60, utc(2026, time.October, 26, 0, 0), utc(2026, time.October, 31, 0, 0))
	if len(before) != 1 || before[0].StartsAt != "2026-10-30T13:00:00Z" {
		t.Fatalf("pre-fall-back slot = %v, want 2026-10-30T13:00:00Z", before)
	}
	after := mustSlots(t, w, nil, nil, 60, utc(2026, time.November, 2, 0, 0), utc(2026, time.November, 7, 0, 0))
	if len(after) != 1 || after[0].StartsAt != "2026-11-06T14:00:00Z" {
		t.Fatalf("post-fall-back slot = %v, want 2026-11-06T14:00:00Z", after)
	}
}

func TestComputeSlots_BlockExceptionRemovesDay(t *testing.T) {
	w := []AvailabilityWindow{{ID: "w1", Weekday: 2, StartTime: "09:00:00", EndTime: "11:00:00", Timezone: "UTC"}}
	ex := []AvailabilityException{{ID: "e1", StartDate: "2026-07-07", EndDate: "2026-07-07", Kind: "block"}}
	slots := mustSlots(t, w, ex, nil, 60, utc(2026, time.July, 6, 0, 0), utc(2026, time.July, 20, 0, 0))
	// The blocked Tuesday (7th) vanishes; the following Tuesday (14th) survives.
	for _, sl := range slots {
		if sl.StartsAt[:10] == "2026-07-07" {
			t.Fatalf("blocked day still has slots: %v", slots)
		}
	}
	if len(slots) != 2 {
		t.Fatalf("slots = %d, want 2 (the 14th only): %v", len(slots), slots)
	}
}

func TestComputeSlots_OpenExceptionAddsBookableDay(t *testing.T) {
	// No weekly windows at all — an 'open' exception ("extra Saturday") makes
	// the whole date bookable.
	ex := []AvailabilityException{{ID: "e1", StartDate: "2026-07-11", EndDate: "2026-07-11", Kind: "open"}}
	slots := mustSlots(t, nil, ex, nil, 60, utc(2026, time.July, 6, 0, 0), utc(2026, time.July, 13, 0, 0))
	if len(slots) != 24 {
		t.Fatalf("slots = %d, want 24 hourly slots on the open day: %v", len(slots), slots)
	}
	if slots[0].StartsAt != "2026-07-11T00:00:00Z" {
		t.Errorf("first open slot = %s", slots[0].StartsAt)
	}
}

func TestComputeSlots_BusyIntervalSplitsWindow(t *testing.T) {
	// 09:00–12:00 with 10:00–11:00 busy → 09:00 and 11:00 survive.
	w := []AvailabilityWindow{{ID: "w1", Weekday: 2, StartTime: "09:00:00", EndTime: "12:00:00", Timezone: "UTC"}}
	busy := []Slot{{StartsAt: "2026-07-07T10:00:00Z", EndsAt: "2026-07-07T11:00:00Z"}}
	slots := mustSlots(t, w, nil, busy, 60, utc(2026, time.July, 6, 0, 0), utc(2026, time.July, 13, 0, 0))
	if len(slots) != 2 {
		t.Fatalf("slots = %d, want 2: %v", len(slots), slots)
	}
	if slots[0].StartsAt != "2026-07-07T09:00:00Z" || slots[1].StartsAt != "2026-07-07T11:00:00Z" {
		t.Errorf("unexpected surviving slots: %v", slots)
	}
}

func TestComputeSlots_PartialBusyOverlapDropsWholeSlot(t *testing.T) {
	// A 30-min busy chunk inside an hour slot kills that slot (no fragment is
	// emitted — slots are discrete, duration-aligned).
	w := []AvailabilityWindow{{ID: "w1", Weekday: 2, StartTime: "09:00:00", EndTime: "11:00:00", Timezone: "UTC"}}
	busy := []Slot{{StartsAt: "2026-07-07T09:30:00Z", EndsAt: "2026-07-07T10:00:00Z"}}
	slots := mustSlots(t, w, nil, busy, 60, utc(2026, time.July, 6, 0, 0), utc(2026, time.July, 13, 0, 0))
	if len(slots) != 1 || slots[0].StartsAt != "2026-07-07T10:00:00Z" {
		t.Fatalf("slots = %v, want only 10:00", slots)
	}
}

func TestComputeSlots_InvalidTimezoneErrors(t *testing.T) {
	w := []AvailabilityWindow{{ID: "w1", Weekday: 2, StartTime: "09:00:00", EndTime: "11:00:00", Timezone: "Mars/Olympus"}}
	if _, err := computeSlots(w, nil, nil, 60, utc(2026, time.July, 6, 0, 0), utc(2026, time.July, 13, 0, 0)); err == nil {
		t.Fatal("expected error for invalid IANA zone")
	}
}

func TestComputeSlots_NonPositiveDurationErrors(t *testing.T) {
	if _, err := computeSlots(nil, nil, nil, 0, utc(2026, time.July, 6, 0, 0), utc(2026, time.July, 13, 0, 0)); err == nil {
		t.Fatal("expected error for zero slot duration")
	}
}
