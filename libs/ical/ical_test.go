package ical

import (
	"strings"
	"testing"
	"time"
)

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("parse time %q: %v", s, err)
	}
	return tm
}

// unfold reverses RFC 5545 line folding: a CRLF immediately followed by a
// single space or tab is a continuation, not a line break.
func unfold(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n ", "")
	raw = strings.ReplaceAll(raw, "\r\n\t", "")
	lines := strings.Split(strings.TrimRight(raw, "\r\n"), "\r\n")
	return lines
}

// assertStructure validates BEGIN/END nesting and required VEVENT properties
// appear, in order, once unfolded. This stands in for round-trip parsing —
// no ICS parser is vendored in this repo (grepped go.sum before writing this
// test), and the brief for S3 says not to add one; a structural check plus
// an explicit fold/unfold round-trip below is the intended substitute.
func assertStructure(t *testing.T, raw string, wantVEvents int) {
	t.Helper()
	lines := unfold(raw)
	if len(lines) < 2 || lines[0] != "BEGIN:VCALENDAR" || lines[len(lines)-1] != "END:VCALENDAR" {
		t.Fatalf("not a well-formed VCALENDAR: first=%q last=%q", lines[0], lines[len(lines)-1])
	}
	var sawVersion, sawProdID, sawMethod bool
	depth := 0
	vevents := 0
	requiredInEvent := map[string]bool{}
	requiredProps := []string{"UID", "DTSTAMP", "DTSTART", "DTEND", "STATUS"}
	for _, line := range lines {
		switch line {
		case "BEGIN:VEVENT":
			depth++
			requiredInEvent = map[string]bool{}
			continue
		case "END:VEVENT":
			depth--
			for _, p := range requiredProps {
				if !requiredInEvent[p] {
					t.Fatalf("VEVENT missing required property %s", p)
				}
			}
			vevents++
			continue
		}
		if line == "VERSION:2.0" {
			sawVersion = true
		}
		if strings.HasPrefix(line, "PRODID:") {
			sawProdID = true
		}
		if line == "METHOD:PUBLISH" {
			sawMethod = true
		}
		if depth == 1 {
			for _, p := range requiredProps {
				if strings.HasPrefix(line, p+":") {
					requiredInEvent[p] = true
				}
			}
		}
	}
	if !sawVersion || !sawProdID || !sawMethod {
		t.Fatalf("missing calendar-level property: version=%v prodid=%v method=%v", sawVersion, sawProdID, sawMethod)
	}
	if depth != 0 {
		t.Fatalf("unbalanced BEGIN/END:VEVENT, depth=%d", depth)
	}
	if vevents != wantVEvents {
		t.Fatalf("got %d VEVENTs, want %d", vevents, wantVEvents)
	}
	// CRLF line endings throughout, per RFC 5545 §3.1.
	if strings.Contains(strings.ReplaceAll(raw, "\r\n", ""), "\n") {
		t.Fatalf("found a bare LF outside of an escaped \\n token")
	}
}

func TestFeedStructure(t *testing.T) {
	cases := []struct {
		name     string
		bookings []Booking
	}{
		{
			name: "single confirmed booking",
			bookings: []Booking{{
				ID:       "b1",
				StartsAt: mustTime(t, "2026-08-01T10:00:00Z"),
				EndsAt:   mustTime(t, "2026-08-01T10:30:00Z"),
				Status:   "confirmed",
				Purpose:  "Quarterly check-in",
			}},
		},
		{
			name: "confirmed + cancelled together",
			bookings: []Booking{
				{ID: "b1", StartsAt: mustTime(t, "2026-08-01T10:00:00Z"), EndsAt: mustTime(t, "2026-08-01T10:30:00Z"), Status: "confirmed", Purpose: "Kickoff"},
				{ID: "b2", StartsAt: mustTime(t, "2026-08-02T10:00:00Z"), EndsAt: mustTime(t, "2026-08-02T10:30:00Z"), Status: "cancelled", Purpose: "Follow-up"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := Feed(tc.bookings, "example.com", mustTime(t, "2026-07-06T00:00:00Z"))
			assertStructure(t, raw, len(tc.bookings))
		})
	}
}

func TestCancelledBookingRendersStatusCancelled(t *testing.T) {
	raw := Feed([]Booking{{
		ID:       "cancelled-1",
		StartsAt: mustTime(t, "2026-08-01T10:00:00Z"),
		EndsAt:   mustTime(t, "2026-08-01T10:30:00Z"),
		Status:   "cancelled",
		Purpose:  "Was going to meet",
	}}, "example.com", mustTime(t, "2026-07-06T00:00:00Z"))
	if !strings.Contains(raw, "STATUS:CANCELLED") {
		t.Fatalf("cancelled booking must render STATUS:CANCELLED, got:\n%s", raw)
	}
	if strings.Contains(raw, "STATUS:CONFIRMED") {
		t.Fatalf("cancelled booking must not also render STATUS:CONFIRMED")
	}
}

func TestConfirmedBookingRendersStatusConfirmed(t *testing.T) {
	raw := Feed([]Booking{{
		ID:       "confirmed-1",
		StartsAt: mustTime(t, "2026-08-01T10:00:00Z"),
		EndsAt:   mustTime(t, "2026-08-01T10:30:00Z"),
		Status:   "confirmed",
		Purpose:  "Meeting",
	}}, "example.com", mustTime(t, "2026-07-06T00:00:00Z"))
	if !strings.Contains(raw, "STATUS:CONFIRMED") {
		t.Fatalf("confirmed booking must render STATUS:CONFIRMED, got:\n%s", raw)
	}
}

func TestUIDStablePerBooking(t *testing.T) {
	raw := Feed([]Booking{{
		ID:       "abc-123",
		StartsAt: mustTime(t, "2026-08-01T10:00:00Z"),
		EndsAt:   mustTime(t, "2026-08-01T10:30:00Z"),
		Status:   "confirmed",
		Purpose:  "Meeting",
	}}, "collective.example", mustTime(t, "2026-07-06T00:00:00Z"))
	if !strings.Contains(raw, "UID:booking-abc-123@collective.example") {
		t.Fatalf("expected stable UID, got:\n%s", raw)
	}
}

func TestSummaryIsFirstLineOnly(t *testing.T) {
	// SUMMARY comes from Title (a caller-built human label), never the
	// freetext Purpose — a multi-line Title is still defensively clipped to
	// its first line.
	title := "Line one of the title\nLine two should not appear in SUMMARY\nLine three either"
	purpose := "Line one of the purpose\nLine two should not appear in SUMMARY\nLine three either"
	raw := Feed([]Booking{{
		ID:       "multi-1",
		StartsAt: mustTime(t, "2026-08-01T10:00:00Z"),
		EndsAt:   mustTime(t, "2026-08-01T10:30:00Z"),
		Status:   "confirmed",
		Title:    title,
		Purpose:  purpose,
	}}, "example.com", mustTime(t, "2026-07-06T00:00:00Z"))
	lines := unfold(raw)
	var summary string
	for _, l := range lines {
		if strings.HasPrefix(l, "SUMMARY:") {
			summary = strings.TrimPrefix(l, "SUMMARY:")
		}
	}
	if summary != "Line one of the title" {
		t.Fatalf("SUMMARY must be first line only, got %q", summary)
	}
	// The full purpose (all three lines, escaped) must still appear in
	// DESCRIPTION — nothing is silently dropped, just relocated.
	var description string
	for _, l := range lines {
		if strings.HasPrefix(l, "DESCRIPTION:") {
			description = strings.TrimPrefix(l, "DESCRIPTION:")
		}
	}
	wantDescription := `Line one of the purpose\nLine two should not appear in SUMMARY\nLine three either`
	if !strings.HasPrefix(description, wantDescription) {
		t.Fatalf("DESCRIPTION must carry the full purpose, got %q", description)
	}
}

func TestEscapingOfSpecialCharacters(t *testing.T) {
	purpose := `Discuss pricing; budget, and scope\notes for backslash: C:\path`
	raw := Feed([]Booking{{
		ID:       "escape-1",
		StartsAt: mustTime(t, "2026-08-01T10:00:00Z"),
		EndsAt:   mustTime(t, "2026-08-01T10:30:00Z"),
		Status:   "confirmed",
		Purpose:  purpose,
	}}, "example.com", mustTime(t, "2026-07-06T00:00:00Z"))
	lines := unfold(raw)
	var description string
	for _, l := range lines {
		if strings.HasPrefix(l, "DESCRIPTION:") {
			description = strings.TrimPrefix(l, "DESCRIPTION:")
			break
		}
	}
	want := `Discuss pricing\; budget\, and scope\\notes for backslash: C:\\path`
	if !strings.HasPrefix(description, want) {
		t.Fatalf("escaping mismatch:\ngot:  %q\nwant prefix: %q", description, want)
	}
}

func TestNewlineEscapedAsLiteralBackslashN(t *testing.T) {
	purpose := "First line\nSecond line\r\nThird line (CRLF above)"
	raw := Feed([]Booking{{
		ID:       "newline-1",
		StartsAt: mustTime(t, "2026-08-01T10:00:00Z"),
		EndsAt:   mustTime(t, "2026-08-01T10:30:00Z"),
		Status:   "confirmed",
		Purpose:  purpose,
	}}, "example.com", mustTime(t, "2026-07-06T00:00:00Z"))
	lines := unfold(raw)
	var description string
	for _, l := range lines {
		if strings.HasPrefix(l, "DESCRIPTION:") {
			description = strings.TrimPrefix(l, "DESCRIPTION:")
			break
		}
	}
	want := `First line\nSecond line\nThird line (CRLF above)`
	if !strings.HasPrefix(description, want) {
		t.Fatalf("newline escaping mismatch:\ngot:  %q\nwant prefix: %q", description, want)
	}
	// No raw CR or LF may appear inside the folded content line itself (only
	// the CRLF fold/line-ending separators, stripped by unfold above).
	if strings.ContainsAny(description, "\r\n") {
		t.Fatalf("DESCRIPTION must not contain a raw newline: %q", description)
	}
}

func TestLineFoldingExactBoundary(t *testing.T) {
	// A SUMMARY long enough to force at least two folds. Each physical line
	// (CRLF excluded) must be exactly foldLimit octets except the last, and
	// every continuation line must start with exactly one leading space.
	longSummary := strings.Repeat("A", 200)
	raw := Feed([]Booking{{
		ID:       "fold-1",
		StartsAt: mustTime(t, "2026-08-01T10:00:00Z"),
		EndsAt:   mustTime(t, "2026-08-01T10:30:00Z"),
		Status:   "confirmed",
		Title:    longSummary,
		Purpose:  longSummary,
	}}, "example.com", mustTime(t, "2026-07-06T00:00:00Z"))

	// Locate the raw (still-folded) SUMMARY content line block: from
	// "SUMMARY:" up to the next "\r\n" that is NOT followed by a space.
	idx := strings.Index(raw, "SUMMARY:")
	if idx < 0 {
		t.Fatalf("SUMMARY not found")
	}
	rest := raw[idx:]
	end := len(rest)
	for i := 0; i+3 <= len(rest); i++ {
		if rest[i] == '\r' && rest[i+1] == '\n' && (i+2 >= len(rest) || rest[i+2] != ' ') {
			end = i
			break
		}
	}
	block := rest[:end]
	physicalLines := strings.Split(block, "\r\n")
	if len(physicalLines) < 3 {
		t.Fatalf("expected SUMMARY to fold across at least 3 physical lines for a 200-char value, got %d: %q", len(physicalLines), block)
	}
	for i, pl := range physicalLines {
		if i == len(physicalLines)-1 {
			if len(pl) > foldLimit {
				t.Fatalf("last physical line exceeds fold limit: %d octets", len(pl))
			}
			continue
		}
		if len(pl) != foldLimit {
			t.Fatalf("physical line %d must be exactly %d octets, got %d: %q", i, foldLimit, len(pl), pl)
		}
		if i > 0 {
			if pl[0] != ' ' {
				t.Fatalf("continuation line %d must start with exactly one space, got %q", i, pl[:1])
			}
			if len(pl) > 1 && pl[1] == ' ' {
				t.Fatalf("continuation line %d has more than one leading space", i)
			}
		}
	}

	// Un-folding must reconstruct the exact original logical value.
	unfolded := strings.ReplaceAll(block, "\r\n ", "")
	want := "SUMMARY:" + longSummary
	if unfolded != want {
		t.Fatalf("un-folded SUMMARY mismatch:\ngot:  %q\nwant: %q", unfolded, want)
	}
}

func TestFoldRoundTripsArbitraryLongDescription(t *testing.T) {
	purpose := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 20)
	raw := Feed([]Booking{{
		ID:       "fold-2",
		StartsAt: mustTime(t, "2026-08-01T10:00:00Z"),
		EndsAt:   mustTime(t, "2026-08-01T10:30:00Z"),
		Status:   "confirmed",
		Purpose:  purpose,
	}}, "example.com", mustTime(t, "2026-07-06T00:00:00Z"))
	lines := unfold(raw)
	var description string
	for _, l := range lines {
		if strings.HasPrefix(l, "DESCRIPTION:") {
			description = strings.TrimPrefix(l, "DESCRIPTION:")
			break
		}
	}
	link := "https://example.com/bookings/fold-2"
	want := escapeText(purpose + "\n\n" + link)
	if description != want {
		t.Fatalf("round-tripped DESCRIPTION mismatch:\ngot:  %q\nwant: %q", description, want)
	}
}

func TestEmptyFeedIsStillWellFormed(t *testing.T) {
	raw := Feed(nil, "example.com", mustTime(t, "2026-07-06T00:00:00Z"))
	assertStructure(t, raw, 0)
}
