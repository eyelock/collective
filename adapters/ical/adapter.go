// Package ical implements domain/schedule.ScheduleAdapter against a secret
// iCal feed URL (Google/Outlook calendar export) — ADR-0162 §6, S4. Read-only,
// inbound-only: a feed URL cannot be written to, so PublishBooking/
// RetractBooking honestly return ErrUnsupported. Recurrence (RRULE) is
// expanded here, at the adapter boundary, via adapters/icalutil — the spine
// only ever sees flattened BusyInterval rows (ADR-0162 §5).
package ical

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/eyelock/collective/adapters/icalutil"
	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/schedule"
)

// DefaultPollInterval is the cadence StartIngress's internal ticker runs at
// when Interval is left zero (epic #494 OQ4: ~15 minutes).
const DefaultPollInterval = 15 * time.Minute

// Adapter polls one partner's secret iCal feed URL. One instance per
// connected integration; StartIngress owns its own ticker for the interval's
// lifetime, matching the ScheduleAdapter contract's "begins the poll loop"
// contract (gateway starts/stops one goroutine per live integration).
type Adapter struct {
	FeedURL  string
	Partner  contract.PartnerRef
	Source   string // "ical:<integration_id>" — external_busy_intervals.source
	Horizon  time.Duration
	Interval time.Duration
	Client   *http.Client
}

// New builds an iCal feed adapter with the epic #494 constants applied when
// the caller leaves Horizon/Interval/Client zero.
func New(feedURL, source string, partner contract.PartnerRef, horizon time.Duration) *Adapter {
	return &Adapter{
		FeedURL:  feedURL,
		Partner:  partner,
		Source:   source,
		Horizon:  horizon,
		Interval: DefaultPollInterval,
		Client:   &http.Client{Timeout: 30 * time.Second},
	}
}

func (a *Adapter) Type() string { return "ical" }

// ListContainers is unsupported — a secret feed URL names exactly one
// calendar; there is nothing to enumerate for a binding picker.
func (a *Adapter) ListContainers(_ context.Context, _ contract.ListContainersRequest) (contract.ListContainersResponse, error) {
	return contract.ListContainersResponse{}, schedule.ErrUnsupported
}

// PublishBooking is unsupported — inbound-only in v1 (ADR-0162 §6).
func (a *Adapter) PublishBooking(_ context.Context, _ schedule.PublishBookingRequest) (contract.ExternalRef, error) {
	return contract.ExternalRef{}, schedule.ErrUnsupported
}

// RetractBooking is unsupported — inbound-only in v1.
func (a *Adapter) RetractBooking(_ context.Context, _ contract.ExternalRef) error {
	return schedule.ErrUnsupported
}

// FetchBusyIntervals performs one fetch-and-expand pass over the horizon
// starting now, without writing anywhere — used both by StartIngress's tick
// and by the gateway's "test connection" probe (count only, no persist).
func (a *Adapter) FetchBusyIntervals(ctx context.Context) ([]schedule.BusyInterval, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.FeedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("ical: build request: %w", err)
	}
	resp, err := a.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ical: fetch feed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ical: feed returned %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20)) // 16MiB cap — a feed is not a file upload
	if err != nil {
		return nil, fmt.Errorf("ical: read feed body: %w", err)
	}
	events := icalutil.ParseEvents(body)
	horizon := a.Horizon
	if horizon <= 0 {
		horizon = 60 * 24 * time.Hour
	}
	from := time.Now().UTC()
	return icalutil.ExpandBusy(events, from, from.Add(horizon)), nil
}

// StartIngress runs the poll loop until ctx is cancelled: fetch, expand,
// replace-on-poll via sw (ADR-0162 §7). The first pass runs immediately so a
// freshly-connected integration doesn't wait a full interval for its first
// busy data. A single failed tick (feed unreachable, transient error) does
// not end the loop — poll staleness is an accepted failure mode (ADR-0162
// §1); the gateway orchestrator, which drives production polling via
// FetchBusyIntervals directly, is what tracks consecutive failures for the
// auto-confirm fail-closed threshold (epic #494 item 5). This loop is the
// contract-conformance shape both adapters are proven against.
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

// pollOnce is StartIngress's per-tick body, split out for testability without
// spinning up a ticker.
func (a *Adapter) pollOnce(ctx context.Context, sw schedule.SpineWriter) error {
	intervals, err := a.FetchBusyIntervals(ctx)
	if err != nil {
		return err
	}
	return sw.ReplaceBusyIntervals(ctx, a.Partner, a.Source, intervals)
}
