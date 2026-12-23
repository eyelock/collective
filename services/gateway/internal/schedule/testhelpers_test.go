package schedule

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/notifications"
)

// Shared test scaffolding, duplicated from services/gateway's package-main
// seam_test.go / handlers_tickets_test.go / approval_test.go rather than
// imported — this package can't import package main, and these are small,
// generic test-only helpers (ADR-0178 Part 1 Tier 1 migration pattern).

const (
	vCaller   = "11111111-1111-1111-1111-111111111111"
	vSlug     = "c0"
	vUUID     = "22222222-2222-2222-2222-222222222222"
	vUsername = "test-user"

	schedBooker = vCaller
	schedBookee = "88888888-8888-8888-8888-888888888888"

	authzSource   = "55555555-5555-5555-5555-555555555555"
	authzStranger = "66666666-6666-6666-6666-666666666666"
)

var errTest = errors.New("boom")

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeResolver stands in for *collective.Cache. id is returned for any slug;
// err drives the CallerUUID 401 branch.
type fakeResolver struct {
	id  string
	err error
}

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return f.id, f.err }

func happyResolver() fakeResolver { return fakeResolver{id: "c-uuid"} }

// ctxReq builds a request carrying caller identity in context (as the auth
// middleware would) plus optional path values.
func ctxReq(method, target, body, partnerID, collectiveSlug string, paths map[string]string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	ctx := authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", vUsername)
	for k, v := range paths {
		r.SetPathValue(k, v)
	}
	return r.WithContext(ctx)
}

// fakePermissionChecker fakes the registry RBAC decision seam (ADR-0087).
// nil allowed → every check passes; otherwise keyed permission|scopeType|scopeID.
type fakePermissionChecker struct {
	allowed map[string]bool
	err     error
	calls   int
}

func (f *fakePermissionChecker) HasPermission(_ context.Context, _, _, permission, scopeType, scopeID string) (bool, error) {
	f.calls++
	if f.err != nil {
		return false, f.err
	}
	if f.allowed == nil {
		return true, nil
	}
	return f.allowed[permission+"|"+scopeType+"|"+scopeID], nil
}

// fakePartyChecker fakes the internal parties read (ADR-0084/0087).
// nil parties → everyone is a party; otherwise keyed kind|id → member set.
type fakePartyChecker struct {
	parties map[string][]string
	err     error
	calls   int
}

func (f *fakePartyChecker) IsParty(_ context.Context, _, kind, id, partnerID string) (bool, error) {
	f.calls++
	if f.err != nil {
		return false, f.err
	}
	if f.parties == nil {
		return true, nil
	}
	for _, p := range f.parties[kind+"|"+id] {
		if p == partnerID {
			return true, nil
		}
	}
	return false, nil
}

// recordingNotificationStore records MarkSeenBySubject (inbox-item resolution).
type recordingNotificationStore struct {
	seenSubjects []string
	markSeenErr  error
}

func (f *recordingNotificationStore) ListNotifications(_ context.Context, _, _ string, _ bool, _, _ int) ([]notifications.View, error) {
	return nil, nil
}
func (f *recordingNotificationStore) MarkSeen(_ context.Context, _, _, _ string) (int64, error) {
	return 0, nil
}
func (f *recordingNotificationStore) MarkAllSeen(_ context.Context, _, _ string) (int64, error) {
	return 0, nil
}
func (f *recordingNotificationStore) MarkSeenBySubject(_ context.Context, _, subjectID, _ string) (int64, error) {
	if f.markSeenErr != nil {
		return 0, f.markSeenErr
	}
	f.seenSubjects = append(f.seenSubjects, subjectID)
	return 1, nil
}

// fakePartnerIntegrations is the minimal PartnerIntegrations fake schedule's
// own tests need (distinct from the much larger partner_integration_store_
// test.go fake in package main, which covers the whole integrations domain).
type fakePartnerIntegrations struct {
	hasLiveCalendar    bool
	hasLiveCalendarErr error
	recordPollErr      error
	rows               []CalendarIntegrationRow
	listErr            error

	lastRecordPollID string
	lastRecordPollOK bool
}

func (f *fakePartnerIntegrations) HasLiveCalendarIntegration(_ context.Context, _, _ string) (bool, error) {
	if f.hasLiveCalendarErr != nil {
		return false, f.hasLiveCalendarErr
	}
	return f.hasLiveCalendar, nil
}
func (f *fakePartnerIntegrations) RecordPollResult(_ context.Context, id string, success bool) error {
	f.lastRecordPollID = id
	f.lastRecordPollOK = success
	if f.recordPollErr != nil {
		return f.recordPollErr
	}
	return nil
}
func (f *fakePartnerIntegrations) ListCalendarIntegrationsForPolling(_ context.Context) ([]CalendarIntegrationRow, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.rows, nil
}

// depsFor builds a *Deps with the schedule seams faked. Default authz:
// allow-all perms/parties (denial tests inject restrictive fakes).
func depsFor(fs Store) (*Deps, *recordingNotificationStore) {
	ns := &recordingNotificationStore{}
	return &Deps{
		Store:               fs,
		Collectives:         happyResolver(),
		Logger:              discardLogger(),
		Perms:               &fakePermissionChecker{allowed: map[string]bool{}},
		Notifications:       ns,
		Parties:             &fakePartyChecker{parties: map[string][]string{}},
		PartnerIntegrations: &fakePartnerIntegrations{},
		FeedHost:            "collective.test",
		FeedScheme:          "https",
	}, ns
}
