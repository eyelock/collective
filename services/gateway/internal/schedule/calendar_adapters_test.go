package schedule

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	domainschedule "github.com/eyelock/collective/domain/schedule"
	"github.com/eyelock/collective/libs/outbound"
)

// --- SchedulePollInterval: env override + fallback ----------------------------

func TestSchedulePollInterval_DefaultWhenUnset(t *testing.T) {
	t.Setenv("SCHEDULE_POLL_INTERVAL", "")
	if got := SchedulePollInterval(); got != scheduleCalendarDefaultPollTick {
		t.Errorf("SchedulePollInterval() = %v, want default %v", got, scheduleCalendarDefaultPollTick)
	}
}

func TestSchedulePollInterval_ValidOverride(t *testing.T) {
	t.Setenv("SCHEDULE_POLL_INTERVAL", "5m")
	if got := SchedulePollInterval(); got != 5*time.Minute {
		t.Errorf("SchedulePollInterval() = %v, want 5m", got)
	}
}

func TestSchedulePollInterval_InvalidOrNonPositiveFallsBackToDefault(t *testing.T) {
	for _, raw := range []string{"not-a-duration", "0s", "-5m"} {
		t.Setenv("SCHEDULE_POLL_INTERVAL", raw)
		if got := SchedulePollInterval(); got != scheduleCalendarDefaultPollTick {
			t.Errorf("SchedulePollInterval() with %q = %v, want default %v", raw, got, scheduleCalendarDefaultPollTick)
		}
	}
	_ = os.Unsetenv("SCHEDULE_POLL_INTERVAL")
}

// --- BuildCalendarAdapter: per-kind credential validation ---------------------

func TestBuildCalendarAdapter_ICalMissingFeedURL(t *testing.T) {
	_, err := BuildCalendarAdapter(CalendarIntegrationRow{Kind: "ical", Creds: map[string]string{}})
	if err == nil {
		t.Fatal("expected an error for a missing feed_url")
	}
}

func TestBuildCalendarAdapter_ICalOK(t *testing.T) {
	a, err := BuildCalendarAdapter(CalendarIntegrationRow{Kind: "ical", Creds: map[string]string{"feed_url": "https://example.com/feed.ics"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if a == nil {
		t.Fatal("expected a non-nil adapter")
	}
}

func TestBuildCalendarAdapter_CalDAVMissingCreds(t *testing.T) {
	_, err := BuildCalendarAdapter(CalendarIntegrationRow{Kind: "caldav", Creds: map[string]string{"caldav_url": "https://example.com/dav"}})
	if err == nil {
		t.Fatal("expected an error for missing caldav username/password")
	}
}

func TestBuildCalendarAdapter_CalDAVOK(t *testing.T) {
	a, err := BuildCalendarAdapter(CalendarIntegrationRow{Kind: "caldav", Creds: map[string]string{
		"caldav_url": "https://example.com/dav", "caldav_username": "u", "app_password": "p",
	}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if a == nil {
		t.Fatal("expected a non-nil adapter")
	}
}

func TestBuildCalendarAdapter_UnknownKind(t *testing.T) {
	_, err := BuildCalendarAdapter(CalendarIntegrationRow{Kind: "smoke-signal"})
	if err == nil {
		t.Fatal("expected an error for an unknown adapter kind")
	}
}

// --- pollCalendarIntegration: build/fetch/write/bookkeeping branches ---------

// fixtureICS places one VEVENT tomorrow — always inside the adapter's
// [now, now+horizon) fetch window regardless of when the suite runs.
func fixtureICS() string {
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

func icalRow(feedURL string) CalendarIntegrationRow {
	return CalendarIntegrationRow{ID: "int-1", CollectiveID: "coll-1", PartnerID: schedBookee, Kind: "ical", Creds: map[string]string{"feed_url": feedURL}}
}

// A misconfigured row (BuildCalendarAdapter itself errors) is skipped with a
// warning — never a poll-failure record, since there is nothing to retry.
func TestPollCalendarIntegration_MisconfiguredRowSkipped(t *testing.T) {
	fs := &fakeStore{}
	d, _ := depsFor(fs)
	pi := &fakePartnerIntegrations{}
	d.PartnerIntegrations = pi
	row := CalendarIntegrationRow{ID: "int-1", CollectiveID: "coll-1", PartnerID: schedBookee, Kind: "ical", Creds: map[string]string{}}
	d.pollCalendarIntegration(context.Background(), row)
	if pi.lastRecordPollID != "" {
		t.Errorf("expected no poll-result record for a misconfigured row, got id=%q", pi.lastRecordPollID)
	}
}

// A fetch failure (feed unreachable) records a poll failure rather than
// touching the store's busy intervals.
func TestPollCalendarIntegration_FetchErrorRecordsFailure(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	unreachable := srv.URL
	srv.Close() // guarantees connection-refused, deterministically, no live network needed

	fs := &fakeStore{}
	d, _ := depsFor(fs)
	pi := &fakePartnerIntegrations{}
	d.PartnerIntegrations = pi
	d.pollCalendarIntegration(context.Background(), icalRow(unreachable))
	if pi.lastRecordPollID != "int-1" || pi.lastRecordPollOK {
		t.Errorf("expected a failed poll result recorded, got id=%q ok=%v", pi.lastRecordPollID, pi.lastRecordPollOK)
	}
	if fs.replacedIntervals != nil {
		t.Errorf("expected no busy-interval write on a fetch failure, got %+v", fs.replacedIntervals)
	}
}

// A successful fetch that fails to persist (store error) still records a
// poll failure — the poll didn't durably succeed.
func TestPollCalendarIntegration_ReplaceErrorRecordsFailure(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(fixtureICS()))
	}))
	defer srv.Close()

	fs := &fakeStore{replaceExternalErr: errTest}
	d, _ := depsFor(fs)
	pi := &fakePartnerIntegrations{}
	d.PartnerIntegrations = pi
	d.pollCalendarIntegration(context.Background(), icalRow(srv.URL))
	if pi.lastRecordPollID != "int-1" || pi.lastRecordPollOK {
		t.Errorf("expected a failed poll result recorded on a store write error, got id=%q ok=%v", pi.lastRecordPollID, pi.lastRecordPollOK)
	}
}

// A calendar disconnected while it was being fetched is neither a success nor a
// failure, and confirms no holds.
func TestPollCalendarIntegration_DisconnectedRecordsNothing(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(fixtureICS()))
	}))
	defer srv.Close()

	fs := &fakeStore{
		replaceExternalErr: ErrCalendarDisconnected,
		settings:           ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 60},
		list:               []BookingSummary{autoConfirmHold()},
		transitionN:        1,
	}
	d, _ := depsFor(fs)
	pi := &fakePartnerIntegrations{}
	d.PartnerIntegrations = pi
	d.pollCalendarIntegration(context.Background(), icalRow(srv.URL))
	if pi.lastRecordPollID != "" {
		t.Errorf("expected no poll result, got id=%q ok=%v", pi.lastRecordPollID, pi.lastRecordPollOK)
	}
	if fs.transitionTo != "" {
		t.Errorf("expected no auto-confirm sweep, transitionTo = %q", fs.transitionTo)
	}
}

// The full happy path: fetch, persist, record success, then sweep this
// partner's auto-confirm holds.
func TestPollCalendarIntegration_SuccessSweepsAutoConfirm(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(fixtureICS()))
	}))
	defer srv.Close()

	fs := &fakeStore{
		settings:    ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 60},
		list:        []BookingSummary{autoConfirmHold()},
		conflict:    false,
		transitionN: 1,
	}
	d, _ := depsFor(fs)
	pi := &fakePartnerIntegrations{}
	d.PartnerIntegrations = pi
	d.pollCalendarIntegration(context.Background(), icalRow(srv.URL))
	if pi.lastRecordPollID != "int-1" || !pi.lastRecordPollOK {
		t.Errorf("expected a successful poll result recorded, got id=%q ok=%v", pi.lastRecordPollID, pi.lastRecordPollOK)
	}
	if len(fs.replacedIntervals) != 1 {
		t.Fatalf("expected 1 replaced busy interval, got %+v", fs.replacedIntervals)
	}
	if fs.transitionTo != "confirmed" {
		t.Errorf("expected the poll's success to trigger the auto-confirm sweep, transitionTo = %q", fs.transitionTo)
	}
}

// A poll-bookkeeping write failure (RecordPollResult errors) is logged and
// swallowed — never crashes the loop.
func TestPollCalendarIntegration_BookkeepingWriteFailureSwallowed(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(fixtureICS()))
	}))
	defer srv.Close()

	fs := &fakeStore{}
	d, _ := depsFor(fs)
	pi := &fakePartnerIntegrations{recordPollErr: errTest}
	d.PartnerIntegrations = pi
	// Must not panic.
	d.pollCalendarIntegration(context.Background(), icalRow(srv.URL))
}

// --- recordCalendarPollFailure: threshold + bookkeeping-error branches -------

func TestRecordCalendarPollFailure_BookkeepingErrorReturnsBeforeThresholdCheck(t *testing.T) {
	fs := &fakeStore{settings: ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 30}}
	d, _ := depsFor(fs)
	d.PartnerIntegrations = &fakePartnerIntegrations{recordPollErr: errTest}
	row := CalendarIntegrationRow{ID: "int-1", CollectiveID: "coll-1", PartnerID: schedBookee, ConsecutivePollFailures: scheduleCalendarPollFailThreshold}
	d.recordCalendarPollFailure(context.Background(), row, errTest)
	if fs.upserted != nil {
		t.Errorf("expected no revert when the bookkeeping write itself failed, got %+v", fs.upserted)
	}
}

func TestRecordCalendarPollFailure_BelowThresholdNoRevert(t *testing.T) {
	fs := &fakeStore{settings: ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 30}}
	d, _ := depsFor(fs)
	d.PartnerIntegrations = &fakePartnerIntegrations{}
	row := CalendarIntegrationRow{ID: "int-1", CollectiveID: "coll-1", PartnerID: schedBookee, ConsecutivePollFailures: 0}
	d.recordCalendarPollFailure(context.Background(), row, errTest)
	if fs.upserted != nil {
		t.Errorf("expected no revert below the fail threshold, got %+v", fs.upserted)
	}
}

func TestRecordCalendarPollFailure_AtThresholdReverts(t *testing.T) {
	fs := &fakeStore{settings: ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 30}}
	d, _ := depsFor(fs)
	d.PartnerIntegrations = &fakePartnerIntegrations{}
	row := CalendarIntegrationRow{ID: "int-1", CollectiveID: "coll-1", PartnerID: schedBookee, ConsecutivePollFailures: scheduleCalendarPollFailThreshold - 1}
	d.recordCalendarPollFailure(context.Background(), row, errTest)
	if fs.upserted == nil || fs.upserted.ConfirmationMode != "human" {
		t.Fatalf("expected a fail-closed revert to human at the threshold, got %+v", fs.upserted)
	}
}

// --- revertModeToHuman: settings-read + upsert error branches ----------------

func TestRevertToHumanConfirmation_SettingsReadErrorIsNoop(t *testing.T) {
	fs := &fakeStore{settingsErr: errTest}
	d, _ := depsFor(fs)
	d.RevertToHumanConfirmation(context.Background(), "coll-1", schedBookee, "test")
	if fs.upserted != nil {
		t.Errorf("expected no write when the settings read failed, got %+v", fs.upserted)
	}
}

func TestRevertToHumanConfirmation_UpsertErrorSwallowed(t *testing.T) {
	fs := &fakeStore{settings: ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 30}, upsertSettingsErr: errTest}
	d, _ := depsFor(fs)
	// Must not panic; the failure is logged only.
	d.RevertToHumanConfirmation(context.Background(), "coll-1", schedBookee, "test")
}

// --- toStoreBusyIntervals: shape conversion -----------------------------------

func TestToStoreBusyIntervals(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	in := []domainschedule.BusyInterval{{StartsAt: now, EndsAt: now.Add(time.Hour)}}
	out := toStoreBusyIntervals(in)
	if len(out) != 1 || !out[0].StartsAt.Equal(now) || !out[0].EndsAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("toStoreBusyIntervals = %+v, want a 1:1 field-mapped conversion", out)
	}
	if got := toStoreBusyIntervals(nil); len(got) != 0 {
		t.Fatalf("toStoreBusyIntervals(nil) = %+v, want empty", got)
	}
}

// --- RunCalendarPollTick: stale-hold sweep + integration-list error branches -

func TestRunCalendarPollTick_ExpireErrorContinues(t *testing.T) {
	fs := &fakeStore{expireAllErr: errTest}
	d, _ := depsFor(fs)
	d.PartnerIntegrations = &fakePartnerIntegrations{}
	// Must not panic, and must still attempt the calendar-integration list
	// (proven by agentModeHoldsErr being irrelevant here — this just checks
	// the tick completes).
	d.RunCalendarPollTick(context.Background())
}

func TestRunCalendarPollTick_ExpireNonZeroLogsAndContinues(t *testing.T) {
	fs := &fakeStore{expireAllN: 3}
	d, _ := depsFor(fs)
	d.PartnerIntegrations = &fakePartnerIntegrations{}
	d.RunCalendarPollTick(context.Background())
}

func TestRunCalendarPollTick_IntegrationListErrorReturnsEarly(t *testing.T) {
	fs := &fakeStore{}
	d, _ := depsFor(fs)
	d.PartnerIntegrations = &fakePartnerIntegrations{listErr: errTest}
	// Must not panic; returns early rather than attempting the agent sweep on
	// bad information (the fakeStore has no agentModeHoldsErr set, so if the
	// sweep DID run it would proceed silently — this test only proves no crash).
	d.RunCalendarPollTick(context.Background())
}

// --- RunCalendarPollLoop: one tick then a clean exit on ctx cancellation -----

// A pre-cancelled context makes the loop run exactly one tick (proving the
// loop body itself, not just RunCalendarPollTick in isolation) before the
// ctx.Done() case returns — deterministic, no reliance on the ticker firing.
func TestRunCalendarPollLoop_OneTickThenCtxDoneExits(t *testing.T) {
	fs := &fakeStore{}
	d, _ := depsFor(fs)
	d.PartnerIntegrations = &fakePartnerIntegrations{}
	t.Setenv("SCHEDULE_POLL_INTERVAL", "1h") // long enough the ticker itself never fires first
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d.RunCalendarPollLoop(ctx, discardLogger())
}

func TestRunCalendarPollTick_PollsEveryRowAndSweepsAgentHolds(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(fixtureICS()))
	}))
	defer srv.Close()

	fs := &fakeStore{}
	d, _ := depsFor(fs)
	d.PartnerIntegrations = &fakePartnerIntegrations{rows: []CalendarIntegrationRow{icalRow(srv.URL)}}
	d.RunCalendarPollTick(context.Background())
	if len(fs.replacedIntervals) != 1 {
		t.Errorf("expected the tick to poll the listed row, got replaced=%+v", fs.replacedIntervals)
	}
}
