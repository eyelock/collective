package integrations

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// fakeStore satisfies Store for handler unit tests without touching a
// database.
type fakeStore struct {
	ownerScope         string
	ownerPartner       string
	ownerAdapter       string
	ownerKind          string
	ownerEnabledSpines []string
	ownerFound         bool
	ownerErr           error

	collectiveList    []PartnerIntegrationSummary
	collectiveListErr error
	adapterCreds      []IntegrationCreds
	adapterCredsErr   error
	createdID         string
	createdParams     CreatePartnerIntegrationParams
	createErr         error
	listResult        []PartnerIntegrationSummary
	listErr           error
	credsResult       map[string]string
	credsErr          error
	deleteErr         error
	updateErr         error

	lastCredsID      string
	lastDeleteID     string
	lastUpdateID     string
	lastUpdateName   string
	lastUpdateCreds  map[string]string
	lastUpdateMeta   map[string]any
	lastUpdateSpines []string

	calendarRows     []CalendarIntegrationRow
	lastPollResultID string
	lastPollResultOK bool
	hasLiveCalendar  bool
}

// testKindForAdapter/testDefaultSpinesForAdapter let test fixtures keep
// setting the fakeStore.ownerAdapter shorthand (a legacy adapter_type
// string) instead of spelling out ownerKind + ownerEnabledSpines at every
// call site — test-only convenience, not a production mapping (that one
// retired with adapter_type, ADR-0180 S5).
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
		return []string{spineDiscuss}
	case "github-issues", "jira":
		return []string{spineTasks}
	case "github-repo", "s3":
		return []string{spineStore}
	case "ical", "caldav":
		return []string{spineSchedule}
	default:
		return []string{}
	}
}

func (f *fakeStore) CreatePartnerIntegration(_ context.Context, p CreatePartnerIntegrationParams) (string, error) {
	f.createdParams = p
	return f.createdID, f.createErr
}
func (f *fakeStore) ListPartnerIntegrations(_ context.Context, _, _ string) ([]PartnerIntegrationSummary, error) {
	return f.listResult, f.listErr
}
func (f *fakeStore) IntegrationHead(_ context.Context, _, _ string) (IntegrationHead, bool, error) {
	scope := f.ownerScope
	if scope == "" {
		scope = OwnerScopePartner
	}
	kind := f.ownerKind
	if kind == "" {
		kind = testKindForAdapter(f.ownerAdapter)
	}
	spines := f.ownerEnabledSpines
	if spines == nil {
		spines = testDefaultSpinesForAdapter(f.ownerAdapter)
	}
	return IntegrationHead{OwnerScope: scope, PartnerID: f.ownerPartner, Kind: kind, EnabledSpines: spines}, f.ownerFound, f.ownerErr
}
func (f *fakeStore) ListCollectiveIntegrations(_ context.Context, _ string) ([]PartnerIntegrationSummary, error) {
	if f.collectiveListErr != nil {
		return nil, f.collectiveListErr
	}
	return f.collectiveList, f.listErr
}
func (f *fakeStore) ListCredentialsForKindSpine(_ context.Context, _, _, _ string) ([]IntegrationCreds, error) {
	return f.adapterCreds, f.adapterCredsErr
}
func (f *fakeStore) GetPartnerIntegrationCreds(_ context.Context, id string) (map[string]string, error) {
	f.lastCredsID = id
	return f.credsResult, f.credsErr
}
func (f *fakeStore) DeleteIntegration(_ context.Context, _, id string) error {
	f.lastDeleteID = id
	return f.deleteErr
}
func (f *fakeStore) UpdateIntegration(_ context.Context, _, id, displayName string, creds map[string]string, meta map[string]any, enabledSpines []string) error {
	f.lastUpdateID = id
	f.lastUpdateName = displayName
	f.lastUpdateCreds = creds
	f.lastUpdateMeta = meta
	f.lastUpdateSpines = enabledSpines
	return f.updateErr
}
func (f *fakeStore) GetNotificationSenderCreds(_ context.Context, _ string) (map[string]string, bool, error) {
	if f.credsErr != nil {
		return nil, false, f.credsErr
	}
	if f.credsResult == nil {
		return nil, false, nil
	}
	return f.credsResult, true, nil
}
func (f *fakeStore) SetNotificationSender(_ context.Context, _, _ string) error {
	return f.updateErr
}
func (f *fakeStore) ListCalendarIntegrationsForPolling(_ context.Context) ([]CalendarIntegrationRow, error) {
	return f.calendarRows, f.listErr
}
func (f *fakeStore) RecordPollResult(_ context.Context, id string, success bool) error {
	f.lastPollResultID = id
	f.lastPollResultOK = success
	return nil
}
func (f *fakeStore) HasLiveCalendarIntegration(_ context.Context, _, _ string) (bool, error) {
	return f.hasLiveCalendar, nil
}

// ---- nonSecretConfig ---------------------------------------------------------

// TestNonSecretConfig_SMTPUsernameProjects guards a regression: smtp_username
// is not a secret (it's an authentication username, shown as plain text in
// the edit form, same as imap_username) but was missing from
// nonSecretCredFields — saved fine, then rendered back blank on every reopen
// of the edit dialog because the API projection silently dropped it.
func TestNonSecretConfig_SMTPUsernameProjects(t *testing.T) {
	got := nonSecretConfig(map[string]string{
		"smtp_username": "c0@example.test",
		"smtp_password": "super-secret", // secret — must never project
	})
	if got["smtp_username"] != "c0@example.test" {
		t.Fatalf("smtp_username missing from non-secret config projection: %v", got)
	}
	if _, present := got["smtp_password"]; present {
		t.Fatalf("smtp_password must never appear in the non-secret config projection: %v", got)
	}
}

// ---- handleCreateIntegration (validation) -------------------------------------

func TestHandleCreateIntegration_UnknownAdapter(t *testing.T) {
	d := &Deps{Store: &fakeStore{}, Collectives: happyResolver(), Logger: discardLogger(), Perms: &fakePerms{}}
	rec := httptest.NewRecorder()
	body := `{"kind":"unknown","display_name":"x","workspace_id":"` + uuid.New().String() + `","credentials":{}}`
	r := ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil)
	d.HandleCreateIntegration(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleCreateIntegration_MissingDisplayName(t *testing.T) {
	d := &Deps{Store: &fakeStore{}, Collectives: happyResolver(), Logger: discardLogger(), Perms: &fakePerms{}}
	rec := httptest.NewRecorder()
	body := `{"kind":"slack","display_name":"","workspace_id":"` + uuid.New().String() + `","credentials":{}}`
	r := ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil)
	d.HandleCreateIntegration(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleCreateIntegration_BadWorkspaceID(t *testing.T) {
	// Partner scope needs a workspace UUID for the per-workspace encryption key.
	d := &Deps{Store: &fakeStore{}, Collectives: happyResolver(), Logger: discardLogger(), Perms: &fakePerms{}}
	rec := httptest.NewRecorder()
	body := `{"kind":"slack","display_name":"My Slack","workspace_id":"not-uuid","credentials":{}}`
	r := ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil)
	d.HandleCreateIntegration(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

// ---- handleListIntegrations (no permission checker wired) ----------------------

func TestHandleListIntegrations_NoPermsDegradesToOwnRows(t *testing.T) {
	store := &fakeStore{
		listResult: []PartnerIntegrationSummary{
			{ID: "id-1", OwnerScope: "partner", Kind: "slack", DisplayName: "My Slack"},
		},
		collectiveList: []PartnerIntegrationSummary{
			{ID: "ci-1", OwnerScope: "collective", Kind: "slack", DisplayName: "Eyelock Slack"},
		},
	}
	d := &Deps{Store: store, Collectives: happyResolver(), Logger: discardLogger()}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/integrations", "", vCaller, vSlug, nil)
	d.HandleListIntegrations(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); strings.Contains(got, "ci-1") {
		t.Errorf("collective rows must not leak without a permission check: %s", got)
	}
}

// ---- handleDeleteIntegration ---------------------------------------------------

func TestHandleDeleteIntegration_BadIDIs404(t *testing.T) {
	// A malformed id and a missing row are the same silent 404.
	d := &Deps{Store: &fakeStore{}, Collectives: happyResolver(), Logger: discardLogger(), Perms: &fakePerms{}}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/integrations/bad", "", vCaller, vSlug, map[string]string{"id": "not-uuid"})
	d.HandleDeleteIntegration(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestHandleDeleteIntegration_OwnRowOK(t *testing.T) {
	store := &fakeStore{ownerFound: true, ownerPartner: vCaller, ownerAdapter: "slack"}
	d := &Deps{Store: store, Collectives: happyResolver(), Logger: discardLogger(), Perms: &fakePerms{}}
	id := uuid.New().String()
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/integrations/"+id, "", vCaller, vSlug, map[string]string{"id": id})
	d.HandleDeleteIntegration(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if store.lastDeleteID != id {
		t.Errorf("deleted id = %q, want %q", store.lastDeleteID, id)
	}
}
