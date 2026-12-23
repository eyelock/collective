package schedule

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/eyelock/collective/libs/outbound"
)

// The gateway must not connect to an internal address because a member typed
// one as a calendar. The test server is on loopback, so any request is a failure.
func TestCalendarAdapters_NeverReachAnInternalAddress(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(srv.Close)
	for _, row := range []CalendarIntegrationRow{
		{ID: "i1", Kind: "ical", PartnerID: "p1", Creds: map[string]string{"feed_url": srv.URL + "/feed.ics"}},
		{ID: "i2", Kind: "caldav", PartnerID: "p1", Creds: map[string]string{"caldav_url": srv.URL + "/cal", "caldav_username": "u", "app_password": "p"}},
	} {
		t.Run(row.Kind, func(t *testing.T) {
			hits.Store(0)
			a, err := BuildCalendarAdapter(row)
			if err != nil {
				return // refused before connecting is fine
			}
			_, err = a.FetchBusyIntervals(context.Background())
			if err == nil {
				t.Error("fetch succeeded, want a refusal")
			}
			if n := hits.Load(); n != 0 {
				t.Errorf("the gateway sent %d request(s) to an internal address; the member was told %q", n, err)
			}
		})
	}
}
