// schedule_partner_integrations_adapter.go — composition-root glue between
// internal/schedule.PartnerIntegrations (a narrow, locally-defined interface
// the schedule package can compile without importing package main) and
// internal/integrations.Store's calendar-polling methods (integrations moved
// in ADR-0179 Tier 2 slice 4), which return integrations.CalendarIntegration
// Row. Nothing but a type conversion — the schedule package's own
// CalendarIntegrationRow mirrors it field-for-field.
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/integrations"
	"github.com/eyelock/collective/services/gateway/internal/schedule"
)

type schedulePartnerIntegrationsAdapter struct {
	store integrations.Store
}

func (a schedulePartnerIntegrationsAdapter) HasLiveCalendarIntegration(ctx context.Context, collectiveID, partnerID string) (bool, error) {
	return a.store.HasLiveCalendarIntegration(ctx, collectiveID, partnerID)
}

func (a schedulePartnerIntegrationsAdapter) RecordPollResult(ctx context.Context, integrationID string, success bool) error {
	return a.store.RecordPollResult(ctx, integrationID, success)
}

func (a schedulePartnerIntegrationsAdapter) ListCalendarIntegrationsForPolling(ctx context.Context) ([]schedule.CalendarIntegrationRow, error) {
	rows, err := a.store.ListCalendarIntegrationsForPolling(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]schedule.CalendarIntegrationRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, schedule.CalendarIntegrationRow{
			ID:                      r.ID,
			CollectiveID:            r.CollectiveID,
			PartnerID:               r.PartnerID,
			Kind:                    r.Kind,
			Creds:                   r.Creds,
			ConsecutivePollFailures: r.ConsecutivePollFailures,
		})
	}
	return out, nil
}
