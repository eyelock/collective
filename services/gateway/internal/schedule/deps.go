package schedule

import (
	"context"
	"log/slog"

	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/notifications"
	"github.com/eyelock/collective/services/gateway/internal/partyclient"
	"github.com/eyelock/collective/services/gateway/internal/perms"
)

// PartnerIntegrations is the narrow slice of partner_integration_store.go's
// (package main) store this domain needs — a locally-defined interface
// (rather than importing main's own, which is unexported and unimportable)
// satisfied structurally by main's pgxPartnerIntegrationStore. main.go's
// composition root wraps it to convert calendarIntegrationRow ->
// CalendarIntegrationRow.
type PartnerIntegrations interface {
	// HasLiveCalendarIntegration reports whether partnerID has at least one
	// live (non-disconnected) ical/caldav integration — the auto-confirm
	// notch's prerequisite gate.
	HasLiveCalendarIntegration(ctx context.Context, collectiveID, partnerID string) (bool, error)
	// RecordPollResult updates one integration's poll bookkeeping: success
	// resets the failure counter, failure increments it.
	RecordPollResult(ctx context.Context, integrationID string, success bool) error
	// ListCalendarIntegrationsForPolling returns every live ical/caldav
	// integration due for the box-wide poll tick.
	ListCalendarIntegrationsForPolling(ctx context.Context) ([]CalendarIntegrationRow, error)
}

// Deps holds exactly the dependencies the schedule handlers need — the
// narrow struct that replaces *server for this domain (ADR-0178 Part 1 Tier
// 1, same pattern as internal/questions).
type Deps struct {
	Store               Store
	Collectives         collective.Resolver
	Logger              *slog.Logger
	Perms               perms.Checker
	Notifications       notifications.Store
	Parties             partyclient.Checker
	PartnerIntegrations PartnerIntegrations
	// FeedHost/FeedScheme name the ical UID domain + subscribe-link host/
	// scheme (WEB_PUBLIC_URL-derived) — configurable, never hardcoded, so a
	// single build serves every environment.
	FeedHost   string
	FeedScheme string
}
