package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const kindsJSON = `{"kinds":[
	{"kind":"slack","label":"Slack","spines":["discuss"]},
	{"kind":"github","label":"GitHub","spines":["discuss","tasks","store"]},
	{"kind":"jira","label":"Jira","spines":["tasks"]},
	{"kind":"s3","label":"S3","spines":["store"]},
	{"kind":"email","label":"Email (SMTP)","spines":[]},
	{"kind":"ical","label":"iCal feed","spines":["schedule"]},
	{"kind":"caldav","label":"CalDAV","spines":["schedule"]},
	{"kind":"anthropic","label":"Anthropic (BYOK)","spines":[]},
	{"kind":"openai","label":"OpenAI (BYOK)","spines":[]}
]}`

// ---- GET /workspace/spines ------------------------------------------------------

func TestSpinesWorkspace_RendersCredentialsWithCapabilityChips(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"ws-1"}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[
		{"id":"int-1","owner_scope":"partner","kind":"github","enabled_spines":["discuss","store"],"display_name":"Acme GitHub"}
	]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, kindsJSON)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleSpinesWorkspace(rec, ctxReq(http.MethodGet, "/workspace/spines", "", map[string]string{"slug": "alice"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Acme GitHub", "Discuss", "Store", "Tasks — off", "🔑 Credentials", "💬 Discuss", "☑ Tasks", "🗃 Store", "📅 Schedule"} {
		if !strings.Contains(body, want) {
			t.Errorf("spines page missing %q", want)
		}
	}
}

func TestSpinesWorkspace_EmptyCredentialsShowsAddForm(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"ws-1"}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, kindsJSON)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleSpinesWorkspace(rec, ctxReq(http.MethodGet, "/workspace/spines", "", map[string]string{"slug": "alice"}))
	body := rec.Body.String()
	if !strings.Contains(body, "Add a credential") {
		t.Errorf("expected add-credential form, got:\n%s", body)
	}
	if !strings.Contains(body, "No credentials yet") {
		t.Errorf("expected empty-state copy")
	}
}

func TestSpinesWorkspace_StoreTabListsExistingStoresReadOnly(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"ws-1"}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK,
		`{"stores":[{"store_id":"s1","name":"Renovation plans","backend":"native","item_count":3}]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, kindsJSON)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleSpinesWorkspace(rec, ctxReq(http.MethodGet, "/workspace/spines", "", map[string]string{"slug": "alice"}))
	body := rec.Body.String()
	if !strings.Contains(body, "Renovation plans") {
		t.Errorf("Store tab should list existing stores read-only, got:\n%s", body)
	}
}

// ---- GET /workspace/stores redirect ---------------------------------------------

func TestSpinesStoresRedirect_PointsAtStoreTab(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.handleSpinesStoresRedirect(rec, ctxReq(http.MethodGet, "/workspace/stores", "", nil))
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("code=%d, want 301", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/workspace/spines#store" {
		t.Errorf("Location = %q, want /workspace/spines#store", loc)
	}
}

// ---- credential create/edit/delete -----------------------------------------------

func TestCredentialCreatePartner_PostsToGatewayWithEnabledSpines(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodPost, "/v1/integrations", http.StatusCreated, `{"status":"ok","id":"int-9"}`)
	s := newTestServer(t, nil, gw, nil)

	rec := httptest.NewRecorder()
	form := "kind=github&display_name=Acme+GitHub&workspace_id=ws-1&token=ghp_x&org=acme&enabled_spines=discuss&enabled_spines=store"
	s.handleCredentialCreatePartner(rec, ctxReq(http.MethodPost, "/workspace/spines/credentials", form, nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d, want 303: %s", rec.Code, rec.Body.String())
	}
	c := gw.lastTo(http.MethodPost, "/v1/integrations")
	if c == nil {
		t.Fatal("expected POST to gateway /v1/integrations")
	}
	for _, want := range []string{`"kind":"github"`, `"enabled_spines":["discuss","store"]`, `"workspace_id":"ws-1"`} {
		if !strings.Contains(string(c.body), want) {
			t.Errorf("create body missing %q: %s", want, c.body)
		}
	}
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "/workspace/spines") {
		t.Errorf("should redirect back to the Spines page, got %q", loc)
	}
}

func TestCredentialCreateAdmin_SetsCollectiveOwnerScope(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodPost, "/v1/integrations", http.StatusCreated, `{"status":"ok","id":"int-9"}`)
	s := newTestServer(t, nil, gw, nil)

	rec := httptest.NewRecorder()
	form := "kind=slack&adapter_type=slack&display_name=Acme+Slack&bot_token=xoxb-x&signing_secret=sec&enabled_spines=discuss"
	s.handleCredentialCreateAdmin(rec, ctxReq(http.MethodPost, "/admin/spines/credentials", form, nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d, want 303: %s", rec.Code, rec.Body.String())
	}
	c := gw.lastTo(http.MethodPost, "/v1/integrations")
	if c == nil || !strings.Contains(string(c.body), `"owner_scope":"collective"`) {
		t.Errorf("admin create must set owner_scope=collective, got: %v", c)
	}
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "tab=credentials") {
		t.Errorf("should redirect to /admin?...&tab=credentials so tabs-hash.js reopens the group, got %q", loc)
	}
}

func TestCredentialCreateAdmin_ForbiddenRedirectsWithReason(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodPost, "/v1/integrations", http.StatusForbidden, `{"status":"denied"}`)
	s := newTestServer(t, nil, gw, nil)

	rec := httptest.NewRecorder()
	s.handleCredentialCreateAdmin(rec, ctxReq(http.MethodPost, "/admin/spines/credentials",
		"kind=slack&adapter_type=slack&display_name=x&enabled_spines=discuss", nil))
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "err=credential_forbidden") {
		t.Errorf("Location = %q, want err=credential_forbidden", loc)
	}
}

func TestCredentialEditPartner_ForwardsEnabledSpinesToPatch(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodPatch, "/v1/integrations/int-1", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)

	rec := httptest.NewRecorder()
	form := "display_name=Renamed&enabled_spines=tasks"
	s.handleCredentialEditPartner(rec, ctxReq(http.MethodPost, "/workspace/spines/credentials/int-1/edit", form, map[string]string{"id": "int-1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d, want 303", rec.Code)
	}
	c := gw.lastTo(http.MethodPatch, "/v1/integrations/int-1")
	if c == nil || !strings.Contains(string(c.body), `"enabled_spines":["tasks"]`) {
		t.Errorf("edit should PATCH enabled_spines through, got: %v", c)
	}
}

func TestCredentialDeletePartner_DeletesAndRedirects(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodDelete, "/v1/integrations/int-1", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)

	rec := httptest.NewRecorder()
	s.handleCredentialDeletePartner(rec, ctxReq(http.MethodPost, "/workspace/spines/credentials/int-1/delete", "", map[string]string{"id": "int-1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d, want 303", rec.Code)
	}
	if gw.lastTo(http.MethodDelete, "/v1/integrations/int-1") == nil {
		t.Errorf("expected DELETE to gateway")
	}
}

// ---- validate --------------------------------------------------------------------

func TestCredentialValidate_RendersPerSpineVerdicts(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodPost, "/v1/integrations/int-1/validate", http.StatusOK,
		`{"results":[{"spine":"discuss","status":"ok","detail":"discussions enabled"},{"spine":"tasks","status":"error","detail":"token lacks issues scope"}]}`)
	s := newTestServer(t, nil, gw, nil)

	rec := httptest.NewRecorder()
	s.handleCredentialValidate(rec, ctxReq(http.MethodPost, "/workspace/spines/credentials/int-1/validate", "", map[string]string{"id": "int-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"col-test-ok", "Discuss", "discussions enabled", "col-test-fail", "Tasks", "token lacks issues scope"} {
		if !strings.Contains(body, want) {
			t.Errorf("validate result missing %q, got:\n%s", want, body)
		}
	}
}

func TestCredentialValidate_EmptyResultsExplainsNoEnabledSpines(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodPost, "/v1/integrations/int-1/validate", http.StatusOK, `{"results":[]}`)
	s := newTestServer(t, nil, gw, nil)

	rec := httptest.NewRecorder()
	s.handleCredentialValidate(rec, ctxReq(http.MethodPost, "/workspace/spines/credentials/int-1/validate", "", map[string]string{"id": "int-1"}))
	if !strings.Contains(rec.Body.String(), "enabled for any spine") {
		t.Errorf("expected explanatory message, got: %s", rec.Body.String())
	}
}

func TestCredentialValidate_NotFoundIsReadable(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodPost, "/v1/integrations/int-1/validate", http.StatusNotFound, `{"status":"denied"}`)
	s := newTestServer(t, nil, gw, nil)

	rec := httptest.NewRecorder()
	s.handleCredentialValidate(rec, ctxReq(http.MethodPost, "/workspace/spines/credentials/int-1/validate", "", map[string]string{"id": "int-1"}))
	if !strings.Contains(rec.Body.String(), "not found") {
		t.Errorf("expected not-found copy, got: %s", rec.Body.String())
	}
}

// ---- admin console renders the Spines group --------------------------------------

func TestAdminSpinesGroup_RendersCredentialsAndKindOptions(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/admin/members", http.StatusOK, `{"members":[]}`).
		on(http.MethodGet, "/v1/admin/channels", http.StatusOK, `{"routes":[]}`).
		on(http.MethodGet, "/v1/admin/audit", http.StatusOK, `{"changes":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[
		{"id":"int-1","owner_scope":"collective","kind":"slack","enabled_spines":["discuss"],"display_name":"Collective Slack"}
	]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, kindsJSON)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Collective Slack", "Collective credentials", "admin-group-spines", "🔑 Credentials"} {
		if !strings.Contains(body, want) {
			t.Errorf("admin page missing %q", want)
		}
	}
}

// ---- notification sender designation (ADR-0102 §6, moved off the legacy tab) -----

func TestCredentialSetNotificationSender_OK(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/integrations/ci-1/set-notification-sender", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleCredentialSetNotificationSender(rec, ctxReq(http.MethodPost, "/admin/spines/credentials/ci-1/set-notification-sender", "", map[string]string{"id": "ci-1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "ok=credential_sender_set") || !strings.Contains(loc, "tab=credentials") {
		t.Errorf("Location = %q; want ok=credential_sender_set&tab=credentials", loc)
	}
}

func TestCredentialSetNotificationSender_Forbidden(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/integrations/ci-1/set-notification-sender", http.StatusForbidden, `{}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleCredentialSetNotificationSender(rec, ctxReq(http.MethodPost, "/admin/spines/credentials/ci-1/set-notification-sender", "", map[string]string{"id": "ci-1"}))
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "err=credential_forbidden") {
		t.Errorf("Location = %q; want err=credential_forbidden", loc)
	}
}

// ---- filterBySpine / integrationOptionsForSpine (ADR-0180 S4) --------------------

func TestFilterBySpine(t *testing.T) {
	rows := []map[string]any{
		{"id": "a", "enabled_spines": []any{"discuss", "store"}},
		{"id": "b", "enabled_spines": []any{"tasks"}},
		{"id": "c", "enabled_spines": []any{}},
	}
	got := filterBySpine(rows, "discuss")
	if len(got) != 1 || got[0]["id"] != "a" {
		t.Errorf("filterBySpine(discuss) = %v, want only row a", got)
	}
	if got := filterBySpine(rows, "store"); len(got) != 1 || got[0]["id"] != "a" {
		t.Errorf("filterBySpine(store) = %v, want only row a", got)
	}
	if got := filterBySpine(rows, "schedule"); len(got) != 0 {
		t.Errorf("filterBySpine(schedule) = %v, want empty", got)
	}
}

func TestIntegrationOptionsForSpine_StrictlyFiltersKindAndSpine(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[
		{"id":"gh-1","owner_scope":"partner","kind":"github","display_name":"Acme GitHub","enabled_spines":["discuss","store"]},
		{"id":"gh-2","owner_scope":"partner","kind":"github","display_name":"Tasks-only GitHub","enabled_spines":["tasks"]},
		{"id":"s3-1","owner_scope":"partner","kind":"s3","display_name":"My Bucket","enabled_spines":["store"]},
		{"id":"gh-3","owner_scope":"collective","kind":"github","display_name":"Collective GitHub","enabled_spines":["discuss","tasks","store"]}
	]}`)
	s := newTestServer(t, nil, gw, nil)

	got := s.integrationOptionsForSpine(context.Background(), testSession(), "github", "store")
	if len(got) != 1 || got[0].Value != "gh-1" {
		t.Errorf("got %+v, want only gh-1 (github kind, store enabled, partner-owned)", got)
	}
}

// ---- Discuss/Tasks/Schedule tabs (ADR-0180 S4) -----------------------------------

func TestSpinesWorkspace_DiscussTabListsMatchingCredentialsWithBindLink(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"ws-1"}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[
		{"id":"int-1","owner_scope":"partner","kind":"slack","display_name":"Acme Slack","enabled_spines":["discuss"]},
		{"id":"int-2","owner_scope":"partner","kind":"jira","display_name":"Acme Jira","enabled_spines":["tasks"]}
	]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, kindsJSON)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleSpinesWorkspace(rec, ctxReq(http.MethodGet, "/workspace/spines", "", map[string]string{"slug": "alice"}))
	body := rec.Body.String()
	if !strings.Contains(body, "Acme Slack") {
		t.Errorf("Discuss tab should list the slack credential, got:\n%s", body)
	}
	if strings.Contains(body, `<td><strong>Acme Jira</strong></td><td><span class="col-pill">jira`) {
		t.Errorf("Discuss tab must not list the jira credential (tasks-only)")
	}
	if !strings.Contains(body, `href="/forums"`) {
		t.Errorf("Discuss tab should link to Forums to actually bind a channel")
	}
}

func TestSpinesWorkspace_TasksTabEmptyStateWhenNoMatchingCredential(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"ws-1"}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[
		{"id":"int-1","owner_scope":"partner","kind":"slack","display_name":"Acme Slack","enabled_spines":["discuss"]}
	]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, kindsJSON)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleSpinesWorkspace(rec, ctxReq(http.MethodGet, "/workspace/spines", "", map[string]string{"slug": "alice"}))
	body := rec.Body.String()
	if !strings.Contains(body, "No credentials can back Tasks yet") {
		t.Errorf("expected Tasks empty-state copy, got:\n%s", body)
	}
}

func TestSpinesWorkspace_ScheduleTabHasNoBindLink(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"ws-1"}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[
		{"id":"int-1","owner_scope":"partner","kind":"ical","display_name":"My Calendar","enabled_spines":["schedule"]}
	]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, kindsJSON)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleSpinesWorkspace(rec, ctxReq(http.MethodGet, "/workspace/spines", "", map[string]string{"slug": "alice"}))
	body := rec.Body.String()
	if !strings.Contains(body, "My Calendar") {
		t.Errorf("Schedule tab should list the ical credential, got:\n%s", body)
	}
	if !strings.Contains(body, "no separate binding step") {
		t.Errorf("Schedule tab should explain the credential IS the connection, got:\n%s", body)
	}
}

func TestSpinesWorkspace_StoreTabRendersCreateFormWithStrictlyFilteredPickers(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"ws-1"}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[
		{"id":"gh-store","owner_scope":"partner","kind":"github","display_name":"Store GitHub","enabled_spines":["store"]},
		{"id":"gh-discuss-only","owner_scope":"partner","kind":"github","display_name":"Discuss-only GitHub","enabled_spines":["discuss"]}
	]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, kindsJSON)
	gw.on(http.MethodGet, "/v1/integrations/gh-store/containers", http.StatusOK, `{"containers":[]}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleSpinesWorkspace(rec, ctxReq(http.MethodGet, "/workspace/spines", "", map[string]string{"slug": "alice"}))
	body := rec.Body.String()
	if !strings.Contains(body, `<option value="gh-store">Store GitHub</option>`) {
		t.Errorf("Store tab picker should include the store-enabled GitHub credential, got:\n%s", body)
	}
	if strings.Contains(body, `<option value="gh-discuss-only">`) {
		t.Errorf("Store tab picker must not include a GitHub credential without Store enabled, got:\n%s", body)
	}
	if !strings.Contains(body, `action="/workspace/stores"`) {
		t.Errorf("Store create form should post to the existing /workspace/stores backend")
	}
}

// ---- admin Spines group: Discuss/Tasks/Schedule/Store (ADR-0180 S4) --------------

func TestAdminSpinesGroup_DiscussTabListsCollectiveCredentials(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/admin/members", http.StatusOK, `{"members":[]}`).
		on(http.MethodGet, "/v1/admin/channels", http.StatusOK, `{"routes":[]}`).
		on(http.MethodGet, "/v1/admin/audit", http.StatusOK, `{"changes":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[
		{"id":"int-1","owner_scope":"collective","kind":"slack","display_name":"Collective Slack","enabled_spines":["discuss"]}
	]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, kindsJSON)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "Collective Slack") {
		t.Errorf("admin Discuss tab should list the collective slack credential, got:\n%s", body)
	}
}

func TestAdminSpinesGroup_StoreTabExplainsPersonalOwnershipNoForm(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/admin/members", http.StatusOK, `{"members":[]}`).
		on(http.MethodGet, "/v1/admin/channels", http.StatusOK, `{"routes":[]}`).
		on(http.MethodGet, "/v1/admin/audit", http.StatusOK, `{"changes":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, kindsJSON)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "no collective-owned store") {
		t.Errorf("admin Store tab should explain stores are always personal, got:\n%s", body)
	}
	if strings.Contains(body, `action="/admin/spines/store"`) {
		t.Errorf("admin Store tab must not offer a create form")
	}
}

func TestSpinesWorkspace_JIRAFormHasWebhookSecretOnCreateAndEdit(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"ws-1"}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[
		{"id":"j-1","owner_scope":"partner","kind":"jira","enabled_spines":["tasks"],"display_name":"Acme Jira","creds_present":["webhook_secret"]}
	]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, `{"kinds":[{"kind":"jira","label":"Jira","spines":["tasks"]}]}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleSpinesWorkspace(rec, ctxReq(http.MethodGet, "/workspace/spines", "", map[string]string{"slug": "alice"}))
	body := rec.Body.String()
	if got := strings.Count(body, `name="webhook_secret"`); got != 2 {
		t.Errorf("webhook_secret inputs = %d, want 2 (create and edit)", got)
	}
	if !strings.Contains(body, "saved · leave blank to keep it") {
		t.Error("edit form does not say a blank webhook secret keeps the saved one")
	}
}

// Only a saved webhook secret can be cleared, so only an edit form says when.
func TestSpinesPage_WebhookSecretSaysAMoveClearsIt(t *testing.T) {
	const note = "Pointing this integration at another server clears the webhook secret"
	for _, kind := range []string{"github", "jira"} {
		t.Run(kind, func(t *testing.T) {
			reg := newFake()
			reg.on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"ws-1"}`)
			reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
			gw := newFake()
			gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[
				{"id":"i-1","owner_scope":"partner","kind":"`+kind+`","enabled_spines":["tasks"],"display_name":"Acme","creds_present":["webhook_secret"]}
			]}`)
			gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, `{"kinds":[{"kind":"`+kind+`","label":"Acme","spines":["tasks"]}]}`)
			s := newTestServer(t, reg, gw, nil)

			rec := httptest.NewRecorder()
			s.handleSpinesWorkspace(rec, ctxReq(http.MethodGet, "/workspace/spines", "", map[string]string{"slug": "alice"}))
			if got := strings.Count(rec.Body.String(), note); got != 1 {
				t.Errorf("forms saying a move clears the secret = %d, want 1 (the edit form)", got)
			}
		})
	}
}

func TestCredentialEditPartner_BlankWebhookSecretIsNotSent(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodPatch, "/v1/integrations/j-1", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)

	rec := httptest.NewRecorder()
	s.handleCredentialEditPartner(rec, ctxReq(http.MethodPost, "/workspace/spines/credentials/j-1/edit",
		"display_name=Renamed&webhook_secret=", map[string]string{"id": "j-1"}))
	c := gw.lastTo(http.MethodPatch, "/v1/integrations/j-1")
	if c == nil || strings.Contains(string(c.body), "webhook_secret") {
		t.Errorf("blank secret must be left out of the PATCH, got: %v", c)
	}
}
