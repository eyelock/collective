package ical

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/schedule"
)

// testFixtureICS places the event tomorrow so it always falls inside the
// adapter's [now, now+horizon) fetch window — a hardcoded date rots as soon
// as the calendar passes it.
func testFixtureICS() string {
	day := time.Now().UTC().Add(24 * time.Hour).Format("20060102")
	return fmt.Sprintf(`BEGIN:VCALENDAR
BEGIN:VEVENT
UID:busy-1@example.com
DTSTART:%sT090000Z
DTEND:%sT100000Z
END:VEVENT
END:VCALENDAR
`, day, day)
}

type recordingWriter struct {
	calls []struct {
		partner   contract.PartnerRef
		source    string
		intervals []schedule.BusyInterval
	}
}

func (w *recordingWriter) ReplaceBusyIntervals(_ context.Context, partner contract.PartnerRef, source string, intervals []schedule.BusyInterval) error {
	w.calls = append(w.calls, struct {
		partner   contract.PartnerRef
		source    string
		intervals []schedule.BusyInterval
	}{partner, source, intervals})
	return nil
}

func TestICalAdapterFetchBusyIntervals(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(testFixtureICS()))
	}))
	defer srv.Close()

	a := New(srv.URL, "ical:test-integration", contract.PartnerRef{PartnerID: "p1"}, 60*24*time.Hour)
	busy, err := a.FetchBusyIntervals(context.Background())
	if err != nil {
		t.Fatalf("FetchBusyIntervals: %v", err)
	}
	if len(busy) != 1 {
		t.Fatalf("expected 1 busy interval, got %d", len(busy))
	}
}

func TestICalAdapterStartIngressReplacesOnEachTick(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(testFixtureICS()))
	}))
	defer srv.Close()

	a := New(srv.URL, "ical:test-integration", contract.PartnerRef{PartnerID: "p1"}, 60*24*time.Hour)
	a.Interval = 10 * time.Millisecond
	w := &recordingWriter{}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Millisecond)
	defer cancel()
	_ = a.StartIngress(ctx, w)

	if len(w.calls) < 2 {
		t.Fatalf("expected StartIngress to tick at least twice in 45ms at 10ms interval, got %d calls", len(w.calls))
	}
	if w.calls[0].source != "ical:test-integration" {
		t.Errorf("source = %q, want ical:test-integration", w.calls[0].source)
	}
}

func TestICalAdapterHonestUnsupported(t *testing.T) {
	a := New("https://example.com/feed.ics", "ical:x", contract.PartnerRef{PartnerID: "p1"}, 0)
	if _, err := a.PublishBooking(context.Background(), schedule.PublishBookingRequest{}); err != schedule.ErrUnsupported {
		t.Errorf("PublishBooking = %v, want ErrUnsupported", err)
	}
	if err := a.RetractBooking(context.Background(), contract.ExternalRef{}); err != schedule.ErrUnsupported {
		t.Errorf("RetractBooking = %v, want ErrUnsupported", err)
	}
	if _, err := a.ListContainers(context.Background(), contract.ListContainersRequest{}); err != schedule.ErrUnsupported {
		t.Errorf("ListContainers = %v, want ErrUnsupported", err)
	}
	if a.Type() != "ical" {
		t.Errorf("Type() = %q, want ical", a.Type())
	}
}
