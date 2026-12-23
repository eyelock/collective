// Package caldav implements domain/schedule.ScheduleAdapter against a CalDAV
// (RFC 4791) calendar collection — username + app-specific password, the
// second of ADR-0162 §6's two non-OAuth protocol shapes. Queries the server
// with a time-range-filtered calendar-query REPORT instead of slurping a
// whole document, but shares the same RRULE-expansion boundary (adapters/
// icalutil) and read-only, replace-on-poll write path as the ical adapter —
// the deliberate ADR-0066 two-protocol contract stress test.
package caldav

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/eyelock/collective/adapters/icalutil"
	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/schedule"
)

// DefaultPollInterval mirrors the ical adapter's cadence (epic #494 OQ4).
const DefaultPollInterval = 15 * time.Minute

// caldavTimeFormat is the RFC 4791 time-range filter's timestamp shape —
// identical to iCalendar's own UTC DATE-TIME format.
const caldavTimeFormat = "20060102T150405Z"

// Adapter polls one partner's CalDAV calendar collection via a time-range
// REPORT. Read-only in v1 even though CalDAV itself is write-capable
// (ADR-0162 §6 decision) — PublishBooking/RetractBooking honestly decline.
type Adapter struct {
	// CalendarURL is the specific calendar collection's URL (not the account
	// principal — v1 skips PROPFIND discovery; the partner pastes the direct
	// calendar URL their provider gives them).
	CalendarURL string
	Username    string
	Password    string
	Partner     contract.PartnerRef
	Source      string // "caldav:<integration_id>"
	Horizon     time.Duration
	Interval    time.Duration
	Client      *http.Client
}

func New(calendarURL, username, password, source string, partner contract.PartnerRef, horizon time.Duration) *Adapter {
	return &Adapter{
		CalendarURL: calendarURL,
		Username:    username,
		Password:    password,
		Partner:     partner,
		Source:      source,
		Horizon:     horizon,
		Interval:    DefaultPollInterval,
		Client:      &http.Client{Timeout: 30 * time.Second},
	}
}

func (a *Adapter) Type() string { return "caldav" }

// ListContainers is unsupported — v1 skips calendar-set discovery (PROPFIND);
// the partner pastes their one calendar's URL directly.
func (a *Adapter) ListContainers(_ context.Context, _ contract.ListContainersRequest) (contract.ListContainersResponse, error) {
	return contract.ListContainersResponse{}, schedule.ErrUnsupported
}

// PublishBooking is unsupported — used read-only in v1 (ADR-0162 §6), despite
// CalDAV itself being write-capable.
func (a *Adapter) PublishBooking(_ context.Context, _ schedule.PublishBookingRequest) (contract.ExternalRef, error) {
	return contract.ExternalRef{}, schedule.ErrUnsupported
}

// RetractBooking is unsupported — read-only in v1.
func (a *Adapter) RetractBooking(_ context.Context, _ contract.ExternalRef) error {
	return schedule.ErrUnsupported
}

// calendarQueryBody builds the time-range-filtered REPORT body (RFC 4791
// §7.8) — exactly the horizon, not the whole collection.
func calendarQueryBody(from, to time.Time) string {
	return `<?xml version="1.0" encoding="utf-8" ?>
<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:prop>
    <C:calendar-data/>
  </D:prop>
  <C:filter>
    <C:comp-filter name="VCALENDAR">
      <C:comp-filter name="VEVENT">
        <C:time-range start="` + from.UTC().Format(caldavTimeFormat) + `" end="` + to.UTC().Format(caldavTimeFormat) + `"/>
      </C:comp-filter>
    </C:comp-filter>
  </C:filter>
</C:calendar-query>`
}

// extractCalendarData pulls every <calendar-data> element's text out of a
// multistatus XML response, ignoring namespace prefixes (servers vary:
// C:, caldav:, cal:) by matching on the element's LOCAL name only.
func extractCalendarData(body []byte) ([]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	var out []string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("caldav: parse multistatus: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok || !strings.EqualFold(se.Name.Local, "calendar-data") {
			continue
		}
		var text string
		if err := dec.DecodeElement(&text, &se); err != nil {
			continue
		}
		out = append(out, text)
	}
	return out, nil
}

// FetchBusyIntervals runs one calendar-query REPORT over [now, now+horizon)
// and flattens the returned VEVENTs (each may itself carry an RRULE — the
// server does not expand recurrence for us) into busy intervals. Used by both
// StartIngress's tick and the gateway's "test connection" probe.
func (a *Adapter) FetchBusyIntervals(ctx context.Context) ([]schedule.BusyInterval, error) {
	horizon := a.Horizon
	if horizon <= 0 {
		horizon = 60 * 24 * time.Hour
	}
	from := time.Now().UTC()
	to := from.Add(horizon)

	body := calendarQueryBody(from, to)
	req, err := http.NewRequestWithContext(ctx, "REPORT", a.CalendarURL, strings.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("caldav: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	req.Header.Set("Depth", "1")
	req.SetBasicAuth(a.Username, a.Password)

	resp, err := a.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("caldav: REPORT request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusMultiStatus && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("caldav: server returned %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("caldav: read response: %w", err)
	}
	blobs, err := extractCalendarData(raw)
	if err != nil {
		return nil, err
	}

	var events []icalutil.VEvent
	for _, blob := range blobs {
		events = append(events, icalutil.ParseEvents([]byte(blob))...)
	}
	return icalutil.ExpandBusy(events, from, to), nil
}

// StartIngress runs the poll loop until ctx is cancelled — same shape as the
// ical adapter's (production orchestration in the gateway drives cadence and
// failure counting directly via FetchBusyIntervals; this loop is the
// contract-conformance shape both adapters are proven against).
func (a *Adapter) StartIngress(ctx context.Context, sw schedule.SpineWriter) error {
	interval := a.Interval
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		_ = a.pollOnce(ctx, sw)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (a *Adapter) pollOnce(ctx context.Context, sw schedule.SpineWriter) error {
	intervals, err := a.FetchBusyIntervals(ctx)
	if err != nil {
		return err
	}
	return sw.ReplaceBusyIntervals(ctx, a.Partner, a.Source, intervals)
}
