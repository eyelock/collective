// slots.go — bookable-slot computation (ADR-0162 §5): pure functions over
// windows/exceptions/busy data, no DB access, so DST correctness is
// unit-testable without a live Postgres.
//
// Bookable time = (weekly windows for that weekday, in the partner's tz) −
// (dated exception blocks) − (external busy intervals) − (existing holds +
// confirmed bookings), emitted as discrete slots of the bookee's configured
// duration.
package schedule

import (
	"fmt"
	"sort"
	"time"
)

// computeSlots returns every discrete, free slot of slotMinutes length that
// starts within [from, to). windows/exceptions/busy come from the store;
// exceptions and busy are both already filtered to overlap [from, to).
//
// DST follows the IANA zone on each window (never a fixed offset): a window's
// local start/end time is resolved via time.Date in its own *time.Location for
// each calendar date it applies to, so a spring-forward/fall-back date yields
// the correct absolute instants and slot count for that day.
func computeSlots(windows []AvailabilityWindow, exceptions []AvailabilityException, busy []Slot, slotMinutes int, from, to time.Time) ([]Slot, error) {
	if slotMinutes <= 0 {
		return nil, fmt.Errorf("computeSlots: slot duration must be positive, got %d", slotMinutes)
	}
	duration := time.Duration(slotMinutes) * time.Minute

	busyRanges, err := parseSlotRanges(busy)
	if err != nil {
		return nil, err
	}
	blocks, opens, err := splitExceptions(exceptions)
	if err != nil {
		return nil, err
	}

	var candidates []timeRange
	for _, w := range windows {
		loc, err := time.LoadLocation(w.Timezone)
		if err != nil {
			return nil, fmt.Errorf("computeSlots: window %s: %w", w.ID, err)
		}
		ranges, err := windowRangesInHorizon(w, loc, from, to)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, ranges...)
	}
	// Dated 'open' exceptions add availability outside the weekly windows —
	// modelled as full-day ranges on each date in the exception's span (the
	// exception carries no time-of-day, only a date range).
	candidates = append(candidates, opens...)

	// Subtract blocks and busy time from every candidate range, then slice each
	// survivor into discrete, duration-aligned slots. Initialized (not nil) so
	// a zero-slot day marshals as "[]", not "null" — bare-array pagination
	// contract (ADR-0139) holds even on the empty case.
	out := []Slot{}
	for _, c := range candidates {
		free := subtractRanges([]timeRange{c}, blocks)
		free = subtractRanges(free, busyRanges)
		for _, f := range free {
			for cursor := f.start; !cursor.Add(duration).After(f.end); cursor = cursor.Add(duration) {
				slotEnd := cursor.Add(duration)
				if cursor.Before(from) || !slotEnd.After(from) || !cursor.Before(to) {
					continue
				}
				out = append(out, Slot{
					StartsAt: cursor.UTC().Format(time.RFC3339),
					EndsAt:   slotEnd.UTC().Format(time.RFC3339),
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartsAt < out[j].StartsAt })
	return out, nil
}

// timeRange is an absolute [start, end) instant range.
type timeRange struct {
	start, end time.Time
}

// windowRangesInHorizon expands one weekly window into its concrete date
// occurrences within [from, to), each resolved via time.Date in loc so the
// UTC offset is whatever that specific date's DST rule says it is.
func windowRangesInHorizon(w AvailabilityWindow, loc *time.Location, from, to time.Time) ([]timeRange, error) {
	startT, err := time.Parse("15:04:05", w.StartTime)
	if err != nil {
		return nil, fmt.Errorf("computeSlots: window %s start_time: %w", w.ID, err)
	}
	endT, err := time.Parse("15:04:05", w.EndTime)
	if err != nil {
		return nil, fmt.Errorf("computeSlots: window %s end_time: %w", w.ID, err)
	}
	var out []timeRange
	// Walk one calendar day at a time in loc, from a day before `from` (in case
	// `from` falls mid-window) through `to`.
	cursor := from.In(loc).AddDate(0, 0, -1)
	end := to.In(loc)
	for !cursor.After(end) {
		if int(cursor.Weekday()) == w.Weekday {
			y, m, d := cursor.Date()
			rangeStart := time.Date(y, m, d, startT.Hour(), startT.Minute(), startT.Second(), 0, loc)
			rangeEnd := time.Date(y, m, d, endT.Hour(), endT.Minute(), endT.Second(), 0, loc)
			if rangeEnd.After(rangeStart) {
				out = append(out, timeRange{start: rangeStart, end: rangeEnd})
			}
		}
		cursor = cursor.AddDate(0, 0, 1)
	}
	return out, nil
}

// splitExceptions parses each exception's date span into a timeRange, sorted
// into 'block' and 'open' buckets. Both ends of a date range are treated as
// whole calendar days in UTC — exceptions carry no timezone of their own
// (the note is descriptive text, not a computed instant), so this is a
// deliberately coarse, date-only cut.
func splitExceptions(exceptions []AvailabilityException) (blocks, opens []timeRange, err error) {
	for _, e := range exceptions {
		start, err := time.Parse("2006-01-02", e.StartDate)
		if err != nil {
			return nil, nil, fmt.Errorf("computeSlots: exception %s start_date: %w", e.ID, err)
		}
		end, err := time.Parse("2006-01-02", e.EndDate)
		if err != nil {
			return nil, nil, fmt.Errorf("computeSlots: exception %s end_date: %w", e.ID, err)
		}
		r := timeRange{start: start, end: end.AddDate(0, 0, 1)} // end_date is inclusive
		if e.Kind == "block" {
			blocks = append(blocks, r)
		} else {
			opens = append(opens, r)
		}
	}
	return blocks, opens, nil
}

// parseSlotRanges converts the wire Slot shape (RFC3339 strings) back to
// timeRanges for interval arithmetic.
func parseSlotRanges(slots []Slot) ([]timeRange, error) {
	out := make([]timeRange, 0, len(slots))
	for _, s := range slots {
		start, err := time.Parse(time.RFC3339, s.StartsAt)
		if err != nil {
			return nil, fmt.Errorf("computeSlots: busy interval start: %w", err)
		}
		end, err := time.Parse(time.RFC3339, s.EndsAt)
		if err != nil {
			return nil, fmt.Errorf("computeSlots: busy interval end: %w", err)
		}
		out = append(out, timeRange{start: start, end: end})
	}
	return out, nil
}

// subtractRanges removes every range in cut from every range in from,
// returning the surviving fragments (a range may split into zero, one, or
// two fragments per overlapping cut).
func subtractRanges(from, cut []timeRange) []timeRange {
	out := from
	for _, c := range cut {
		var next []timeRange
		for _, f := range out {
			if !c.start.Before(f.end) || !c.end.After(f.start) {
				// No overlap.
				next = append(next, f)
				continue
			}
			if c.start.After(f.start) {
				next = append(next, timeRange{start: f.start, end: c.start})
			}
			if c.end.Before(f.end) {
				next = append(next, timeRange{start: c.end, end: f.end})
			}
		}
		out = next
	}
	return out
}
