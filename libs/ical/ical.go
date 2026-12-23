// Package ical renders RFC 5545 VCALENDAR/VEVENT text from bookings — the
// generator shared by the Schedule spine's per-booking download and outbound
// feed (ADR-0162 §6, S3). Read-only rendering only; there is no parser here,
// by design (v1 has no inbound-ICS deliverable, see epic #494).
package ical

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// prodID identifies Collective as the generating product (RFC 5545 §3.7.3).
const prodID = "-//Collective//Schedule Spine//EN"

// icsTimeFormat is the UTC "form #2" DATE-TIME (RFC 5545 §3.3.5): YYYYMMDDTHHMMSSZ.
const icsTimeFormat = "20060102T150405Z"

// foldLimit is the maximum octets per physical line, CRLF excluded (RFC 5545 §3.1).
const foldLimit = 75

// Booking is the read-only projection ical needs to render one VEVENT. It is
// deliberately narrower than gateway's BookingSummary so this package has no
// dependency on the gateway module.
type Booking struct {
	ID       string
	StartsAt time.Time
	EndsAt   time.Time
	// Status is the calendar-relevant subset: "confirmed" or "cancelled".
	// Any other value renders as CONFIRMED (holds/declines/expiries never
	// reach this package — callers filter before rendering).
	Status string
	// Title is the calendar SUMMARY — a human-legible label the caller
	// builds (e.g. "Sam / Kai Collective Meeting"), NOT the freetext
	// Purpose. Purpose is often a private note to the other party ("just
	// want to talk about X") and makes an unreadable, sometimes awkward
	// calendar-app title; it still rides DESCRIPTION in full.
	Title   string
	Purpose string
}

// Feed renders a VCALENDAR containing one VEVENT per booking, METHOD:PUBLISH
// (both the per-booking download and the multi-booking outbound feed use this
// same wrapper — a single booking is just a one-element slice).
//
// host names both the UID domain and the booking-detail link
// (https://<host>/bookings/<id>) — always the configured public host, never
// hardcoded, so a single generator serves every environment (dev/prod).
// generatedAt stamps DTSTAMP for every event in the feed.
func Feed(bookings []Booking, host string, generatedAt time.Time) string {
	var b strings.Builder
	writeLine(&b, "BEGIN:VCALENDAR")
	writeLine(&b, "VERSION:2.0")
	writeProp(&b, "PRODID", prodID)
	writeLine(&b, "METHOD:PUBLISH")
	for _, bk := range bookings {
		writeVEvent(&b, bk, host, generatedAt)
	}
	writeLine(&b, "END:VCALENDAR")
	return b.String()
}

func writeVEvent(b *strings.Builder, bk Booking, host string, generatedAt time.Time) {
	writeLine(b, "BEGIN:VEVENT")
	// Stable per booking — a re-fetch of the same feed must not create a
	// duplicate event in the subscriber's calendar (RFC 5545 §3.8.4.7).
	writeProp(b, "UID", fmt.Sprintf("booking-%s@%s", bk.ID, host))
	writeProp(b, "DTSTAMP", generatedAt.UTC().Format(icsTimeFormat))
	writeProp(b, "DTSTART", bk.StartsAt.UTC().Format(icsTimeFormat))
	writeProp(b, "DTEND", bk.EndsAt.UTC().Format(icsTimeFormat))
	writeProp(b, "SUMMARY", escapeText(firstLine(bk.Title)))
	link := fmt.Sprintf("https://%s/bookings/%s", host, bk.ID)
	writeProp(b, "DESCRIPTION", escapeText(bk.Purpose+"\n\n"+link))
	status := "CONFIRMED"
	if bk.Status == "cancelled" {
		// A cancelled booking must still render — disappearing silently from
		// a feed rebuild leaves a phantom busy block in the subscriber's
		// calendar with no way to tell it was released (ADR-0162 §6).
		status = "CANCELLED"
	}
	writeProp(b, "STATUS", status)
	writeLine(b, "END:VEVENT")
}

// writeProp writes one folded "NAME:VALUE" content line.
func writeProp(b *strings.Builder, name, value string) {
	writeLine(b, name+":"+value)
}

// writeLine folds s to RFC 5545's 75-octet limit and terminates it with CRLF
// (mandatory line ending regardless of platform, per §3.1).
func writeLine(b *strings.Builder, s string) {
	b.WriteString(fold(s))
	b.WriteString("\r\n")
}

// fold splits a logical content line into RFC 5545 folded physical lines: the
// first line holds up to foldLimit octets, every continuation line is a
// single leading space plus up to foldLimit-1 more octets. Cuts never split a
// multi-byte UTF-8 sequence, so folding a foldLimit-octet-safe cut may leave a
// physical line marginally shorter than the limit but never longer.
func fold(s string) string {
	if len(s) <= foldLimit {
		return s
	}
	var out strings.Builder
	remaining := s
	first := true
	for len(remaining) > 0 {
		limit := foldLimit
		if !first {
			limit = foldLimit - 1 // reserve the leading space octet
		}
		if len(remaining) <= limit {
			if !first {
				out.WriteString("\r\n ")
			}
			out.WriteString(remaining)
			break
		}
		cut := limit
		for cut > 0 && !utf8.RuneStart(remaining[cut]) {
			cut--
		}
		if !first {
			out.WriteString("\r\n ")
		}
		out.WriteString(remaining[:cut])
		remaining = remaining[cut:]
		first = false
	}
	return out.String()
}

// escapeText escapes a TEXT-valued property per RFC 5545 §3.3.11: backslash,
// comma, and semicolon are backslash-escaped; newlines become the literal
// two-character sequence "\n" (never a real line break inside a value, which
// would otherwise be indistinguishable from folding).
func escapeText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case ';':
			b.WriteString(`\;`)
		case ',':
			b.WriteString(`\,`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			// \r\n newlines collapse to the single \n token above.
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// firstLine returns purpose's first non-empty visual line, trimmed — SUMMARY
// is a one-line calendar title, never the full multi-line markdown purpose.
func firstLine(purpose string) string {
	s := strings.TrimSpace(purpose)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
