package caldav

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/schedule"
)

// multistatusFixture places the event tomorrow so it always falls inside the
// adapter's [now, now+horizon) fetch window — a hardcoded date rots as soon
// as the calendar passes it.
func multistatusFixture() string {
	day := time.Now().UTC().Add(24 * time.Hour).Format("20060102")
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response>
    <D:href>/calendars/user/home/event1.ics</D:href>
    <D:propstat>
      <D:prop>
        <C:calendar-data>BEGIN:VCALENDAR
BEGIN:VEVENT
UID:busy-1@example.com
DTSTART:%sT090000Z
DTEND:%sT100000Z
END:VEVENT
END:VCALENDAR
</C:calendar-data>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`, day, day)
}

type recordingWriter struct {
	calls []struct {
		source    string
		intervals []schedule.BusyInterval
	}
}

func (w *recordingWriter) ReplaceBusyIntervals(_ context.Context, _ contract.PartnerRef, source string, intervals []schedule.BusyInterval) error {
	w.calls = append(w.calls, struct {
		source    string
		intervals []schedule.BusyInterval
	}{source, intervals})
	return nil
}

func TestCalDAVAdapterFetchBusyIntervals(t *testing.T) {
	var gotMethod, gotUser, gotPass string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotUser, gotPass, _ = r.BasicAuth()
		_, _ = io.ReadAll(r.Body) // drain the REPORT body
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(multistatusFixture()))
	}))
	defer srv.Close()

	a := New(srv.URL, "carol", "app-pw", "caldav:test-integration", contract.PartnerRef{PartnerID: "p1"}, 60*24*time.Hour)
	busy, err := a.FetchBusyIntervals(context.Background())
	if err != nil {
		t.Fatalf("FetchBusyIntervals: %v", err)
	}
	if len(busy) != 1 {
		t.Fatalf("expected 1 busy interval, got %d", len(busy))
	}
	if gotMethod != "REPORT" {
		t.Errorf("method = %q, want REPORT", gotMethod)
	}
	if gotUser != "carol" || gotPass != "app-pw" {
		t.Errorf("basic auth = %q/%q, want carol/app-pw", gotUser, gotPass)
	}
}

func TestCalDAVAdapterStartIngressTicks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(multistatusFixture()))
	}))
	defer srv.Close()

	a := New(srv.URL, "carol", "app-pw", "caldav:test-integration", contract.PartnerRef{PartnerID: "p1"}, 60*24*time.Hour)
	a.Interval = 10 * time.Millisecond
	w := &recordingWriter{}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Millisecond)
	defer cancel()
	_ = a.StartIngress(ctx, w)

	if len(w.calls) < 2 {
		t.Fatalf("expected at least 2 ticks, got %d", len(w.calls))
	}
}

func TestCalDAVAdapterHonestUnsupported(t *testing.T) {
	a := New("https://example.com/cal", "carol", "pw", "caldav:x", contract.PartnerRef{PartnerID: "p1"}, 0)
	if _, err := a.PublishBooking(context.Background(), schedule.PublishBookingRequest{}); err != schedule.ErrUnsupported {
		t.Errorf("PublishBooking = %v, want ErrUnsupported", err)
	}
	if err := a.RetractBooking(context.Background(), contract.ExternalRef{}); err != schedule.ErrUnsupported {
		t.Errorf("RetractBooking = %v, want ErrUnsupported", err)
	}
	if _, err := a.ListContainers(context.Background(), contract.ListContainersRequest{}); err != schedule.ErrUnsupported {
		t.Errorf("ListContainers = %v, want ErrUnsupported", err)
	}
	if a.Type() != "caldav" {
		t.Errorf("Type() = %q, want caldav", a.Type())
	}
}

func TestCalDAVAdapterRejectsServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	a := New(srv.URL, "carol", "wrong-pw", "caldav:x", contract.PartnerRef{PartnerID: "p1"}, 0)
	if _, err := a.FetchBusyIntervals(context.Background()); err == nil {
		t.Fatal("expected an error for a 401 response")
	}
}
