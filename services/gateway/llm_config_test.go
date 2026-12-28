package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/eyelock/collective/services/gateway/internal/platformmodeladmin"
)

func llmConfigServer(store llmDispatchStore) *server {
	return &server{
		logger:      discardLogger(),
		collectives: happyResolver(),
		llm:         &LLMClient{Vendor: anthropicVendor, Model: defaultModel},
		llmDispatch: store,
	}
}

func getLLMConfig(s *server) (*httptest.ResponseRecorder, LLMConfigResponse) {
	rec := httptest.NewRecorder()
	s.handleLLMConfig(rec, ctxReq(http.MethodGet, "/v1/llm/config", "", "p-uuid", vSlug, nil))
	var out LLMConfigResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestHandleLLMConfig_ResolvesCollectiveDefault(t *testing.T) {
	rec, out := getLLMConfig(llmConfigServer(fakeLLMDispatchStore{
		defVendor: "openai", defModel: "gpt-5", defFound: true,
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if out.Vendor != "openai" || out.Model != "gpt-5" {
		t.Errorf("got %s/%s, want openai/gpt-5", out.Vendor, out.Model)
	}
	if out.KeySource != keySourcePlatform {
		t.Errorf("key_source = %q, want platform", out.KeySource)
	}
}

func TestHandleLLMConfig_FallsToPlatformDefault(t *testing.T) {
	_, out := getLLMConfig(llmConfigServer(fakeLLMDispatchStore{}))
	if out.Vendor != anthropicVendor || out.Model != defaultModel {
		t.Errorf("got %s/%s, want %s/%s", out.Vendor, out.Model, anthropicVendor, defaultModel)
	}
}

func TestHandleLLMConfig_UsesPlatformDBDefaultOverEnvFloor(t *testing.T) {
	_, out := getLLMConfig(llmConfigServer(fakeLLMDispatchStore{
		platVendor: "openai", platModel: "gpt-5", platFound: true,
	}))
	if out.Vendor != "openai" || out.Model != "gpt-5" {
		t.Errorf("got %s/%s, want openai/gpt-5 (platform DB default)", out.Vendor, out.Model)
	}
}

func TestHandleListLLMModels(t *testing.T) {
	s := llmConfigServer(fakeLLMDispatchStore{models: []LLMModel{
		{Vendor: "anthropic", Model: "claude-haiku-4-5", DisplayName: "Claude Haiku 4.5"},
	}})
	rec := httptest.NewRecorder()
	s.handleListLLMModels(rec, ctxReq(http.MethodGet, "/v1/llm/models", "", "p-uuid", vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var out struct {
		Models []LLMModel `json:"models"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Models) != 1 || out.Models[0].DisplayName != "Claude Haiku 4.5" {
		t.Errorf("models = %+v", out.Models)
	}
}

func setCollectiveDefault(store llmDispatchStore, body string) *httptest.ResponseRecorder {
	s := &server{
		logger:      discardLogger(),
		collectives: happyResolver(),
		llm:         &LLMClient{Vendor: anthropicVendor, Model: defaultModel},
		llmDispatch: store,
		perms:       &fakePerms{allow: true},
	}
	rec := httptest.NewRecorder()
	s.handleSetCollectiveLLMDefault(rec, ctxReq(http.MethodPut, "/v1/llm/collective-default", body, "p-uuid", vSlug, nil))
	return rec
}

func TestHandleSetCollectiveLLMDefault_RejectsUnlistedModel(t *testing.T) {
	store := fakeLLMDispatchStore{models: []LLMModel{{Vendor: "anthropic", Model: "claude-haiku-4-5"}}}
	rec := setCollectiveDefault(store, `{"vendor":"openai","model":"gpt-5"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (model not enabled)", rec.Code)
	}
}

func TestHandleSetCollectiveLLMDefault_AcceptsListedModel(t *testing.T) {
	store := fakeLLMDispatchStore{models: []LLMModel{{Vendor: "anthropic", Model: "claude-haiku-4-5"}}}
	rec := setCollectiveDefault(store, `{"vendor":"anthropic","model":"claude-haiku-4-5"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestHandleSetCollectiveLLMDefault_AllowsClearing(t *testing.T) {
	rec := setCollectiveDefault(fakeLLMDispatchStore{}, `{"vendor":"","model":""}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (clearing the default)", rec.Code)
	}
}

func TestHandleGetCollectiveLLMDefault(t *testing.T) {
	s := llmConfigServer(fakeLLMDispatchStore{defVendor: "anthropic", defModel: "claude-sonnet-4-6", defFound: true})
	rec := httptest.NewRecorder()
	s.handleGetCollectiveLLMDefault(rec, ctxReq(http.MethodGet, "/v1/llm/collective-default", "", "p-uuid", vSlug, nil))
	var out map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusOK || out["vendor"] != "anthropic" || out["model"] != "claude-sonnet-4-6" {
		t.Fatalf("code=%d out=%v", rec.Code, out)
	}
}

// partnerServer wires the minimum the caller-scoped partner-default handlers
// need (no collective resolve, no perms — a partner owns their own default).
func partnerServer(store llmDispatchStore) *server {
	return &server{logger: discardLogger(), llmDispatch: store}
}

func setPartnerDefault(s *server, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.handleSetPartnerLLMDefault(rec, ctxReq(http.MethodPut, "/v1/llm/partner-default", body, "p-uuid", vSlug, nil))
	return rec
}

func TestHandleGetPartnerLLMDefault(t *testing.T) {
	s := partnerServer(fakeLLMDispatchStore{partVendor: "anthropic", partModel: "claude-opus-4-8", partFound: true})
	rec := httptest.NewRecorder()
	s.handleGetPartnerLLMDefault(rec, ctxReq(http.MethodGet, "/v1/llm/partner-default", "", "p-uuid", vSlug, nil))
	var out map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusOK || out["model"] != "claude-opus-4-8" {
		t.Fatalf("code=%d out=%v", rec.Code, out)
	}
}

func TestHandleSetPartnerLLMDefault(t *testing.T) {
	store := fakeLLMDispatchStore{models: []LLMModel{{Vendor: "anthropic", Model: "claude-haiku-4-5"}}}
	s := partnerServer(store)
	if rec := setPartnerDefault(s, `{"vendor":"anthropic","model":"claude-haiku-4-5"}`); rec.Code != http.StatusOK {
		t.Errorf("listed model: status = %d, want 200", rec.Code)
	}
	if rec := setPartnerDefault(s, `{"vendor":"openai","model":"nope"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("unlisted model: status = %d, want 400", rec.Code)
	}
	if rec := setPartnerDefault(partnerServer(fakeLLMDispatchStore{}), `{"vendor":"","model":""}`); rec.Code != http.StatusOK {
		t.Errorf("clearing: status = %d, want 200", rec.Code)
	}
}

// --- platform default (ADR-0151) --------------------------------------------

func TestHandleGetPlatformLLMDefault(t *testing.T) {
	s := llmConfigServer(fakeLLMDispatchStore{platVendor: "openai", platModel: "gpt-5", platFound: true})
	rec := httptest.NewRecorder()
	s.handleGetPlatformLLMDefault(rec, ctxReq(http.MethodGet, "/v1/llm/platform-default", "", "p-uuid", vSlug, nil))
	var out map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusOK || out["vendor"] != "openai" || out["model"] != "gpt-5" {
		t.Fatalf("code=%d out=%v", rec.Code, out)
	}
}

func TestHandleGetPlatformLLMDefault_EmptyWhenNoneSet(t *testing.T) {
	s := llmConfigServer(fakeLLMDispatchStore{})
	rec := httptest.NewRecorder()
	s.handleGetPlatformLLMDefault(rec, ctxReq(http.MethodGet, "/v1/llm/platform-default", "", "p-uuid", vSlug, nil))
	var out map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusOK || out["vendor"] != "" || out["model"] != "" {
		t.Fatalf("code=%d out=%v", rec.Code, out)
	}
}

func setPlatformDefault(store llmDispatchStore, allow bool, body string) *httptest.ResponseRecorder {
	s := modelActionServer(store, allow)
	rec := httptest.NewRecorder()
	s.handleSetPlatformLLMDefault(rec, ctxReq(http.MethodPut, "/v1/llm/platform-default", body, "p-uuid", vSlug, nil))
	return rec
}

func TestHandleSetPlatformLLMDefault_RequiresPlatformModelAdmin(t *testing.T) {
	rec := setPlatformDefault(fakeLLMDispatchStore{}, false, `{"vendor":"anthropic","model":"claude-haiku-4-5"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestHandleSetPlatformLLMDefault_RejectsUnlistedModel(t *testing.T) {
	store := fakeLLMDispatchStore{models: []LLMModel{{Vendor: "anthropic", Model: "claude-haiku-4-5"}}}
	rec := setPlatformDefault(store, true, `{"vendor":"openai","model":"gpt-5"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (model not enabled)", rec.Code)
	}
}

func TestHandleSetPlatformLLMDefault_AcceptsListedModel(t *testing.T) {
	store := fakeLLMDispatchStore{models: []LLMModel{{Vendor: "anthropic", Model: "claude-haiku-4-5"}}, platSetCalls: map[string]string{}}
	rec := setPlatformDefault(store, true, `{"vendor":"anthropic","model":"claude-haiku-4-5"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	if _, ok := store.platSetCalls["anthropic|claude-haiku-4-5"]; !ok {
		t.Errorf("SetPlatformLLMDefault not recorded, calls=%v", store.platSetCalls)
	}
}

func TestHandleSetPlatformLLMDefault_AllowsClearing(t *testing.T) {
	rec := setPlatformDefault(fakeLLMDispatchStore{}, true, `{"vendor":"","model":""}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (clearing the default)", rec.Code)
	}
}

func TestHandleSetPlatformLLMDefault_StoreError(t *testing.T) {
	store := fakeLLMDispatchStore{models: []LLMModel{{Vendor: "anthropic", Model: "claude-haiku-4-5"}}, platSetErr: errTest}
	rec := setPlatformDefault(store, true, `{"vendor":"anthropic","model":"claude-haiku-4-5"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// --- retirement (ADR-0149) ---------------------------------------------------

// fakePlatformModelAdminStore fakes the ADR-0150 platform-admin gate.
// IsPlatformModelAdmin ignores the account beyond emptiness and just returns
// allow — matching an account is the store's own concern, not the handlers'.
type fakePlatformModelAdminStore struct {
	allow bool
}

func (f fakePlatformModelAdminStore) IsPlatformModelAdmin(_ context.Context, collectiveSlug, partnerID string) (bool, error) {
	if collectiveSlug == "" || partnerID == "" {
		return false, nil
	}
	return f.allow, nil
}
func (f fakePlatformModelAdminStore) ListPlatformModelAdmins(_ context.Context) ([]platformmodeladmin.PlatformModelAdmin, error) {
	return nil, nil
}
func (f fakePlatformModelAdminStore) FindAccount(_ context.Context, _, _ string) (platformmodeladmin.Account, bool, error) {
	return platformmodeladmin.Account{}, false, nil
}
func (f fakePlatformModelAdminStore) GrantPlatformModelAdmin(_ context.Context, _, _, _ string) error {
	return nil
}
func (f fakePlatformModelAdminStore) RevokePlatformModelAdmin(_ context.Context, _, _ string) error {
	return nil
}

func modelActionServer(store llmDispatchStore, allow bool) *server {
	return &server{
		logger:         discardLogger(),
		collectives:    happyResolver(),
		llm:            &LLMClient{Vendor: anthropicVendor, Model: defaultModel},
		llmDispatch:    store,
		perms:          &fakePerms{allow: allow},
		platformAdmins: fakePlatformModelAdminStore{allow: allow},
	}
}

func TestHandleListLLMModels_ExcludesRetiredByDefault(t *testing.T) {
	s := llmConfigServer(fakeLLMDispatchStore{models: []LLMModel{
		{Vendor: "anthropic", Model: "claude-haiku-4-5", DisplayName: "Claude Haiku 4.5"},
		{Vendor: "anthropic", Model: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5", Retired: true},
	}})
	rec := httptest.NewRecorder()
	s.handleListLLMModels(rec, ctxReq(http.MethodGet, "/v1/llm/models", "", "p-uuid", vSlug, nil))
	var out struct {
		Models []LLMModel `json:"models"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Models) != 1 || out.Models[0].Retired {
		t.Fatalf("models = %+v, want only the non-retired one", out.Models)
	}
}

func TestHandleListLLMModels_IncludesRetiredWithAllParam(t *testing.T) {
	s := llmConfigServer(fakeLLMDispatchStore{models: []LLMModel{
		{Vendor: "anthropic", Model: "claude-haiku-4-5", DisplayName: "Claude Haiku 4.5"},
		{Vendor: "anthropic", Model: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5", Retired: true},
	}})
	rec := httptest.NewRecorder()
	s.handleListLLMModels(rec, ctxReq(http.MethodGet, "/v1/llm/models?all=true", "", "p-uuid", vSlug, nil))
	var out struct {
		Models []LLMModel `json:"models"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Models) != 2 {
		t.Fatalf("models = %+v, want both", out.Models)
	}
}

func TestHandleRetireLLMModel_OK(t *testing.T) {
	id := uuid.New()
	retired := map[uuid.UUID]bool{}
	store := fakeLLMDispatchStore{retiredIDs: retired}
	s := modelActionServer(store, true)
	rec := httptest.NewRecorder()
	s.handleRetireLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/retire", "", "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	if !retired[id] {
		t.Errorf("model %s not recorded as retired", id)
	}
}

func TestHandleRetireLLMModel_RequiresPlatformModelAdmin(t *testing.T) {
	id := uuid.New()
	s := modelActionServer(fakeLLMDispatchStore{}, false)
	rec := httptest.NewRecorder()
	s.handleRetireLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/retire", "", "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestHandleUnretireLLMModel_OK_KeepsReplacement(t *testing.T) {
	id := uuid.New()
	retired := map[uuid.UUID]bool{id: true}
	store := fakeLLMDispatchStore{retiredIDs: retired}
	s := modelActionServer(store, true)
	rec := httptest.NewRecorder()
	s.handleUnretireLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/unretire", "", "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	if retired[id] {
		t.Errorf("model %s still recorded as retired", id)
	}
}

func TestHandleSetModelReplacement_OK_Clears(t *testing.T) {
	id := uuid.New()
	replacements := map[uuid.UUID]*uuid.UUID{}
	store := fakeLLMDispatchStore{replacementByID: replacements}
	s := modelActionServer(store, true)
	rec := httptest.NewRecorder()
	s.handleSetModelReplacement(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/replacement", `{"replacement_model_id":""}`, "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	if got, ok := replacements[id]; !ok || got != nil {
		t.Errorf("replacement = %v, want recorded nil", got)
	}
}

func TestHandleSetModelReplacement_RejectsSelfReplacement(t *testing.T) {
	id := uuid.New()
	s := modelActionServer(fakeLLMDispatchStore{}, true)
	rec := httptest.NewRecorder()
	s.handleSetModelReplacement(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/replacement", `{"replacement_model_id":"`+id.String()+`"}`, "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleSetModelReplacement_RejectsUnknownReplacement(t *testing.T) {
	id := uuid.New()
	other := uuid.New()
	s := modelActionServer(fakeLLMDispatchStore{}, true)
	rec := httptest.NewRecorder()
	s.handleSetModelReplacement(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/replacement", `{"replacement_model_id":"`+other.String()+`"}`, "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleSetModelReplacement_RejectsRetiredReplacement(t *testing.T) {
	id := uuid.New()
	other := uuid.New()
	store := fakeLLMDispatchStore{models: []LLMModel{{ID: other, Vendor: "anthropic", Model: "claude-sonnet-4-5", Retired: true}}}
	s := modelActionServer(store, true)
	rec := httptest.NewRecorder()
	s.handleSetModelReplacement(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/replacement", `{"replacement_model_id":"`+other.String()+`"}`, "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleSetModelReplacement_OK_ValidReplacement(t *testing.T) {
	id := uuid.New()
	other := uuid.New()
	replacements := map[uuid.UUID]*uuid.UUID{}
	store := fakeLLMDispatchStore{
		models:          []LLMModel{{ID: other, Vendor: "anthropic", Model: "claude-sonnet-4-6"}},
		replacementByID: replacements,
	}
	s := modelActionServer(store, true)
	rec := httptest.NewRecorder()
	s.handleSetModelReplacement(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/replacement", `{"replacement_model_id":"`+other.String()+`"}`, "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	if got := replacements[id]; got == nil || *got != other {
		t.Errorf("replacement = %v, want %s", got, other)
	}
}

func TestHandleLookupLLMModel_NotFoundDegradesGracefully(t *testing.T) {
	s := llmConfigServer(fakeLLMDispatchStore{})
	rec := httptest.NewRecorder()
	s.handleLookupLLMModel(rec, ctxReq(http.MethodGet, "/v1/llm/models/lookup?vendor=openai&model=nonexistent", "", "p-uuid", vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (graceful miss)", rec.Code)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if found, _ := out["found"].(bool); found {
		t.Errorf("found = %v, want false", out["found"])
	}
}

func TestHandleLookupLLMModel_Found(t *testing.T) {
	store := fakeLLMDispatchStore{models: []LLMModel{
		{Vendor: "anthropic", Model: "claude-haiku-4-5", DisplayName: "Claude Haiku 4.5"},
	}}
	s := llmConfigServer(store)
	rec := httptest.NewRecorder()
	s.handleLookupLLMModel(rec, ctxReq(http.MethodGet, "/v1/llm/models/lookup?vendor=anthropic&model=claude-haiku-4-5", "", "p-uuid", vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if found, _ := out["found"].(bool); !found {
		t.Errorf("found = %v, want true", out["found"])
	}
}

func TestHandleLookupLLMModel_StoreErrorDegradesGracefully(t *testing.T) {
	s := llmConfigServer(fakeLLMDispatchStore{lookupErr: errTest})
	rec := httptest.NewRecorder()
	s.handleLookupLLMModel(rec, ctxReq(http.MethodGet, "/v1/llm/models/lookup?vendor=anthropic&model=claude-haiku-4-5", "", "p-uuid", vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (graceful degrade on store error)", rec.Code)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if found, _ := out["found"].(bool); found {
		t.Errorf("found = %v, want false", out["found"])
	}
}

func TestHandleRetireLLMModel_BadID(t *testing.T) {
	s := modelActionServer(fakeLLMDispatchStore{}, true)
	rec := httptest.NewRecorder()
	s.handleRetireLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models/not-a-uuid/retire", "", "p-uuid", vSlug, map[string]string{"id": "not-a-uuid"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleRetireLLMModel_StoreError(t *testing.T) {
	id := uuid.New()
	s := modelActionServer(fakeLLMDispatchStore{retireErr: errTest}, true)
	rec := httptest.NewRecorder()
	s.handleRetireLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/retire", "", "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestHandleUnretireLLMModel_BadID(t *testing.T) {
	s := modelActionServer(fakeLLMDispatchStore{}, true)
	rec := httptest.NewRecorder()
	s.handleUnretireLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models/not-a-uuid/unretire", "", "p-uuid", vSlug, map[string]string{"id": "not-a-uuid"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleUnretireLLMModel_StoreError(t *testing.T) {
	id := uuid.New()
	s := modelActionServer(fakeLLMDispatchStore{unretireErr: errTest}, true)
	rec := httptest.NewRecorder()
	s.handleUnretireLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/unretire", "", "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestHandleSetModelReplacement_BadID(t *testing.T) {
	s := modelActionServer(fakeLLMDispatchStore{}, true)
	rec := httptest.NewRecorder()
	s.handleSetModelReplacement(rec, ctxReq(http.MethodPost, "/v1/llm/models/not-a-uuid/replacement", `{}`, "p-uuid", vSlug, map[string]string{"id": "not-a-uuid"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleSetModelReplacement_BadJSON(t *testing.T) {
	id := uuid.New()
	s := modelActionServer(fakeLLMDispatchStore{}, true)
	rec := httptest.NewRecorder()
	s.handleSetModelReplacement(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/replacement", `not json`, "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleSetModelReplacement_BadReplacementID(t *testing.T) {
	id := uuid.New()
	s := modelActionServer(fakeLLMDispatchStore{}, true)
	rec := httptest.NewRecorder()
	s.handleSetModelReplacement(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/replacement", `{"replacement_model_id":"not-a-uuid"}`, "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleSetModelReplacement_CatalogueReadError(t *testing.T) {
	id := uuid.New()
	other := uuid.New()
	s := modelActionServer(fakeLLMDispatchStore{listErr: errTest}, true)
	rec := httptest.NewRecorder()
	s.handleSetModelReplacement(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/replacement", `{"replacement_model_id":"`+other.String()+`"}`, "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestHandleSetModelReplacement_StoreError(t *testing.T) {
	id := uuid.New()
	s := modelActionServer(fakeLLMDispatchStore{replacementErr: errTest}, true)
	rec := httptest.NewRecorder()
	s.handleSetModelReplacement(rec, ctxReq(http.MethodPost, "/v1/llm/models/"+id.String()+"/replacement", `{"replacement_model_id":""}`, "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// --- create model ------------------------------------------------------------

const validCreateModelBody = `{"vendor":"anthropic","model":"claude-sonnet-5","display_name":"Claude Sonnet 5","supports_tools":true,"context_window":1000000,"input_per_mtok":2.0,"output_per_mtok":10.0,"cache_write_per_mtok":2.5,"cache_read_per_mtok":0.2}`

func TestHandleCreateLLMModel_OK(t *testing.T) {
	created := map[string]LLMModel{}
	s := modelActionServer(fakeLLMDispatchStore{created: created}, true)
	rec := httptest.NewRecorder()
	s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models", validCreateModelBody, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	m, ok := created["anthropic|claude-sonnet-5"]
	if !ok {
		t.Fatal("model was not recorded as created")
	}
	if m.DisplayName != "Claude Sonnet 5" || m.ContextWindow != 1000000 || m.InputPerMTok != 2.0 {
		t.Errorf("created model = %+v", m)
	}
}

// No rate at all is a model with no price; a rate of 0 is a price.
func TestHandleCreateLLMModel_NoPriceIsNotFree(t *testing.T) {
	for rates, wantPriced := range map[string]bool{
		``: false,
		`,"input_per_mtok":0,"output_per_mtok":0`: true,
	} {
		created := map[string]LLMModel{}
		s := modelActionServer(fakeLLMDispatchStore{created: created}, true)
		rec := httptest.NewRecorder()
		s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models",
			`{"vendor":"openai","model":"llama3.1:8b","display_name":"Local","context_window":8000`+rates+`}`, "p-uuid", vSlug, nil))
		m, ok := created["openai|llama3.1:8b"]
		if rec.Code != http.StatusOK || !ok || m.Priced != wantPriced {
			t.Errorf("rates %q: status %d priced %v, want %v", rates, rec.Code, m.Priced, wantPriced)
		}
	}
}

func TestHandleCreateLLMModel_RequiresPlatformModelAdmin(t *testing.T) {
	s := modelActionServer(fakeLLMDispatchStore{}, false)
	rec := httptest.NewRecorder()
	s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models", validCreateModelBody, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestHandleCreateLLMModel_AlreadyExists(t *testing.T) {
	s := modelActionServer(fakeLLMDispatchStore{createExists: true}, true)
	rec := httptest.NewRecorder()
	s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models", validCreateModelBody, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

func TestHandleCreateLLMModel_StoreError(t *testing.T) {
	s := modelActionServer(fakeLLMDispatchStore{createErr: errTest}, true)
	rec := httptest.NewRecorder()
	s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models", validCreateModelBody, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestHandleCreateLLMModel_Validation(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"bad json", `not json`},
		{"missing vendor", `{"model":"x","display_name":"X","context_window":1000}`},
		{"missing model", `{"vendor":"anthropic","display_name":"X","context_window":1000}`},
		{"missing display_name", `{"vendor":"anthropic","model":"x","context_window":1000}`},
		{"zero context window", `{"vendor":"anthropic","model":"x","display_name":"X","context_window":0}`},
		{"negative context window", `{"vendor":"anthropic","model":"x","display_name":"X","context_window":-1}`},
		{"negative rate", `{"vendor":"anthropic","model":"x","display_name":"X","context_window":1000,"input_per_mtok":-1}`},
		{"input rate without output", `{"vendor":"openai","model":"x","display_name":"X","context_window":1000,"input_per_mtok":1}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := modelActionServer(fakeLLMDispatchStore{}, true)
			rec := httptest.NewRecorder()
			s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/v1/llm/models", c.body, "p-uuid", vSlug, nil))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
