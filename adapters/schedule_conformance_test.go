// schedule_conformance_test.go — the shared contract-conformance suite for
// Schedule's two v1 adapters (ADR-0162 §6, epic #494 S4). ONE test table runs
// against BOTH the ical and caldav packages: the deliberate two-protocol
// stress test on domain/schedule.ScheduleAdapter (same pattern ADR-0066 used
// for Slack + GitHub proving the Discuss contract). Both adapters must, from
// the same underlying fixture busy data:
//   - honestly decline Drive verbs (PublishBooking/RetractBooking) and
//     ListContainers with schedule.ErrUnsupported (read-only, no container
//     concept in v1)
//   - flatten a recurring + a one-off event into the same busy intervals
//   - tick their StartIngress poll loop and write through SpineWriter
package adapters

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/eyelock/collective/adapters/caldav"
	"github.com/eyelock/collective/adapters/ical"
	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/schedule"
)

// scheduleTestFixtureICS builds one one-off event and one daily-recurring
// event, both anchored to time.Now() rather than a hardcoded date — the
// adapters' FetchBusyIntervals always queries [time.Now(), +horizon), so a
// fixed calendar date would eventually (or, worse, intermittently depending
// on the clock a test happens to run under) fall outside that window.
func scheduleTestFixtureICS() string {
	const layout = "20060102T150405Z"
	now := time.Now().UTC().Add(time.Hour) // comfortably clear of "now" itself
	oneOffStart := now.Add(3 * 24 * time.Hour)
	recurStart := now
	return "BEGIN:VCALENDAR\r\n" +
		"BEGIN:VEVENT\r\n" +
		"UID:one-off@example.com\r\n" +
		"DTSTART:" + oneOffStart.Format(layout) + "\r\n" +
		"DTEND:" + oneOffStart.Add(time.Hour).Format(layout) + "\r\n" +
		"END:VEVENT\r\n" +
		"BEGIN:VEVENT\r\n" +
		"UID:daily-standup@example.com\r\n" +
		"DTSTART:" + recurStart.Format(layout) + "\r\n" +
		"DTEND:" + recurStart.Add(15*time.Minute).Format(layout) + "\r\n" +
		"RRULE:FREQ=DAILY;COUNT=5\r\n" +
		"END:VEVENT\r\n" +
		"END:VCALENDAR\r\n"
}

func caldavMultistatusFixture() string {
	return `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response>
    <D:propstat><D:prop><C:calendar-data>` + scheduleTestFixtureICS() + `</C:calendar-data></D:prop></D:propstat>
  </D:response>
</D:multistatus>`
}

// conformanceAdapter is the minimal surface the shared suite drives — every
// concrete adapter type satisfies both this and schedule.ScheduleAdapter.
type conformanceAdapter interface {
	schedule.ScheduleAdapter
	FetchBusyIntervals(ctx context.Context) ([]schedule.BusyInterval, error)
}

func sortedIntervals(in []schedule.BusyInterval) []schedule.BusyInterval {
	out := append([]schedule.BusyInterval(nil), in...)
	sort.Slice(out, func(i, j int) bool { return out[i].StartsAt.Before(out[j].StartsAt) })
	return out
}

func TestScheduleAdapterConformance(t *testing.T) {
	horizon := 30 * 24 * time.Hour

	cases := []struct {
		name  string
		build func(t *testing.T) conformanceAdapter
	}{
		{
			name: "ical",
			build: func(t *testing.T) conformanceAdapter {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = w.Write([]byte(scheduleTestFixtureICS()))
				}))
				t.Cleanup(srv.Close)
				return ical.New(srv.URL, "ical:conformance", contract.PartnerRef{PartnerID: "p1"}, horizon)
			},
		},
		{
			name: "caldav",
			build: func(t *testing.T) conformanceAdapter {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.ReadAll(r.Body)
					w.WriteHeader(http.StatusMultiStatus)
					_, _ = w.Write([]byte(caldavMultistatusFixture()))
				}))
				t.Cleanup(srv.Close)
				return caldav.New(srv.URL, "carol", "app-pw", "caldav:conformance", contract.PartnerRef{PartnerID: "p1"}, horizon)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := tc.build(t)
			ctx := context.Background()

			// Honest capability declaration: read-only, inbound-only adapters
			// decline every Drive verb and ListContainers with ErrUnsupported,
			// never a generic error or a silent no-op success.
			if _, err := a.PublishBooking(ctx, schedule.PublishBookingRequest{}); err != schedule.ErrUnsupported {
				t.Errorf("%s: PublishBooking = %v, want ErrUnsupported", tc.name, err)
			}
			if err := a.RetractBooking(ctx, contract.ExternalRef{}); err != schedule.ErrUnsupported {
				t.Errorf("%s: RetractBooking = %v, want ErrUnsupported", tc.name, err)
			}
			if _, err := a.ListContainers(ctx, contract.ListContainersRequest{}); err != schedule.ErrUnsupported {
				t.Errorf("%s: ListContainers = %v, want ErrUnsupported", tc.name, err)
			}

			// Both protocols flatten the same fixture to the same busy shape:
			// 1 one-off + 5 recurring occurrences = 6 intervals, all positive
			// duration, all within the horizon.
			busy, err := a.FetchBusyIntervals(ctx)
			if err != nil {
				t.Fatalf("%s: FetchBusyIntervals: %v", tc.name, err)
			}
			busy = sortedIntervals(busy)
			if len(busy) != 6 {
				t.Fatalf("%s: expected 6 flattened busy intervals, got %d: %+v", tc.name, len(busy), busy)
			}
			for _, b := range busy {
				if !b.EndsAt.After(b.StartsAt) {
					t.Errorf("%s: non-positive interval %+v", tc.name, b)
				}
			}

			// StartIngress ticks and writes through SpineWriter identically.
			w := &conformanceWriter{}
			tickCtx, cancel := context.WithTimeout(ctx, 35*time.Millisecond)
			defer cancel()
			switch v := a.(type) {
			case *ical.Adapter:
				v.Interval = 10 * time.Millisecond
			case *caldav.Adapter:
				v.Interval = 10 * time.Millisecond
			}
			_ = a.StartIngress(tickCtx, w)
			if len(w.calls) == 0 {
				t.Fatalf("%s: StartIngress never wrote through SpineWriter", tc.name)
			}
			if w.calls[0].source == "" {
				t.Errorf("%s: ReplaceBusyIntervals called with empty source", tc.name)
			}
		})
	}
}

type conformanceWriter struct {
	calls []struct {
		source    string
		intervals []schedule.BusyInterval
	}
}

func (w *conformanceWriter) ReplaceBusyIntervals(_ context.Context, _ contract.PartnerRef, source string, intervals []schedule.BusyInterval) error {
	w.calls = append(w.calls, struct {
		source    string
		intervals []schedule.BusyInterval
	}{source, intervals})
	return nil
}
