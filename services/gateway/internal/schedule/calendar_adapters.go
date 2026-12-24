// calendar_adapters.go — inbound calendar adapters (ADR-0162 §6, epic #494
// S4): builds an ical/caldav domain/schedule.ScheduleAdapter from a stored
// integration's decrypted credentials, and runs the box-wide poll loop that
// keeps external_busy_intervals current and sweeps auto-confirm holds.
//
// Production polling calls FetchBusyIntervals directly (not the adapter's own
// StartIngress ticker) so the orchestrator — not the adapter — owns cadence,
// failure counting, and the auto-confirm sweep that follows a successful
// poll. StartIngress remains a fully working, contract-conformant
// implementation (adapters/schedule_conformance_test.go proves it); this file
// is simply a different, more observable caller of the same adapter methods.
package schedule

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/eyelock/collective/adapters/caldav"
	"github.com/eyelock/collective/adapters/ical"
	"github.com/eyelock/collective/domain/contract"
	domainschedule "github.com/eyelock/collective/domain/schedule"
	"github.com/eyelock/collective/libs/outbound"
)

// Epic #494's hard-coded S4 constants (constants, not settings, per the
// epic's "decisions already made"): 60-day busy horizon, ~15-min poll
// cadence, fail-closed auto-confirm-revert threshold.
const (
	scheduleCalendarBusyHorizon       = 60 * 24 * time.Hour
	scheduleCalendarPollFailThreshold = 5 // consecutive failures before auto-confirm reverts to human
	scheduleCalendarDefaultPollTick   = 15 * time.Minute
	scheduleCalendarFetchTimeout      = 30 * time.Second
)

// SchedulePollInterval resolves the poll cadence: SCHEDULE_POLL_INTERVAL
// overrides the default for tests/CI (same pattern as the notifier's
// NOTIFIER_POLL_INTERVAL) — production leaves it unset and gets the epic's
// ~15-minute constant.
func SchedulePollInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv("SCHEDULE_POLL_INTERVAL"))
	if raw == "" {
		return scheduleCalendarDefaultPollTick
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return scheduleCalendarDefaultPollTick
	}
	return d
}

// fetchOnlyAdapter is the minimal surface the orchestrator needs — both
// concrete adapters satisfy it (an extra method beyond the ScheduleAdapter
// interface, exported for exactly this direct-call use).
type FetchOnlyAdapter interface {
	FetchBusyIntervals(ctx context.Context) ([]domainschedule.BusyInterval, error)
}

// buildCalendarAdapter constructs the right concrete adapter for one stored
// integration row. The address in it was typed by a member, so the adapter is
// given the outbound client, which refuses internal addresses. Credential field names match the web UI's add/edit form
// (services/web/templates/partials/integrations.html).
func BuildCalendarAdapter(row CalendarIntegrationRow) (FetchOnlyAdapter, error) {
	partner := contract.PartnerRef{PartnerID: row.PartnerID}
	source := row.Kind + ":" + row.ID
	switch row.Kind {
	case "ical":
		feedURL := row.Creds["feed_url"]
		if feedURL == "" {
			return nil, errors.New("ical integration missing feed_url")
		}
		a := ical.New(feedURL, source, partner, scheduleCalendarBusyHorizon)
		a.Client = outbound.Client(scheduleCalendarFetchTimeout)
		return a, nil
	case "caldav":
		calURL := row.Creds["caldav_url"]
		username := row.Creds["caldav_username"]
		password := row.Creds["app_password"]
		if calURL == "" || username == "" || password == "" {
			return nil, errors.New("caldav integration missing caldav_url/caldav_username/app_password")
		}
		a := caldav.New(calURL, username, password, source, partner, scheduleCalendarBusyHorizon)
		a.Client = outbound.Client(scheduleCalendarFetchTimeout)
		return a, nil
	default:
		return nil, errors.New("unknown calendar adapter type: " + row.Kind)
	}
}

// pollCalendarIntegration runs one fetch-expand-replace pass for one
// integration, records the outcome (bookkeeping + auto-confirm gate), and
// sweeps that partner's pending auto-confirm holds when the poll succeeded —
// a hold can only be safely auto-confirmed against busy data that was just
// refreshed. A calendar disconnected during the fetch ends the pass: there is
// nothing to record or to sweep.
func (d *Deps) pollCalendarIntegration(ctx context.Context, row CalendarIntegrationRow) {
	adapter, err := BuildCalendarAdapter(row)
	if err != nil {
		d.Logger.Warn("calendar integration misconfigured; skipping poll", "integration_id", row.ID, "adapter", row.Kind, "err", err)
		return
	}
	intervals, err := adapter.FetchBusyIntervals(ctx)
	if err != nil {
		d.recordCalendarPollFailure(ctx, row, err)
		return
	}
	if err := d.Store.ReplaceExternalBusyIntervals(ctx, row.CollectiveID, row.PartnerID, row.Kind+":"+row.ID, toStoreBusyIntervals(intervals)); err != nil {
		if errors.Is(err, ErrCalendarDisconnected) {
			d.Logger.Info("calendar disconnected during its check; nothing written", "integration_id", row.ID)
			return
		}
		d.Logger.Error("external busy interval write failed", "integration_id", row.ID, "err", err)
		d.recordCalendarPollFailure(ctx, row, err)
		return
	}
	if err := d.PartnerIntegrations.RecordPollResult(ctx, row.ID, true); err != nil {
		d.Logger.Warn("poll bookkeeping update failed", "integration_id", row.ID, "err", err)
	}
	d.sweepAutoConfirmHolds(ctx, row.CollectiveID, row.PartnerID)
}

// recordCalendarPollFailure increments the failure counter and, once it
// crosses the threshold, flips the partner back to human confirmation and
// notifies them — fail-closed, visibly (epic #494 item 5): a calendar that
// has stopped answering must not silently keep vouching for auto-confirm.
func (d *Deps) recordCalendarPollFailure(ctx context.Context, row CalendarIntegrationRow, cause error) {
	d.Logger.Warn("calendar poll failed", "integration_id", row.ID, "adapter", row.Kind, "err", cause)
	if err := d.PartnerIntegrations.RecordPollResult(ctx, row.ID, false); err != nil {
		d.Logger.Warn("poll bookkeeping update failed", "integration_id", row.ID, "err", err)
		return
	}
	if row.ConsecutivePollFailures+1 < scheduleCalendarPollFailThreshold {
		return
	}
	d.RevertToHumanConfirmation(ctx, row.CollectiveID, row.PartnerID, "your calendar connection stopped responding, so bookings now need your confirmation again")
}

// revertToHumanConfirmation is the shared fail-closed action for both the
// poll-failure threshold and calendar disconnect: flip confirmation_mode back
// to human whenever it is currently auto. Best-effort — a partner who never
// set auto-confirm has nothing to revert, so GetSettings returning the
// default is not an error path.
func (d *Deps) RevertToHumanConfirmation(ctx context.Context, collectiveID, partnerID, reason string) {
	d.revertModeToHuman(ctx, collectiveID, partnerID, "auto", reason)
}

// revertModeToHuman generalizes the fail-closed revert to any earned notch
// (ADR-0162 S5 adds "agent" alongside S4's "auto") — only touches settings
// currently sitting in fromMode, so a partner who already moved on (or never
// set it) has nothing to revert.
func (d *Deps) revertModeToHuman(ctx context.Context, collectiveID, partnerID, fromMode, reason string) {
	settings, err := d.Store.GetSettings(ctx, collectiveID, partnerID)
	if err != nil {
		d.Logger.Error("schedule settings read failed during fail-closed revert", "partner_id", partnerID, "err", err)
		return
	}
	if settings.ConfirmationMode != fromMode {
		return
	}
	settings.ConfirmationMode = "human"
	settings.AgentID = ""
	if err := d.Store.UpsertSettings(ctx, collectiveID, partnerID, settings); err != nil {
		d.Logger.Error("confirmation-mode revert failed", "partner_id", partnerID, "err", err)
		return
	}
	d.Logger.Info("confirmation mode reverted to human (fail-closed)", "partner_id", partnerID, "from", fromMode, "reason", reason)
}

func toStoreBusyIntervals(in []domainschedule.BusyInterval) []BusyInterval {
	out := make([]BusyInterval, 0, len(in))
	for _, iv := range in {
		out = append(out, BusyInterval{StartsAt: iv.StartsAt, EndsAt: iv.EndsAt})
	}
	return out
}

// RunCalendarPollLoop is the box-wide background poll loop, started once at
// gateway startup (main.go). It runs until ctx is cancelled at shutdown.
// Each tick also actively sweeps stale holds (epic #494 item 6) — riding
// this loop's cadence rather than a dedicated ticker.
func (d *Deps) RunCalendarPollLoop(ctx context.Context, logger *slog.Logger) {
	interval := SchedulePollInterval()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	logger.Info("schedule calendar poll loop starting", "interval", interval)
	for {
		d.RunCalendarPollTick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (d *Deps) RunCalendarPollTick(ctx context.Context) {
	if n, err := d.Store.ExpireAllStaleHolds(ctx); err != nil {
		d.Logger.Error("stale hold expiry sweep failed", "err", err)
	} else if n > 0 {
		d.Logger.Info("expired stale holds", "count", n)
	}

	rows, err := d.PartnerIntegrations.ListCalendarIntegrationsForPolling(ctx)
	if err != nil {
		d.Logger.Error("calendar integration list failed", "err", err)
		return
	}
	for _, row := range rows {
		d.pollCalendarIntegration(ctx, row)
	}

	// Agent-mode holds don't wait on a calendar poll — there is no calendar
	// requirement for this notch — so they ride this loop's cadence directly
	// rather than a dedicated ticker (same convention as the stale-hold sweep
	// above).
	d.sweepAgentModeHolds(ctx)
}
