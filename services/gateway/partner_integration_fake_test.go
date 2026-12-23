package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/integrations"
)

// fakePartnerIntegrationStore satisfies integrations.Store for the handful of
// OTHER domains' (bindings, echo, internal_deliver, schedule adapter,
// tickets) unit tests that still exercise s.partnerIntegrations directly —
// kept here in package main (rather than moving into internal/integrations'
// own test file) because these consumers haven't moved and can't reach a
// fake defined inside another package's _test.go (ADR-0179 Tier 2 slice 4).
// internal/integrations' own tests define their own, narrower fakes.
type fakePartnerIntegrationStore struct {
	ownerScope         string
	ownerPartner       string
	ownerAdapter       string
	ownerKind          string
	ownerEnabledSpines []string
	ownerFound         bool
	ownerErr           error

	collectiveList  []integrations.PartnerIntegrationSummary
	adapterCreds    []integrations.IntegrationCreds
	adapterCredsErr error
	createdID       string
	createdParams   integrations.CreatePartnerIntegrationParams
	createErr       error
	listResult      []integrations.PartnerIntegrationSummary
	listErr         error
	credsResult     map[string]string
	credsErr        error
	deleteErr       error
	updateErr       error

	lastCreateParams integrations.CreatePartnerIntegrationParams
	lastCredsID      string
	lastDeleteID     string
	lastUpdateID     string
	lastUpdateName   string
	lastUpdateCreds  map[string]string
	lastUpdateMeta   map[string]any
	lastUpdateSpines []string

	calendarRows     []calendarIntegrationRow
	lastPollResultID string
	lastPollResultOK bool
	hasLiveCalendar  bool
}

func (f *fakePartnerIntegrationStore) CreatePartnerIntegration(_ context.Context, p integrations.CreatePartnerIntegrationParams) (string, error) {
	f.createdParams = p
	f.lastCreateParams = p
	return f.createdID, f.createErr
}
func (f *fakePartnerIntegrationStore) ListPartnerIntegrations(_ context.Context, _, _ string) ([]integrations.PartnerIntegrationSummary, error) {
	return f.listResult, f.listErr
}

// testKindForAdapter/testDefaultSpinesForAdapter let test fixtures keep
// setting the old fakePartnerIntegrationStore.ownerAdapter shorthand (a
// legacy adapter_type string) instead of spelling out ownerKind +
// ownerEnabledSpines at every call site — test-only convenience, not a
// production mapping (that one retired with adapter_type, ADR-0180 S5).
func testKindForAdapter(adapterType string) string {
	switch adapterType {
	case "github-issues", "github-discussions", "github-repo":
		return "github"
	default:
		return adapterType
	}
}

func testDefaultSpinesForAdapter(adapterType string) []string {
	switch adapterType {
	case "slack", "github-discussions":
		return []string{"discuss"}
	case "github-issues", "jira":
		return []string{"tasks"}
	case "github-repo", "s3":
		return []string{"store"}
	case "ical", "caldav":
		return []string{"schedule"}
	default:
		return []string{}
	}
}

func (f *fakePartnerIntegrationStore) IntegrationHead(_ context.Context, _, _ string) (integrations.IntegrationHead, bool, error) {
	scope := f.ownerScope
	if scope == "" {
		scope = integrationOwnerPartner
	}
	kind := f.ownerKind
	if kind == "" {
		kind = testKindForAdapter(f.ownerAdapter)
	}
	spines := f.ownerEnabledSpines
	if spines == nil {
		spines = testDefaultSpinesForAdapter(f.ownerAdapter)
	}
	return integrations.IntegrationHead{OwnerScope: scope, PartnerID: f.ownerPartner, Kind: kind, EnabledSpines: spines}, f.ownerFound, f.ownerErr
}
func (f *fakePartnerIntegrationStore) ListCollectiveIntegrations(_ context.Context, _ string) ([]integrations.PartnerIntegrationSummary, error) {
	return f.collectiveList, f.listErr
}
func (f *fakePartnerIntegrationStore) ListCredentialsForKindSpine(_ context.Context, _, _, _ string) ([]integrations.IntegrationCreds, error) {
	return f.adapterCreds, f.adapterCredsErr
}
func (f *fakePartnerIntegrationStore) GetPartnerIntegrationCreds(_ context.Context, id string) (map[string]string, error) {
	f.lastCredsID = id
	return f.credsResult, f.credsErr
}
func (f *fakePartnerIntegrationStore) DeleteIntegration(_ context.Context, _, id string) error {
	f.lastDeleteID = id
	return f.deleteErr
}
func (f *fakePartnerIntegrationStore) UpdateIntegration(_ context.Context, _, id, displayName string, creds map[string]string, meta map[string]any, enabledSpines []string) error {
	f.lastUpdateID = id
	f.lastUpdateName = displayName
	f.lastUpdateCreds = creds
	f.lastUpdateMeta = meta
	f.lastUpdateSpines = enabledSpines
	return f.updateErr
}
func (f *fakePartnerIntegrationStore) GetNotificationSenderCreds(_ context.Context, _ string) (map[string]string, bool, error) {
	if f.credsErr != nil {
		return nil, false, f.credsErr
	}
	if f.credsResult == nil {
		return nil, false, nil
	}
	return f.credsResult, true, nil
}
func (f *fakePartnerIntegrationStore) SetNotificationSender(_ context.Context, _, _ string) error {
	return f.updateErr
}
func (f *fakePartnerIntegrationStore) ListCalendarIntegrationsForPolling(_ context.Context) ([]calendarIntegrationRow, error) {
	return f.calendarRows, f.listErr
}
func (f *fakePartnerIntegrationStore) RecordPollResult(_ context.Context, id string, success bool) error {
	f.lastPollResultID = id
	f.lastPollResultOK = success
	return nil
}
func (f *fakePartnerIntegrationStore) HasLiveCalendarIntegration(_ context.Context, _, _ string) (bool, error) {
	return f.hasLiveCalendar, nil
}
