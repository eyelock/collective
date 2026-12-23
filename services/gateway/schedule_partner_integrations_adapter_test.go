package main

import (
	"context"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/schedule"
)

// schedule_partner_integrations_adapter_test.go covers the composition-root
// glue converting calendarIntegrationRow (package main, decrypted rows from
// partner_integration_store.go) to schedule.CalendarIntegrationRow (the
// schedule package's own mirrored type) — reuses the domain-wide
// fakePartnerIntegrationStore (partner_integration_store_test.go) rather than
// inventing a parallel fake.

func TestSchedulePartnerIntegrationsAdapter_HasLiveCalendarIntegrationDelegates(t *testing.T) {
	store := &fakePartnerIntegrationStore{hasLiveCalendar: true}
	a := schedulePartnerIntegrationsAdapter{store: store}
	ok, err := a.HasLiveCalendarIntegration(context.Background(), "coll-1", "partner-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatalf("expected the underlying store's hasLiveCalendar to be returned")
	}
}

func TestSchedulePartnerIntegrationsAdapter_RecordPollResultDelegates(t *testing.T) {
	store := &fakePartnerIntegrationStore{}
	a := schedulePartnerIntegrationsAdapter{store: store}
	if err := a.RecordPollResult(context.Background(), "int-1", true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if store.lastPollResultID != "int-1" || !store.lastPollResultOK {
		t.Fatalf("expected the call to reach the underlying store, got id=%q ok=%v", store.lastPollResultID, store.lastPollResultOK)
	}
}

func TestSchedulePartnerIntegrationsAdapter_ListCalendarIntegrationsForPolling_ConvertsRows(t *testing.T) {
	store := &fakePartnerIntegrationStore{
		calendarRows: []calendarIntegrationRow{
			{
				ID:                      "int-1",
				CollectiveID:            "coll-1",
				PartnerID:               "partner-1",
				Kind:                    "ical",
				Creds:                   map[string]string{"feed_url": "https://example.com/feed.ics"},
				ConsecutivePollFailures: 2,
			},
		},
	}
	a := schedulePartnerIntegrationsAdapter{store: store}
	rows, err := a.ListCalendarIntegrationsForPolling(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 converted row, got %d", len(rows))
	}
	want := schedule.CalendarIntegrationRow{
		ID:                      "int-1",
		CollectiveID:            "coll-1",
		PartnerID:               "partner-1",
		Kind:                    "ical",
		Creds:                   map[string]string{"feed_url": "https://example.com/feed.ics"},
		ConsecutivePollFailures: 2,
	}
	got := rows[0]
	if got.ID != want.ID || got.CollectiveID != want.CollectiveID || got.PartnerID != want.PartnerID ||
		got.Kind != want.Kind || got.ConsecutivePollFailures != want.ConsecutivePollFailures ||
		got.Creds["feed_url"] != want.Creds["feed_url"] {
		t.Fatalf("converted row = %+v, want %+v", got, want)
	}
}

func TestSchedulePartnerIntegrationsAdapter_ListCalendarIntegrationsForPolling_ErrorPassthrough(t *testing.T) {
	store := &fakePartnerIntegrationStore{listErr: errTest}
	a := schedulePartnerIntegrationsAdapter{store: store}
	rows, err := a.ListCalendarIntegrationsForPolling(context.Background())
	if err == nil {
		t.Fatal("expected the underlying store's error to pass through")
	}
	if rows != nil {
		t.Errorf("expected a nil row slice on error, got %+v", rows)
	}
}
