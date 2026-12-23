// Package icalutil parses raw iCalendar (RFC 5545) text into flattened busy
// intervals. Shared by the ical and caldav adapters (ADR-0162 §5/§6) — both
// protocols hand over raw VEVENT text; only the transport (HTTP GET vs
// CalDAV REPORT) differs. RRULE expansion happens HERE, at the adapter
// boundary — the spine never sees a recurrence rule, only flattened
// BusyInterval rows (ADR-0162 §5).
package icalutil

import (
	"bufio"
	"strings"
	"time"

	"github.com/teambition/rrule-go"

	"github.com/eyelock/collective/domain/schedule"
)

// VEvent is one parsed VEVENT block, before recurrence expansion.
type VEvent struct {
	UID     string
	Start   time.Time
	End     time.Time
	AllDay  bool
	RRule   string      // raw RRULE value, "" when the event does not recur
	ExDates []time.Time // EXDATE exceptions, if any
	Status  string      // CONFIRMED | TENTATIVE | CANCELLED (default CONFIRMED)
	Transp  string      // OPAQUE (busy, default) | TRANSPARENT (free — excluded)
}

// isBusy reports whether the event should count against free/busy at all —
// a cancelled or explicitly free ("transparent") event is not busy time.
func (v VEvent) isBusy() bool {
	return v.Status != "CANCELLED" && v.Transp != "TRANSPARENT"
}

// unfoldLines joins RFC 5545 folded continuation lines (a line beginning with
// a single space or tab is a continuation of the previous line) and
// normalizes CRLF/LF.
func unfoldLines(data []byte) []string {
	raw := strings.ReplaceAll(string(data), "\r\n", "\n")
	scanner := bufio.NewScanner(strings.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var lines []string
	for scanner.Scan() {
		line := scanner.Text()
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(lines) > 0 {
			lines[len(lines)-1] += line[1:]
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// splitProp splits one unfolded content line into name (with params) and
// value at the first unescaped colon.
func splitProp(line string) (name, value string, ok bool) {
	idx := strings.Index(line, ":")
	if idx < 0 {
		return "", "", false
	}
	return line[:idx], line[idx+1:], true
}

// propTZID extracts the TZID parameter from a property name segment
// ("DTSTART;TZID=America/New_York" -> "America/New_York"), "" when absent.
func propTZID(name string) string {
	for _, part := range strings.Split(name, ";") {
		if strings.HasPrefix(strings.ToUpper(part), "TZID=") {
			return part[len("TZID="):]
		}
	}
	return ""
}

// baseName strips parameters from a property name ("DTSTART;TZID=..." -> "DTSTART").
func baseName(name string) string {
	if idx := strings.Index(name, ";"); idx >= 0 {
		return name[:idx]
	}
	return name
}

// parseDateTime parses a DTSTART/DTEND/EXDATE value in any of the RFC 5545
// shapes: floating local time, UTC ("Z" suffix), or TZID-qualified. Falls
// back to UTC when a named zone can't be loaded (a malformed or unknown TZID
// must not crash the poll — the busy interval is just resolved as UTC).
func parseDateTime(value, tzid string) (t time.Time, allDay bool, err error) {
	value = strings.TrimSpace(value)
	switch {
	case len(value) == 8:
		// DATE value (all-day): YYYYMMDD.
		t, err = time.ParseInLocation("20060102", value, time.UTC)
		return t, true, err
	case strings.HasSuffix(value, "Z"):
		t, err = time.Parse("20060102T150405Z", value)
		return t, false, err
	case tzid != "":
		loc, lerr := time.LoadLocation(tzid)
		if lerr != nil {
			loc = time.UTC
		}
		t, err = time.ParseInLocation("20060102T150405", value, loc)
		return t, false, err
	default:
		t, err = time.ParseInLocation("20060102T150405", value, time.UTC)
		return t, false, err
	}
}

// ParseEvents extracts every VEVENT block from raw iCalendar text. Malformed
// individual events are skipped rather than failing the whole feed — a
// stale poll on 999 good events plus 1 bad one should still update busy data.
func ParseEvents(data []byte) []VEvent {
	var out []VEvent
	var cur map[string]string
	var curTZID map[string]string
	inEvent := false

	flush := func() {
		if cur == nil {
			return
		}
		ev, ok := buildEvent(cur, curTZID)
		if ok {
			out = append(out, ev)
		}
		cur = nil
		curTZID = nil
	}

	for _, line := range unfoldLines(data) {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.EqualFold(trimmed, "BEGIN:VEVENT"):
			inEvent = true
			cur = map[string]string{}
			curTZID = map[string]string{}
			continue
		case strings.EqualFold(trimmed, "END:VEVENT"):
			inEvent = false
			flush()
			continue
		}
		if !inEvent {
			continue
		}
		name, value, ok := splitProp(line)
		if !ok {
			continue
		}
		key := strings.ToUpper(baseName(name))
		cur[key] = value
		if tz := propTZID(name); tz != "" {
			curTZID[key] = tz
		}
	}
	return out
}

// buildEvent assembles one VEvent from a VEVENT's collected properties.
// ok=false skips events missing the fields needed to place them in time.
func buildEvent(props, tzids map[string]string) (VEvent, bool) {
	dtstartRaw, hasStart := props["DTSTART"]
	if !hasStart {
		return VEvent{}, false
	}
	start, allDay, err := parseDateTime(dtstartRaw, tzids["DTSTART"])
	if err != nil {
		return VEvent{}, false
	}

	var end time.Time
	if dtendRaw, ok := props["DTEND"]; ok {
		e, _, err := parseDateTime(dtendRaw, tzids["DTEND"])
		if err != nil {
			return VEvent{}, false
		}
		end = e
	} else if dur, ok := props["DURATION"]; ok {
		d, err := parseISODuration(dur)
		if err != nil {
			return VEvent{}, false
		}
		end = start.Add(d)
	} else if allDay {
		end = start.AddDate(0, 0, 1)
	} else {
		// No end and no duration is malformed for a timed event — skip rather
		// than guess a busy window that might not exist.
		return VEvent{}, false
	}
	if !end.After(start) {
		return VEvent{}, false
	}

	ev := VEvent{
		UID:    props["UID"],
		Start:  start,
		End:    end,
		AllDay: allDay,
		RRule:  props["RRULE"],
		Status: strings.ToUpper(strings.TrimSpace(props["STATUS"])),
		Transp: strings.ToUpper(strings.TrimSpace(props["TRANSP"])),
	}
	if ex, ok := props["EXDATE"]; ok {
		for _, part := range strings.Split(ex, ",") {
			t, _, err := parseDateTime(part, tzids["EXDATE"])
			if err == nil {
				ev.ExDates = append(ev.ExDates, t)
			}
		}
	}
	if ev.Status == "" {
		ev.Status = "CONFIRMED"
	}
	return ev, true
}

// parseISODuration parses the small subset of ISO-8601 durations RFC 5545
// DURATION values use (PnDTnHnMnS — weeks or a bare "PnW" also supported).
func parseISODuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), "+")
	s = strings.TrimPrefix(s, "P")
	var d time.Duration
	var num strings.Builder
	inTime := false
	for _, r := range s {
		switch {
		case r == 'T':
			inTime = true
		case r >= '0' && r <= '9':
			num.WriteRune(r)
		default:
			n := parseIntSafe(num.String())
			num.Reset()
			switch r {
			case 'W':
				d += time.Duration(n) * 7 * 24 * time.Hour
			case 'D':
				d += time.Duration(n) * 24 * time.Hour
			case 'H':
				d += time.Duration(n) * time.Hour
			case 'M':
				if inTime {
					d += time.Duration(n) * time.Minute
				} else {
					d += time.Duration(n) * 30 * 24 * time.Hour // month is not exact; DURATION rarely uses it
				}
			case 'S':
				d += time.Duration(n) * time.Second
			}
		}
	}
	if neg {
		d = -d
	}
	return d, nil
}

func parseIntSafe(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return n
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// ExpandBusy flattens events (recurring or not) into BusyInterval rows
// overlapping [from, to). Cancelled and TRANSPARENT ("free") events are
// excluded — they are not busy time even though they exist on the calendar.
func ExpandBusy(events []VEvent, from, to time.Time) []schedule.BusyInterval {
	var out []schedule.BusyInterval
	for _, ev := range events {
		if !ev.isBusy() {
			continue
		}
		duration := ev.End.Sub(ev.Start)
		if ev.RRule == "" {
			if ev.Start.Before(to) && ev.End.After(from) {
				out = append(out, schedule.BusyInterval{StartsAt: ev.Start.UTC(), EndsAt: ev.End.UTC()})
			}
			continue
		}
		opt, err := rrule.StrToROptionInLocation(ev.RRule, ev.Start.Location())
		if err != nil {
			continue
		}
		opt.Dtstart = ev.Start
		rr, err := rrule.NewRRule(*opt)
		if err != nil {
			continue
		}
		excluded := map[time.Time]bool{}
		for _, ex := range ev.ExDates {
			excluded[ex.UTC()] = true
		}
		// Widen the query window by the event duration so an occurrence that
		// starts before `from` but is still running when the window opens is
		// not missed.
		for _, occStart := range rr.Between(from.Add(-duration), to, true) {
			if excluded[occStart.UTC()] {
				continue
			}
			occEnd := occStart.Add(duration)
			if occStart.Before(to) && occEnd.After(from) {
				out = append(out, schedule.BusyInterval{StartsAt: occStart.UTC(), EndsAt: occEnd.UTC()})
			}
		}
	}
	return out
}
