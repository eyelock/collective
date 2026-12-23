package icalutil

import (
	"testing"
	"time"
)

const fixtureICS = `BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VEVENT
UID:single-event-1@example.com
DTSTART:20260710T090000Z
DTEND:20260710T100000Z
STATUS:CONFIRMED
END:VEVENT
BEGIN:VEVENT
UID:recurring-standup@example.com
DTSTART:20260706T090000Z
DTEND:20260706T091500Z
RRULE:FREQ=DAILY;COUNT=10
END:VEVENT
BEGIN:VEVENT
UID:cancelled@example.com
DTSTART:20260711T090000Z
DTEND:20260711T100000Z
STATUS:CANCELLED
END:VEVENT
BEGIN:VEVENT
UID:free-time@example.com
DTSTART:20260712T090000Z
DTEND:20260712T100000Z
TRANSP:TRANSPARENT
END:VEVENT
END:VCALENDAR
`

func TestParseEventsAndExpandBusy(t *testing.T) {
	events := ParseEvents([]byte(fixtureICS))
	if len(events) != 4 {
		t.Fatalf("expected 4 parsed VEVENTs, got %d", len(events))
	}

	from := time.Date(2026, 7, 6, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC)
	busy := ExpandBusy(events, from, to)

	// Single event: 1. Recurring standup COUNT=10 daily from 2026-07-06: all 10
	// fall within the window. Cancelled and TRANSPARENT are excluded.
	if got, want := len(busy), 11; got != want {
		t.Fatalf("expected %d busy intervals (1 single + 10 recurring), got %d: %+v", want, got, busy)
	}
	for _, b := range busy {
		if !b.EndsAt.After(b.StartsAt) {
			t.Errorf("busy interval %+v has non-positive duration", b)
		}
	}
}

func TestExpandBusyRespectsHorizon(t *testing.T) {
	events := ParseEvents([]byte(fixtureICS))
	// Narrow window excludes the single one-off event (2026-07-10).
	from := time.Date(2026, 7, 6, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 7, 9, 0, 0, 0, 0, time.UTC)
	busy := ExpandBusy(events, from, to)
	for _, b := range busy {
		if b.StartsAt.After(to) {
			t.Errorf("busy interval %+v starts after horizon end %v", b, to)
		}
	}
	if len(busy) == 0 {
		t.Fatal("expected at least the recurring standups within the narrow window")
	}
}

func TestParseAllDayEvent(t *testing.T) {
	const ics = `BEGIN:VCALENDAR
BEGIN:VEVENT
UID:all-day@example.com
DTSTART;VALUE=DATE:20260715
DTEND;VALUE=DATE:20260716
END:VEVENT
END:VCALENDAR
`
	events := ParseEvents([]byte(ics))
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if !events[0].AllDay {
		t.Error("expected AllDay=true for a DATE-value event")
	}
	if events[0].End.Sub(events[0].Start) != 24*time.Hour {
		t.Errorf("expected a 24h all-day span, got %v", events[0].End.Sub(events[0].Start))
	}
}

func TestParseMalformedEventSkipped(t *testing.T) {
	const ics = `BEGIN:VCALENDAR
BEGIN:VEVENT
UID:no-start@example.com
DTEND:20260710T100000Z
END:VEVENT
BEGIN:VEVENT
UID:good@example.com
DTSTART:20260710T090000Z
DTEND:20260710T100000Z
END:VEVENT
END:VCALENDAR
`
	events := ParseEvents([]byte(ics))
	if len(events) != 1 {
		t.Fatalf("expected the malformed event to be skipped, got %d events", len(events))
	}
	if events[0].UID != "good@example.com" {
		t.Errorf("expected the well-formed event to survive, got %q", events[0].UID)
	}
}
