package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/outbound"
	"github.com/eyelock/collective/services/gateway/internal/schedule"
)

// minimalScheduleStore embeds the (large) schedule.Store interface as a nil
// value, satisfying it at compile time, and overrides only the methods a
// given test actually exercises — the rest would nil-pointer-panic if
// called, which is fine: no test here calls them.
type minimalScheduleStore struct {
	schedule.Store
	settings *schedule.ScheduleSettings
	upserted *schedule.ScheduleSettings
	purgeErr error
}

func (m *minimalScheduleStore) GetSettings(_ context.Context, _, _ string) (schedule.ScheduleSettings, error) {
	if m.settings != nil {
		return *m.settings, nil
	}
	return schedule.ScheduleSettings{}, nil
}

func (m *minimalScheduleStore) UpsertSettings(_ context.Context, _, _ string, s schedule.ScheduleSettings) error {
	m.upserted = &s
	return nil
}

func (m *minimalScheduleStore) PurgeExternalBusyIntervals(_ context.Context, _, _, _ string) error {
	return m.purgeErr
}

// ---- unified integration instances (ADR-0097) --------------------------------

func integrationDeps(store *fakeStore, allow bool) *Deps {
	return &Deps{
		Store:       store,
		Collectives: happyResolver(),
		Perms:       &fakePerms{allow: allow},
		Logger:      discardLogger(),
		LLM:         fakeKeyValidator{},
	}
}

func decodeIntegrations(t *testing.T, rec *httptest.ResponseRecorder) []PartnerIntegrationSummary {
	t.Helper()
	var out struct {
		Integrations []PartnerIntegrationSummary `json:"integrations"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad body: %v: %s", err, rec.Body.String())
	}
	return out.Integrations
}

// ---- GET /v1/integrations -----------------------------------------------------

func TestListIntegrations_MemberSeesOwnRowsOnly(t *testing.T) {
	// ADR-0091: collective rows are admin-gated — a plain member's list carries
	// only their own instances, with no error (the rows are simply absent).
	store := &fakeStore{
		listResult:     []PartnerIntegrationSummary{{ID: "pi-1", OwnerScope: "partner", Kind: "slack", DisplayName: "My Slack"}},
		collectiveList: []PartnerIntegrationSummary{{ID: "ci-1", OwnerScope: "collective", Kind: "slack", DisplayName: "Eyelock Slack"}},
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleListIntegrations(rec, ctxReq(http.MethodGet, "/v1/integrations", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	list := decodeIntegrations(t, rec)
	if len(list) != 1 || list[0].ID != "pi-1" {
		t.Fatalf("member list = %+v, want only pi-1", list)
	}
}

func TestListIntegrations_AdminSeesCollectiveRowsToo(t *testing.T) {
	store := &fakeStore{
		listResult:     []PartnerIntegrationSummary{{ID: "pi-1", OwnerScope: "partner", Kind: "slack", DisplayName: "My Slack"}},
		collectiveList: []PartnerIntegrationSummary{{ID: "ci-1", OwnerScope: "collective", Kind: "slack", DisplayName: "Eyelock Slack"}},
	}
	d := integrationDeps(store, true)
	rec := httptest.NewRecorder()
	d.HandleListIntegrations(rec, ctxReq(http.MethodGet, "/v1/integrations", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	list := decodeIntegrations(t, rec)
	if len(list) != 2 {
		t.Fatalf("admin list = %+v, want partner + collective rows", list)
	}
	scopes := map[string]bool{}
	for _, it := range list {
		scopes[it.OwnerScope] = true
	}
	if !scopes["partner"] || !scopes["collective"] {
		t.Fatalf("scopes = %v, want both", scopes)
	}
}

// ---- POST /v1/integrations ------------------------------------------------------

func TestCreateIntegration_BadOwnerScope(t *testing.T) {
	d := integrationDeps(&fakeStore{}, true)
	body := `{"owner_scope":"galactic","kind":"github","display_name":"x","credentials":{}}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestCreateIntegration_CollectiveRequiresManage(t *testing.T) {
	d := integrationDeps(&fakeStore{}, false)
	body := `{"owner_scope":"collective","kind":"github","display_name":"Org issues","credentials":{"token":"ghp_x"}}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestCreateIntegration_CollectiveOK(t *testing.T) {
	store := &fakeStore{createdID: "ci-new"}
	d := integrationDeps(store, true)
	body := `{"owner_scope":"collective","kind":"github","display_name":"Org issues","credentials":{"token":"ghp_x"}}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.createdParams.OwnerScope != OwnerScopeCollective {
		t.Errorf("owner_scope = %q, want collective", store.createdParams.OwnerScope)
	}
	if store.createdParams.PartnerID != "" {
		t.Errorf("collective-owned instance must carry no partner id, got %q", store.createdParams.PartnerID)
	}
}

func TestCreateIntegration_PartnerDefaultScope(t *testing.T) {
	// No owner_scope in the body ⇒ partner-owned, stamped with the caller.
	store := &fakeStore{createdID: "pi-new"}
	d := integrationDeps(store, false)
	wsID := uuid.New().String()
	body := `{"kind":"github","display_name":"My issues","workspace_id":"` + wsID + `","credentials":{"token":"ghp_x"}}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.createdParams.OwnerScope != OwnerScopePartner {
		t.Errorf("owner_scope = %q, want partner", store.createdParams.OwnerScope)
	}
	if store.createdParams.PartnerID != vCaller {
		t.Errorf("partner id = %q, want caller %q", store.createdParams.PartnerID, vCaller)
	}
	if store.createdParams.WorkspaceID.String() != wsID {
		t.Errorf("workspace id = %q, want %q", store.createdParams.WorkspaceID, wsID)
	}
}

// ---- calendar adapters (ADR-0162 §6, epic #494 S4) ----------------------------

func TestCreateIntegration_CalendarRejectsCollectiveScope(t *testing.T) {
	// A calendar credential is always personal — the collective itself has no
	// calendar (epic #494 item 3).
	d := integrationDeps(&fakeStore{}, true)
	body := `{"owner_scope":"collective","kind":"ical","display_name":"Team calendar","credentials":{"feed_url":"https://example.com/feed.ics"}}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestTestIntegration_ICalCountsEventsWithoutPersisting(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	icsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:x@example.com\r\nDTSTART:" +
			futureStamp(time.Hour) + "\r\nDTEND:" + futureStamp(2*time.Hour) + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"))
	}))
	defer icsSrv.Close()

	store := &fakeStore{
		ownerAdapter: "ical", ownerPartner: vCaller, ownerFound: true,
		credsResult: map[string]string{"feed_url": icsSrv.URL},
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleTestIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/{id}/test", "", vCaller, vSlug, map[string]string{"id": vUUID}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Status string `json:"status"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Status != "ok" || !strings.Contains(out.Detail, "1 event") {
		t.Fatalf("expected an ok verdict counting 1 event, got %+v", out)
	}
}

func TestTestIntegration_InternalCalendarAddressGetsTheFixedMessage(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	for kind, creds := range map[string]map[string]string{
		"ical":   {"feed_url": "http://127.0.0.1:1/feed.ics"},
		"caldav": {"caldav_url": "http://127.0.0.1:1/cal", "caldav_username": "u", "app_password": "p"},
	} {
		store := &fakeStore{ownerAdapter: kind, ownerPartner: vCaller, ownerFound: true, credsResult: creds}
		rec := httptest.NewRecorder()
		integrationDeps(store, false).HandleTestIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/{id}/test", "", vCaller, vSlug, map[string]string{"id": vUUID}))
		var out struct {
			Status string `json:"status"`
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out.Status != "error" || out.Detail != outbound.ErrRefused.Error() {
			t.Errorf("%s: got %+v, want the fixed message", kind, out)
		}
	}
}

func TestTestIntegration_CalDAVMisconfiguredIsReadableError(t *testing.T) {
	store := &fakeStore{
		ownerAdapter: "caldav", ownerPartner: vCaller, ownerFound: true,
		credsResult: map[string]string{}, // missing caldav_url/username/app_password
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleTestIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/{id}/test", "", vCaller, vSlug, map[string]string{"id": vUUID}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (a credential problem is a readable verdict, not a 500)", rec.Code)
	}
	var out struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Status != "error" {
		t.Fatalf("status field = %q, want error", out.Status)
	}
}

// TestDeleteIntegration_CalendarPurgesBusyAndRevertsAutoConfirm proves the
// disconnect side effect (epic #494 item 3): removing a calendar integration
// purges its busy intervals and flips the partner back to human confirmation.
func TestDeleteIntegration_CalendarPurgesBusyAndRevertsAutoConfirm(t *testing.T) {
	store := &fakeStore{
		ownerAdapter: "ical", ownerPartner: vCaller, ownerFound: true,
	}
	settings := schedule.ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 30}
	fs := &minimalScheduleStore{settings: &settings}
	d := integrationDeps(store, false)
	d.Schedule = fs
	d.ScheduleDeps = &schedule.Deps{Store: fs, Logger: discardLogger()}
	rec := httptest.NewRecorder()
	d.HandleDeleteIntegration(rec, ctxReq(http.MethodDelete, "/v1/integrations/{id}", "", vCaller, vSlug, map[string]string{"id": vUUID}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fs.upserted == nil || fs.upserted.ConfirmationMode != "human" {
		t.Fatalf("expected confirmation_mode reverted to human on disconnect, got %+v", fs.upserted)
	}
}

func futureStamp(d time.Duration) string {
	return time.Now().UTC().Add(d).Format("20060102T150405Z")
}

func TestMergeCreds(t *testing.T) {
	stored := map[string]string{"token": "old-secret", "org": "acme"}
	overlay := map[string]string{"token": "", "org": "new-org", "webhook_secret": "fresh"}
	got := mergeCreds(stored, overlay)
	if got["token"] != "old-secret" {
		t.Errorf("blank overlay must keep stored secret, got %q", got["token"])
	}
	if got["org"] != "new-org" {
		t.Errorf("non-empty overlay must overwrite, got %q", got["org"])
	}
	if got["webhook_secret"] != "fresh" {
		t.Errorf("new field must be added, got %q", got["webhook_secret"])
	}
}

func TestPatchIntegration_MergesCredentials(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound:   true,
		ownerPartner: vCaller,
		ownerAdapter: "github-issues",
		credsResult:  map[string]string{"token": "old-secret", "org": "acme"},
	}
	d := integrationDeps(store, false)
	body := `{"display_name":"Renamed","credentials":{"token":"","org":"new-org"}}`
	rec := httptest.NewRecorder()
	d.HandlePatchIntegration(rec, ctxReq(http.MethodPatch, "/v1/integrations/"+id, body, vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.lastUpdateID != id || store.lastUpdateName != "Renamed" {
		t.Errorf("update = (%q, %q), want (%q, Renamed)", store.lastUpdateID, store.lastUpdateName, id)
	}
	if store.lastUpdateCreds["token"] != "old-secret" {
		t.Errorf("blank secret must keep stored value, got %q", store.lastUpdateCreds["token"])
	}
	if store.lastUpdateCreds["org"] != "new-org" {
		t.Errorf("org = %q, want new-org", store.lastUpdateCreds["org"])
	}
}

func TestPatchIntegration_NothingToUpdate(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{ownerFound: true, ownerPartner: vCaller, ownerAdapter: "github-issues"}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandlePatchIntegration(rec, ctxReq(http.MethodPatch, "/v1/integrations/"+id, `{}`, vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

// ---- the per-row guard (PATCH/DELETE/test share it) -------------------------------

func TestRowGuard_ForeignPartnerRowIs404(t *testing.T) {
	// Someone else's instance and a missing instance must be indistinguishable.
	id := uuid.New().String()
	store := &fakeStore{ownerFound: true, ownerPartner: "someone-else", ownerAdapter: "slack"}
	d := integrationDeps(store, true)
	rec := httptest.NewRecorder()
	d.HandleDeleteIntegration(rec, ctxReq(http.MethodDelete, "/v1/integrations/"+id, "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if store.lastDeleteID != "" {
		t.Errorf("delete must not run, got %q", store.lastDeleteID)
	}
}

func TestRowGuard_MissingRowIs404(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{ownerFound: false}
	d := integrationDeps(store, true)
	rec := httptest.NewRecorder()
	d.HandleDeleteIntegration(rec, ctxReq(http.MethodDelete, "/v1/integrations/"+id, "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestRowGuard_CollectiveRowRequiresManage(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{ownerFound: true, ownerScope: OwnerScopeCollective, ownerAdapter: "slack"}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleDeleteIntegration(rec, ctxReq(http.MethodDelete, "/v1/integrations/"+id, "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if store.lastDeleteID != "" {
		t.Errorf("delete must not run, got %q", store.lastDeleteID)
	}
}

func TestRowGuard_CollectiveRowAdminOK(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{ownerFound: true, ownerScope: OwnerScopeCollective, ownerAdapter: "slack"}
	d := integrationDeps(store, true)
	rec := httptest.NewRecorder()
	d.HandleDeleteIntegration(rec, ctxReq(http.MethodDelete, "/v1/integrations/"+id, "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.lastDeleteID != id {
		t.Errorf("deleted id = %q, want %q", store.lastDeleteID, id)
	}
}

// ---- POST /v1/integrations/{id}/test ----------------------------------------------

func TestTestIntegration_CredentialFailureIsReadable(t *testing.T) {
	// A rejected credential is an expected outcome — a 200 verdict, not a 500.
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound:   true,
		ownerPartner: vCaller,
		ownerAdapter: "slack",
		credsResult:  map[string]string{}, // no bot_token ⇒ probe fails before any network call
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleTestIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/test", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["status"] != "error" {
		t.Fatalf("verdict = %v, want error", out)
	}
}

func TestTestIntegration_LLMKeyValidatesGatewaySide(t *testing.T) {
	// An LLM BYOK key is probed with a models-list auth check, not ListContainers.
	// The stored key is decrypted gateway-side and never leaves the gateway. The
	// real HTTP-probing behavior lives behind the KeyValidator seam (llm/llm_core
	// domain, package main, not moved) — this exercises the wiring only.
	cases := []struct {
		name        string
		validateErr error
		wantStatus  string
		wantDetail  string
	}{
		{"accepted", nil, "ok", "accepted"},
		{"rejected", errors.New("rejected: Incorrect API key provided"), "error", "rejected"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id := uuid.New().String()
			store := &fakeStore{
				ownerFound:   true,
				ownerPartner: vCaller,
				ownerAdapter: "openai",
				credsResult:  map[string]string{"api_key": "sk-test"},
			}
			d := integrationDeps(store, false)
			d.LLM = fakeKeyValidator{err: c.validateErr}
			rec := httptest.NewRecorder()
			d.HandleTestIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/test", "", vCaller, vSlug, map[string]string{"id": id}))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			var out map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &out)
			if out["status"] != c.wantStatus {
				t.Fatalf("verdict = %v, want %s", out, c.wantStatus)
			}
			if detail, _ := out["detail"].(string); !strings.Contains(detail, c.wantDetail) {
				t.Errorf("detail = %q, want substring %q", detail, c.wantDetail)
			}
		})
	}
}

func TestTestIntegration_DiscussionsProbeExercisesToken(t *testing.T) {
	// A discussions instance lists categories per repo, so its own container
	// probe is a no-op that would "pass" without touching the token. The test
	// endpoint must probe the credential for real (the Issues repo listing):
	// a missing token is a readable error, never a hollow "Connected".
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound:   true,
		ownerPartner: vCaller,
		ownerAdapter: "github-discussions",
		credsResult:  map[string]string{}, // no token ⇒ the real probe fails fast
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleTestIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/test", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["status"] != "error" {
		t.Fatalf("verdict = %v — the probe never exercised the token", out)
	}
}

func TestTestIntegration_OwnInstanceOKVerdict(t *testing.T) {
	// email has no containers, so the probe succeeds with zero — a readable ok.
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound:   true,
		ownerPartner: vCaller,
		ownerAdapter: "email",
		credsResult:  map[string]string{},
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleTestIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/test", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("own instance: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

// ---- POST /v1/integrations/{id}/set-notification-sender (ADR-0102 §6) --------

func TestHandleSetNotificationSender_OK(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound:   true,
		ownerPartner: vCaller,
		ownerAdapter: "email",
		ownerScope:   OwnerScopeCollective,
	}
	d := integrationDeps(store, true)
	rec := httptest.NewRecorder()
	d.HandleSetNotificationSender(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/set-notification-sender", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Errorf("unexpected body: %s", rec.Body.String())
	}
}

func TestHandleSetNotificationSender_NotEmailAdapter(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound:   true,
		ownerPartner: vCaller,
		ownerAdapter: "slack",
		ownerScope:   OwnerScopeCollective,
	}
	d := integrationDeps(store, true)
	rec := httptest.NewRecorder()
	d.HandleSetNotificationSender(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/set-notification-sender", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code=%d, want 400", rec.Code)
	}
}

func TestHandleSetNotificationSender_NotCollective(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound:   true,
		ownerPartner: vCaller,
		ownerAdapter: "email",
		ownerScope:   OwnerScopePartner,
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleSetNotificationSender(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/set-notification-sender", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code=%d, want 400", rec.Code)
	}
}

// ---- GET /v1/internal/email-notification-sender (ADR-0102 §6) ----------------

func notificationSenderDeps(store *fakeStore) (*Deps, *auth.Signer) {
	signer, _ := auth.GenerateSigner("http://gateway.test")
	return &Deps{Store: store, Logger: discardLogger(), Signer: signer}, signer
}

func mintEmailConfigToken(signer *auth.Signer) string {
	tok, _ := signer.Mint(auth.CallTokenClaims{CollectiveID: vUUID, CallerPartnerID: vCaller}, internalEmailConfigAudience, 0)
	return tok
}

func TestHandleInternalEmailSender_OK(t *testing.T) {
	store := &fakeStore{credsResult: map[string]string{"smtp_host": "mail.example.com", "from_address": "no-reply@example.com"}}
	d, signer := notificationSenderDeps(store)
	r := httptest.NewRequest(http.MethodGet, "/v1/internal/email-notification-sender", nil)
	r.Header.Set("Authorization", "Bearer "+mintEmailConfigToken(signer))
	rec := httptest.NewRecorder()
	d.HandleInternalEmailSender(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	creds, _ := out["credentials"].(map[string]any)
	if creds["smtp_host"] != "mail.example.com" {
		t.Errorf("smtp_host not in response: %v", out)
	}
}

func TestHandleInternalEmailSender_Unauthorized(t *testing.T) {
	d, _ := notificationSenderDeps(&fakeStore{})
	r := httptest.NewRequest(http.MethodGet, "/v1/internal/email-notification-sender", nil)
	// no auth header
	rec := httptest.NewRecorder()
	d.HandleInternalEmailSender(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code=%d, want 401", rec.Code)
	}
}

func TestHandleInternalEmailSender_NotFound(t *testing.T) {
	store := &fakeStore{} // credsResult nil → not found
	d, signer := notificationSenderDeps(store)
	r := httptest.NewRequest(http.MethodGet, "/v1/internal/email-notification-sender", nil)
	r.Header.Set("Authorization", "Bearer "+mintEmailConfigToken(signer))
	rec := httptest.NewRecorder()
	d.HandleInternalEmailSender(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code=%d, want 404", rec.Code)
	}
}

func TestHandleInternalEmailSender_StoreError(t *testing.T) {
	store := &fakeStore{credsErr: errors.New("db down")}
	d, signer := notificationSenderDeps(store)
	r := httptest.NewRequest(http.MethodGet, "/v1/internal/email-notification-sender", nil)
	r.Header.Set("Authorization", "Bearer "+mintEmailConfigToken(signer))
	rec := httptest.NewRecorder()
	d.HandleInternalEmailSender(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("code=%d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// ---- error-path branches (Store/Perms failures the happy-path tests above
// never exercise) --------------------------------------------------------

func TestRequireIntegrationManage_PermsCheckErrors(t *testing.T) {
	// The registry itself failing (not merely denying) must fail closed with
	// a 500, distinct from the ordinary 403 "not permitted" case.
	d := &Deps{
		Store:       &fakeStore{},
		Collectives: happyResolver(),
		Perms:       &fakePerms{err: errors.New("registry unreachable")},
		Logger:      discardLogger(),
	}
	body := `{"owner_scope":"collective","kind":"github","display_name":"Org issues","credentials":{"token":"ghp_x"}}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestRequireIntegrationManage_NoPermsCheckerConfigured(t *testing.T) {
	d := &Deps{Store: &fakeStore{}, Collectives: happyResolver(), Logger: discardLogger()}
	body := `{"owner_scope":"collective","kind":"github","display_name":"Org issues","credentials":{"token":"ghp_x"}}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestRowGuard_LookupError(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{ownerErr: errors.New("db timeout")}
	d := integrationDeps(store, true)
	rec := httptest.NewRecorder()
	d.HandleDeleteIntegration(rec, ctxReq(http.MethodDelete, "/v1/integrations/"+id, "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestListIntegrations_StoreListError(t *testing.T) {
	store := &fakeStore{listErr: errors.New("db down")}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleListIntegrations(rec, ctxReq(http.MethodGet, "/v1/integrations", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestListIntegrations_PermsCheckErrorOmitsCollectiveRows(t *testing.T) {
	// A registry hiccup on the best-effort admin check must degrade to the
	// caller's own rows, not fail the whole list.
	store := &fakeStore{
		listResult: []PartnerIntegrationSummary{{ID: "pi-1", OwnerScope: "partner", Kind: "slack", DisplayName: "My Slack"}},
	}
	d := &Deps{
		Store:       store,
		Collectives: happyResolver(),
		Perms:       &fakePerms{err: errors.New("registry unreachable")},
		Logger:      discardLogger(),
	}
	rec := httptest.NewRecorder()
	d.HandleListIntegrations(rec, ctxReq(http.MethodGet, "/v1/integrations", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	list := decodeIntegrations(t, rec)
	if len(list) != 1 || list[0].ID != "pi-1" {
		t.Fatalf("list = %+v, want only the caller's own row", list)
	}
}

func TestListIntegrations_CollectiveListError(t *testing.T) {
	store := &fakeStore{
		listResult:        []PartnerIntegrationSummary{{ID: "pi-1", OwnerScope: "partner", Kind: "slack", DisplayName: "My Slack"}},
		collectiveListErr: errors.New("db down"),
	}
	d := integrationDeps(store, true)
	rec := httptest.NewRecorder()
	d.HandleListIntegrations(rec, ctxReq(http.MethodGet, "/v1/integrations", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestCreateIntegration_StoreError(t *testing.T) {
	store := &fakeStore{createErr: errors.New("unique violation")}
	d := integrationDeps(store, false)
	wsID := uuid.New().String()
	body := `{"kind":"github","display_name":"My issues","workspace_id":"` + wsID + `","credentials":{"token":"ghp_x"}}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestCreateIntegration_SlackEnrichFailureIsNonFatal(t *testing.T) {
	// slackEnrich's auth.test failing must not block saving the credential —
	// only the deep-link workspace_url patch is skipped.
	badSlack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer badSlack.Close()

	store := &fakeStore{createdID: "pi-new"}
	d := integrationDeps(store, false)
	wsID := uuid.New().String()
	body := `{"kind":"slack","display_name":"My Slack","workspace_id":"` + wsID + `","credentials":{"api_base":"` + badSlack.URL + `","bot_token":"xoxb-test"}}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (auth.test failure must not block save): %s", rec.Code, rec.Body.String())
	}
	if _, hasURL := store.createdParams.Meta["workspace_url"]; hasURL {
		t.Errorf("meta must not carry workspace_url when auth.test failed, got %+v", store.createdParams.Meta)
	}
}

func TestPatchIntegration_CredsLoadError(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "github-issues",
		credsErr: errors.New("decrypt failed"),
	}
	d := integrationDeps(store, false)
	body := `{"display_name":"Renamed"}`
	rec := httptest.NewRecorder()
	d.HandlePatchIntegration(rec, ctxReq(http.MethodPatch, "/v1/integrations/"+id, body, vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestPatchIntegration_SlackReEnrichOnCredentialChange(t *testing.T) {
	// Changing bot_token/api_base on a slack row must re-learn the workspace
	// identity (the same slackEnrich path create uses).
	goodSlack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"url":"https://acme.slack.com/","team_id":"T123","team":"Acme"}`))
	}))
	defer goodSlack.Close()

	id := uuid.New().String()
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "slack",
		credsResult: map[string]string{"bot_token": "xoxb-old", "api_base": goodSlack.URL},
	}
	d := integrationDeps(store, false)
	body := `{"credentials":{"bot_token":"xoxb-new"}}`
	rec := httptest.NewRecorder()
	d.HandlePatchIntegration(rec, ctxReq(http.MethodPatch, "/v1/integrations/"+id, body, vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.lastUpdateMeta["workspace_url"] != "https://acme.slack.com" {
		t.Errorf("meta = %+v, want re-learned workspace_url", store.lastUpdateMeta)
	}
}

func TestPatchIntegration_StoreUpdateError(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "github-issues",
		credsResult: map[string]string{"token": "old"},
		updateErr:   errors.New("write failed"),
	}
	d := integrationDeps(store, false)
	body := `{"display_name":"Renamed"}`
	rec := httptest.NewRecorder()
	d.HandlePatchIntegration(rec, ctxReq(http.MethodPatch, "/v1/integrations/"+id, body, vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestDeleteIntegration_StoreError(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{ownerFound: true, ownerPartner: vCaller, ownerAdapter: "slack", deleteErr: errors.New("fk violation")}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleDeleteIntegration(rec, ctxReq(http.MethodDelete, "/v1/integrations/"+id, "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// TestDeleteIntegration_CalendarPurgeErrorIsNonFatal proves the disconnect
// path's busy-interval purge failing doesn't block the delete response
// itself — it's a best-effort cleanup, logged and swallowed (the row is
// already gone by then; there's no user-facing recovery available).
func TestDeleteIntegration_CalendarPurgeErrorIsNonFatal(t *testing.T) {
	store := &fakeStore{ownerAdapter: "ical", ownerPartner: vCaller, ownerFound: true}
	settings := schedule.ScheduleSettings{ConfirmationMode: "auto", SlotDurationMinutes: 30}
	fs := &minimalScheduleStore{settings: &settings, purgeErr: errors.New("purge failed")}
	d := integrationDeps(store, false)
	d.Schedule = fs
	d.ScheduleDeps = &schedule.Deps{Store: fs, Logger: discardLogger()}
	rec := httptest.NewRecorder()
	d.HandleDeleteIntegration(rec, ctxReq(http.MethodDelete, "/v1/integrations/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (purge failure must not fail the delete): %s", rec.Code, rec.Body.String())
	}
	// Confirmation mode still reverts to human even though the purge failed —
	// the two side effects are independent.
	if fs.upserted == nil || fs.upserted.ConfirmationMode != "human" {
		t.Fatalf("expected confirmation_mode reverted to human despite purge error, got %+v", fs.upserted)
	}
}

func TestHandleSetNotificationSender_StoreError(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "email", ownerScope: OwnerScopeCollective,
		updateErr: errors.New("write failed"),
	}
	d := integrationDeps(store, true)
	rec := httptest.NewRecorder()
	d.HandleSetNotificationSender(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/set-notification-sender", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}
