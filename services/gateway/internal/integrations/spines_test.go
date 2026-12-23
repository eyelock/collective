package integrations

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/google/uuid"
)

// vWorkspaceID is a fixed valid UUID for tests that need a workspace_id but
// don't care which one — mirrors the ad hoc uuid.New() used elsewhere in
// this package's create-integration tests.
var vWorkspaceID = uuid.New().String()

// ---- validateEnabledSpines ------------------------------------------------------

func TestValidateEnabledSpines_GitHubAllowsAnySubset(t *testing.T) {
	got, err := validateEnabledSpines("github", []string{spineTasks, spineDiscuss})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{spineDiscuss, spineTasks} // sorted
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestValidateEnabledSpines_DedupesRequestedSpines(t *testing.T) {
	got, err := validateEnabledSpines("github", []string{spineStore, spineStore, spineStore})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(got, []string{spineStore}) {
		t.Errorf("got %v, want [store]", got)
	}
}

func TestValidateEnabledSpines_RejectsSpineOutsideKindCeiling(t *testing.T) {
	// A Slack credential can never back Tasks — Slack has no issue tracker.
	if _, err := validateEnabledSpines("slack", []string{spineTasks}); err == nil {
		t.Fatal("want error, got nil")
	}
}

func TestValidateEnabledSpines_RejectsUnknownSpineName(t *testing.T) {
	if _, err := validateEnabledSpines("github", []string{"tickets"}); err == nil {
		t.Fatal("want error for legacy 'tickets' name, got nil")
	}
}

func TestValidateEnabledSpines_RejectsUnknownKind(t *testing.T) {
	if _, err := validateEnabledSpines("bitbucket", []string{spineStore}); err == nil {
		t.Fatal("want error for unknown kind, got nil")
	}
}

func TestValidateEnabledSpines_EmptySetIsValid(t *testing.T) {
	// email/anthropic/openai are never spine-backing — an explicit empty set
	// is the correct answer, not an error.
	got, err := validateEnabledSpines("email", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("got %v, want empty", got)
	}
}

// ---- wired through the create/patch handlers ------------------------------------

func TestCreateIntegration_EnabledSpinesEmptyWhenOmitted(t *testing.T) {
	// No default derivation anymore (that lived on adapter_type, retired in
	// ADR-0180 S5) — an omitted enabled_spines is simply an empty capability
	// set, not an error and not an inferred one.
	store := &fakeStore{createdID: "pi-new"}
	d := integrationDeps(store, false)
	body := `{"kind":"github","display_name":"My issues","workspace_id":"` + vWorkspaceID + `","credentials":{"token":"ghp_x"}}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.createdParams.Kind != "github" {
		t.Errorf("kind = %q, want github", store.createdParams.Kind)
	}
	if len(store.createdParams.EnabledSpines) != 0 {
		t.Errorf("enabled_spines = %v, want empty", store.createdParams.EnabledSpines)
	}
}

func TestCreateIntegration_EnabledSpinesNarrowedExplicitly(t *testing.T) {
	// A fine-grained GitHub token that only carries Discuss+Store grants.
	store := &fakeStore{createdID: "pi-new"}
	d := integrationDeps(store, false)
	body := `{"kind":"github","display_name":"My repo","workspace_id":"` + vWorkspaceID + `","credentials":{"token":"ghp_x"},"enabled_spines":["store","discuss"]}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	want := []string{spineDiscuss, spineStore}
	if !reflect.DeepEqual(store.createdParams.EnabledSpines, want) {
		t.Errorf("enabled_spines = %v, want %v", store.createdParams.EnabledSpines, want)
	}
}

func TestCreateIntegration_EnabledSpinesOutsideKindCeilingRejected(t *testing.T) {
	store := &fakeStore{createdID: "pi-new"}
	d := integrationDeps(store, false)
	body := `{"kind":"s3","display_name":"Archive","workspace_id":"` + vWorkspaceID + `","credentials":{},"enabled_spines":["discuss"]}`
	rec := httptest.NewRecorder()
	d.HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", body, vCaller, vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestPatchIntegration_NarrowsEnabledSpines(t *testing.T) {
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "github-issues",
		credsResult: map[string]string{"token": "ghp_x"},
	}
	d := integrationDeps(store, false)
	body := `{"enabled_spines":["tasks"]}`
	rec := httptest.NewRecorder()
	id := uuid.New().String()
	d.HandlePatchIntegration(rec, ctxReq(http.MethodPatch, "/v1/integrations/"+id, body, vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !reflect.DeepEqual(store.lastUpdateSpines, []string{spineTasks}) {
		t.Errorf("lastUpdateSpines = %v, want [tasks]", store.lastUpdateSpines)
	}
}

func TestPatchIntegration_EnabledSpinesOutsideKindCeilingRejected(t *testing.T) {
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "slack",
		credsResult: map[string]string{"bot_token": "xoxb-x"},
	}
	d := integrationDeps(store, false)
	body := `{"enabled_spines":["tasks"]}`
	rec := httptest.NewRecorder()
	id := uuid.New().String()
	d.HandlePatchIntegration(rec, ctxReq(http.MethodPatch, "/v1/integrations/"+id, body, vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestPatchIntegration_OmittedEnabledSpinesLeavesCapabilityUntouched(t *testing.T) {
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "slack",
		credsResult: map[string]string{"bot_token": "xoxb-x"},
	}
	d := integrationDeps(store, false)
	body := `{"display_name":"Renamed"}`
	rec := httptest.NewRecorder()
	id := uuid.New().String()
	d.HandlePatchIntegration(rec, ctxReq(http.MethodPatch, "/v1/integrations/"+id, body, vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.lastUpdateSpines != nil {
		t.Errorf("lastUpdateSpines = %v, want nil (untouched)", store.lastUpdateSpines)
	}
}

// ---- AdapterTypeForSpine ---------------------------------------------------------

func TestAdapterTypeForSpine_GitHubPicksTheRightVariantPerSpine(t *testing.T) {
	cases := map[string]string{
		spineDiscuss: "github-discussions",
		spineTasks:   "github-issues",
		spineStore:   "github-repo",
	}
	for spine, want := range cases {
		got, ok := AdapterTypeForSpine("github", spine)
		if !ok || got != want {
			t.Errorf("AdapterTypeForSpine(github, %q) = (%q, %v), want (%q, true)", spine, got, ok, want)
		}
	}
}

func TestAdapterTypeForSpine_UnknownPairingIsNotOK(t *testing.T) {
	if _, ok := AdapterTypeForSpine("slack", spineTasks); ok {
		t.Fatal("slack has no tasks adapter — want ok=false")
	}
	if _, ok := AdapterTypeForSpine("bitbucket", spineStore); ok {
		t.Fatal("unknown kind — want ok=false")
	}
}

// ---- POST /v1/integrations/{id}/validate -----------------------------------------

func decodeValidateResults(t *testing.T, rec *httptest.ResponseRecorder) []spineValidationResult {
	t.Helper()
	var out struct {
		Results []spineValidationResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad body: %v: %s", err, rec.Body.String())
	}
	return out.Results
}

func TestValidateIntegration_ProbesEachEnabledSpineIndependently(t *testing.T) {
	// A GitHub credential enabled for Discuss+Tasks gets two independent
	// verdicts, one per spine, each via the adapter that spine actually uses.
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"full_name":"eyelock/repo","name":"repo"}]`))
	}))
	defer gh.Close()

	id := uuid.New().String()
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "github-issues",
		ownerKind: "github", ownerEnabledSpines: []string{spineDiscuss, spineTasks},
		credsResult: map[string]string{"token": "ghp_x", "org": "eyelock", "api_base": gh.URL},
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleValidateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/validate", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	results := decodeValidateResults(t, rec)
	if len(results) != 2 {
		t.Fatalf("results = %+v, want 2 (one per enabled spine)", results)
	}
	spines := map[string]string{}
	for _, r := range results {
		spines[r.Spine] = r.Status
	}
	if spines[spineDiscuss] != "ok" || spines[spineTasks] != "ok" {
		t.Errorf("spines = %+v, want both ok", spines)
	}
}

func TestValidateIntegration_SpineQueryNarrowsToOne(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	}))
	defer gh.Close()

	id := uuid.New().String()
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "github-issues",
		ownerKind: "github", ownerEnabledSpines: []string{spineDiscuss, spineTasks},
		credsResult: map[string]string{"token": "ghp_x", "org": "eyelock", "api_base": gh.URL},
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleValidateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/validate?spine=tasks", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	results := decodeValidateResults(t, rec)
	if len(results) != 1 || results[0].Spine != spineTasks {
		t.Fatalf("results = %+v, want exactly [tasks]", results)
	}
}

func TestValidateIntegration_SpineNotEnabledIsRejected(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "github-issues",
		ownerKind: "github", ownerEnabledSpines: []string{spineDiscuss},
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleValidateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/validate?spine=store", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestValidateIntegration_UnknownSpineQueryIsRejected(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{ownerFound: true, ownerPartner: vCaller, ownerAdapter: "slack"}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleValidateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/validate?spine=tickets", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestValidateIntegration_NoEnabledSpinesReturnsEmptyResults(t *testing.T) {
	// email/anthropic/openai never back a spine — an empty result set is the
	// correct answer, not an error.
	id := uuid.New().String()
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "email",
		ownerKind: "email", ownerEnabledSpines: []string{},
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleValidateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/validate", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if results := decodeValidateResults(t, rec); len(results) != 0 {
		t.Errorf("results = %+v, want empty", results)
	}
}

func TestValidateIntegration_ForeignPartnerRowIs404(t *testing.T) {
	id := uuid.New().String()
	store := &fakeStore{ownerFound: true, ownerPartner: "someone-else", ownerAdapter: "slack"}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleValidateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/validate", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestValidateIntegration_EachSpineProbesThroughItsOwnAdapter(t *testing.T) {
	// Discuss and Store dispatch through different adapter_types for the same
	// GitHub kind (github-discussions vs github-repo) — Discuss's probe never
	// surfaces a container_count (categories are picked per-repo later), Store's
	// does. Both must appear, each shaped like its own adapter's usual verdict.
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"full_name":"eyelock/repo","name":"repo"}]`))
	}))
	defer gh.Close()

	id := uuid.New().String()
	store := &fakeStore{
		ownerFound: true, ownerPartner: vCaller, ownerAdapter: "github-issues",
		ownerKind: "github", ownerEnabledSpines: []string{spineDiscuss, spineStore},
		credsResult: map[string]string{"token": "ghp_x", "org": "eyelock", "api_base": gh.URL},
	}
	d := integrationDeps(store, false)
	rec := httptest.NewRecorder()
	d.HandleValidateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/"+id+"/validate", "", vCaller, vSlug, map[string]string{"id": id}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	results := decodeValidateResults(t, rec)
	if len(results) != 2 {
		t.Fatalf("results = %+v, want 2", results)
	}
	byspine := map[string]spineValidationResult{}
	for _, r := range results {
		byspine[r.Spine] = r
	}
	if byspine[spineDiscuss].ContainerCount != nil {
		t.Errorf("discuss result = %+v, want no container_count (categories are picked per-repo)", byspine[spineDiscuss])
	}
	if byspine[spineStore].ContainerCount == nil || *byspine[spineStore].ContainerCount != 1 {
		t.Errorf("store result = %+v, want container_count=1", byspine[spineStore])
	}
}
