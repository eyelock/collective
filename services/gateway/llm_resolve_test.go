package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// --- fakes ------------------------------------------------------------------

// fakeLLMProvider records the request it was handed and returns a canned
// response or error — the seam for testing dispatch + key_source without HTTP.
type fakeLLMProvider struct {
	vendor      string
	gotReq      LLMRequest
	resp        *LLMResponse
	err         error
	validateErr error
	embedVecs   [][]float32
	embedTokens int
	embedErr    error
	gotEmbed    EmbedRequest
}

func (f *fakeLLMProvider) Embed(_ context.Context, req EmbedRequest) (*EmbedResponse, error) {
	f.gotEmbed = req
	if f.embedErr != nil {
		return nil, f.embedErr
	}
	return &EmbedResponse{Vendor: f.vendor, Model: req.Model, Vectors: f.embedVecs, InputTokens: f.embedTokens}, nil
}

func (f *fakeLLMProvider) Vendor() string { return f.vendor }
func (f *fakeLLMProvider) Validate(_ context.Context, _ string) error {
	return f.validateErr
}
func (f *fakeLLMProvider) Complete(_ context.Context, req LLMRequest) (*LLMResponse, error) {
	f.gotReq = req
	if f.err != nil {
		return nil, f.err
	}
	if f.resp != nil {
		return f.resp, nil
	}
	return &LLMResponse{Vendor: f.vendor, Text: "hi", Model: req.Model, Tokens: LLMTokenUsage{Input: 1, Output: 1, Total: 2}}, nil
}

// fakeLLMDispatchStore fakes the two-axis data seam: a collective default and a
// vendor→key map. Partner-vs-collective precedence lives in the pgx store
// (E2E-owned, ADR-0036); this fake exercises the resolver's combination logic.
type fakeLLMDispatchStore struct {
	defVendor, defModel   string
	defFound              bool
	partVendor, partModel string
	partFound             bool
	keys                  map[string]struct{ key, src string }
	models                []LLMModel
	embeddingInUse        map[uuid.UUID]bool // models an index uses (collective #991)

	// retirement (ADR-0149) call recorders — set/read by tests
	retiredIDs      map[uuid.UUID]bool
	replacementByID map[uuid.UUID]*uuid.UUID
	retireErr       error
	unretireErr     error
	replacementErr  error
	lookupErr       error
	listErr         error
	createErr       error
	createExists    bool                // true = simulate (vendor,model) already existing
	created         map[string]LLMModel // keyed by "vendor|model", set/read by tests

	// platform default (ADR-0151)
	platVendor, platModel string
	platFound             bool
	platGetErr            error
	platSetErr            error
	platSetCalls          map[string]string // "vendor|model" -> "vendor|model" for the last SetPlatformLLMDefault call, set/read by tests
}

func (f fakeLLMDispatchStore) CollectiveLLMDefault(_ context.Context, _ string) (string, string, bool, error) {
	return f.defVendor, f.defModel, f.defFound, nil
}
func (f fakeLLMDispatchStore) ResolveLLMKey(_ context.Context, _, _, vendor string) (string, string, bool, error) {
	if v, ok := f.keys[vendor]; ok {
		return v.key, v.src, true, nil
	}
	return "", "", false, nil
}
func (f fakeLLMDispatchStore) ListLLMModels(_ context.Context, opts ListLLMModelsOptions) ([]LLMModel, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if opts.IncludeRetired {
		return f.models, nil
	}
	out := []LLMModel{}
	for _, m := range f.models {
		if !m.Retired {
			out = append(out, m)
		}
	}
	return out, nil
}
func (f fakeLLMDispatchStore) GetLLMModelByVendorModel(_ context.Context, vendor, model string) (LLMModel, bool, error) {
	if f.lookupErr != nil {
		return LLMModel{}, false, f.lookupErr
	}
	for _, m := range f.models {
		if m.Vendor == vendor && m.Model == model {
			return m, true, nil
		}
	}
	return LLMModel{}, false, nil
}
func (f fakeLLMDispatchStore) SetModelRetired(_ context.Context, id uuid.UUID) error {
	if f.retireErr != nil {
		return f.retireErr
	}
	if f.retiredIDs != nil {
		f.retiredIDs[id] = true
	}
	return nil
}
func (f fakeLLMDispatchStore) EmbeddingModelInUse(_ context.Context, id uuid.UUID) (bool, error) {
	return f.embeddingInUse[id], nil
}
func (f fakeLLMDispatchStore) SetModelUnretired(_ context.Context, id uuid.UUID) error {
	if f.unretireErr != nil {
		return f.unretireErr
	}
	if f.retiredIDs != nil {
		f.retiredIDs[id] = false
	}
	return nil
}
func (f fakeLLMDispatchStore) SetModelReplacement(_ context.Context, id uuid.UUID, replacementID *uuid.UUID) error {
	if f.replacementErr != nil {
		return f.replacementErr
	}
	if f.replacementByID != nil {
		f.replacementByID[id] = replacementID
	}
	return nil
}
func (f fakeLLMDispatchStore) CreateLLMModel(_ context.Context, m LLMModel) (bool, error) {
	if f.createErr != nil {
		return false, f.createErr
	}
	if f.createExists {
		return false, nil
	}
	if f.created != nil {
		f.created[m.Vendor+"|"+m.Model] = m
	}
	return true, nil
}
func (f fakeLLMDispatchStore) PlatformLLMDefault(_ context.Context) (string, string, bool, error) {
	if f.platGetErr != nil {
		return "", "", false, f.platGetErr
	}
	return f.platVendor, f.platModel, f.platFound, nil
}
func (f fakeLLMDispatchStore) SetPlatformLLMDefault(_ context.Context, vendor, model string) error {
	if f.platSetErr != nil {
		return f.platSetErr
	}
	if f.platSetCalls != nil {
		f.platSetCalls[vendor+"|"+model] = vendor + "|" + model
	}
	return nil
}
func (f fakeLLMDispatchStore) SetCollectiveLLMDefault(_ context.Context, _, vendor, model, _ string) error {
	return nil
}
func (f fakeLLMDispatchStore) PartnerLLMDefault(_ context.Context, _ string) (string, string, bool, error) {
	return f.partVendor, f.partModel, f.partFound, nil
}
func (f fakeLLMDispatchStore) SetPartnerLLMDefault(_ context.Context, _, vendor, model string) error {
	return nil
}

// --- resolveModelVendor (pure, axis 1) --------------------------------------

func TestResolveModelVendor_Precedence(t *testing.T) {
	const (
		platV, platM = "anthropic", "claude-haiku-4-5"
	)
	cases := []struct {
		name                       string
		agent                      registryAgent
		partV, partM, collV, collM string
		skillV, skillM             string
		wantV, wantM               string
		wantPinned                 bool
	}{
		{"platform floor", registryAgent{}, "", "", "", "", "", "", platV, platM, false},
		{"collective default pins", registryAgent{}, "", "", "openai", "gpt-5", "", "", "openai", "gpt-5", true},
		{"partner default overrides collective", registryAgent{}, "anthropic", "claude-opus-4-8", "openai", "gpt-5", "", "", "anthropic", "claude-opus-4-8", true},
		{"agent pin overrides partner + collective", registryAgent{PreferredVendor: "anthropic", PreferredModel: "claude-sonnet-4-6"}, "openai", "gpt-x", "openai", "gpt-5", "", "", "anthropic", "claude-sonnet-4-6", true},
		{"agent model only keeps platform vendor unpinned", registryAgent{PreferredModel: "claude-opus-4-8"}, "", "", "", "", "", "", platV, "claude-opus-4-8", false},
		// ADR-0159 slice 1 (issue #500): the skill-routing tier sits BELOW the
		// agent pin — it wins over partner/collective/platform, loses to an
		// explicit agent pin, and never sets pinned=true.
		{"skill routing wins over platform floor", registryAgent{}, "", "", "", "", "openai", "gpt-5-mini", "openai", "gpt-5-mini", false},
		{"agent pin overrides skill routing", registryAgent{PreferredVendor: "anthropic", PreferredModel: "claude-sonnet-4-6"}, "", "", "", "", "openai", "gpt-5-mini", "anthropic", "claude-sonnet-4-6", true},
		// Bug fix (post review): a PARTIAL agent pin — vendor only, no model —
		// must not inherit the skill-routing tier's model when that model
		// belongs to a DIFFERENT vendor. Confirmed repro: agent pins
		// anthropic (no model) below a routing tier that picked
		// openai/gpt-5-mini; the atomic override must reset to a real
		// anthropic model (the platform floor default), never
		// anthropic/gpt-5-mini.
		{"partial agent pin (vendor only) does not inherit a cross-vendor routed model", registryAgent{PreferredVendor: "anthropic"}, "", "", "", "", "openai", "gpt-5-mini", "anthropic", platM, true},
		// The mirror case: a vendor-only PARTNER default must not inherit a
		// cross-vendor collective-tier model either — the atomicity fix is at
		// the shared `apply` mechanism, not special-cased to the agent tier.
		{"partial partner pin (vendor only) does not inherit collective tier's cross-vendor model", registryAgent{}, "anthropic", "", "openai", "gpt-5", "", "", "anthropic", platM, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v, m, pinned := resolveModelVendor(c.agent, c.partV, c.partM, c.collV, c.collM, platV, platM, c.skillV, c.skillM)
			if v != c.wantV || m != c.wantM || pinned != c.wantPinned {
				t.Fatalf("got (%q,%q,%v), want (%q,%q,%v)", v, m, pinned, c.wantV, c.wantM, c.wantPinned)
			}
		})
	}
}

// --- resolveLLM (both axes) -------------------------------------------------

func resolverServer(store llmDispatchStore, platformKey string) *server {
	return &server{
		logger:      quietLogger(),
		llm:         &LLMClient{Vendor: anthropicVendor, Model: defaultModel, APIKey: platformKey},
		llmDispatch: store,
	}
}

func TestResolveLLM_PartnerBYOKWins(t *testing.T) {
	store := fakeLLMDispatchStore{keys: map[string]struct{ key, src string }{
		"anthropic": {"byok-key", keySourcePartner},
	}}
	s := resolverServer(store, "platform-key")
	got := s.resolveLLM(context.Background(), registryAgent{}, "c1", "caller", "")
	if got.APIKey != "byok-key" || got.KeySource != keySourcePartner {
		t.Fatalf("got key=%q source=%q, want byok-key/partner", got.APIKey, got.KeySource)
	}
	if got.honestErr != "" {
		t.Errorf("unexpected honestErr: %q", got.honestErr)
	}
}

func TestResolveLLM_PartnerTierOverridesCollective(t *testing.T) {
	// An agent with no pin runs its OWNER's partner default over the collective one.
	store := fakeLLMDispatchStore{
		defVendor: "anthropic", defModel: "claude-sonnet-4-6", defFound: true,
		partVendor: "anthropic", partModel: "claude-opus-4-8", partFound: true,
	}
	s := resolverServer(store, "platform-key")
	got := s.resolveLLM(context.Background(), registryAgent{OwnerPartner: "owner-1"}, "c1", "caller", "")
	if got.Model != "claude-opus-4-8" {
		t.Fatalf("model = %q, want claude-opus-4-8 (partner tier wins over collective)", got.Model)
	}
}

func TestResolveLLM_CollectiveOwnedAgentSkipsPartnerTier(t *testing.T) {
	// A collective-owned agent (no OwnerPartner) has no partner default tier.
	store := fakeLLMDispatchStore{
		defVendor: "anthropic", defModel: "claude-sonnet-4-6", defFound: true,
		partVendor: "anthropic", partModel: "claude-opus-4-8", partFound: true,
	}
	s := resolverServer(store, "platform-key")
	got := s.resolveLLM(context.Background(), registryAgent{}, "c1", "caller", "")
	if got.Model != "claude-sonnet-4-6" {
		t.Fatalf("model = %q, want claude-sonnet-4-6 (collective default; no owner → no partner tier)", got.Model)
	}
}

func TestResolveLLM_PlatformDBDefaultOverridesEnvFloor(t *testing.T) {
	// No collective/partner tier set — the DB-flagged platform default (ADR-0151)
	// must win over the gateway's ANTHROPIC_MODEL env-var floor.
	store := fakeLLMDispatchStore{platVendor: "openai", platModel: "gpt-5", platFound: true}
	s := resolverServer(store, "platform-key")
	got := s.resolveLLM(context.Background(), registryAgent{}, "c1", "caller", "")
	if got.Model != "gpt-5" || got.Vendor != "openai" {
		t.Fatalf("got %s/%s, want openai/gpt-5 (platform DB default)", got.Vendor, got.Model)
	}
}

func TestResolveLLM_CollectiveDefaultOverridesPlatformDBDefault(t *testing.T) {
	// The platform DB default is still below the collective default in the chain.
	store := fakeLLMDispatchStore{
		defVendor: "anthropic", defModel: "claude-sonnet-4-6", defFound: true,
		platVendor: "openai", platModel: "gpt-5", platFound: true,
	}
	s := resolverServer(store, "platform-key")
	got := s.resolveLLM(context.Background(), registryAgent{}, "c1", "caller", "")
	if got.Model != "claude-sonnet-4-6" {
		t.Fatalf("model = %q, want claude-sonnet-4-6 (collective default wins over platform DB default)", got.Model)
	}
}

func TestResolveLLM_NoPlatformDBDefaultFallsToEnvFloor(t *testing.T) {
	// platFound=false → fall through to the env-var floor, exactly as before ADR-0151.
	s := resolverServer(fakeLLMDispatchStore{}, "platform-key")
	got := s.resolveLLM(context.Background(), registryAgent{}, "c1", "caller", "")
	if got.Model != defaultModel || got.Vendor != anthropicVendor {
		t.Fatalf("got %s/%s, want env floor %s/%s", got.Vendor, got.Model, anthropicVendor, defaultModel)
	}
}

func TestPlatformFloor_StoreErrorFallsBackToEnvVar(t *testing.T) {
	s := resolverServer(fakeLLMDispatchStore{platGetErr: errTest}, "platform-key")
	vendor, model := s.platformFloor(context.Background())
	if vendor != anthropicVendor || model != defaultModel {
		t.Fatalf("got %s/%s, want env floor %s/%s", vendor, model, anthropicVendor, defaultModel)
	}
}

func TestLLMClient_CompletePlatformPath(t *testing.T) {
	prov := &fakeLLMProvider{vendor: anthropicVendor}
	llm := &LLMClient{Vendor: anthropicVendor, Model: defaultModel, APIKey: "plat", providers: map[string]LLMProvider{anthropicVendor: prov}}
	resp, err := llm.Complete(context.Background(), "sys", "", "user")
	if err != nil {
		t.Fatalf("Complete err: %v", err)
	}
	if resp.KeySource != keySourcePlatform || prov.gotReq.APIKey != "plat" {
		t.Errorf("keySource=%q reqKey=%q, want platform/plat", resp.KeySource, prov.gotReq.APIKey)
	}
}

func TestNewLLMClient(t *testing.T) {
	c := NewLLMClient("key", "")
	if !c.Available() || c.Model != defaultModel || c.platformVendor() != anthropicVendor {
		t.Fatalf("NewLLMClient defaults wrong: available=%v model=%q vendor=%q", c.Available(), c.Model, c.platformVendor())
	}
}

func TestResolveLLM_PlatformFallbackForPlatformVendor(t *testing.T) {
	s := resolverServer(fakeLLMDispatchStore{}, "platform-key")
	got := s.resolveLLM(context.Background(), registryAgent{}, "c1", "caller", "")
	if got.APIKey != "platform-key" || got.KeySource != keySourcePlatform {
		t.Fatalf("got key=%q source=%q, want platform-key/platform", got.APIKey, got.KeySource)
	}
}

func TestResolveLLM_PinnedVendorNoKeyFailsHonest(t *testing.T) {
	// Agent pins a non-platform vendor; no key anywhere → honest failure, not canned.
	s := resolverServer(fakeLLMDispatchStore{}, "platform-key")
	got := s.resolveLLM(context.Background(), registryAgent{PreferredVendor: "openai", PreferredModel: "gpt-5"}, "c1", "caller", "")
	if got.APIKey != "" {
		t.Fatalf("expected no key, got %q", got.APIKey)
	}
	if got.honestErr == "" || !strings.Contains(got.honestErr, "openai") {
		t.Errorf("expected honest error naming openai, got %q", got.honestErr)
	}
}

func TestResolveLLM_UnpinnedNoKeyIsCannedPath(t *testing.T) {
	// No pin, no platform key → empty key + no honestErr → invokeAgent goes canned.
	s := resolverServer(fakeLLMDispatchStore{}, "")
	got := s.resolveLLM(context.Background(), registryAgent{}, "c1", "caller", "")
	if got.APIKey != "" || got.honestErr != "" {
		t.Fatalf("expected empty key + no honestErr, got key=%q honestErr=%q", got.APIKey, got.honestErr)
	}
}

// --- invokeAgent with a resolution (dispatch + key_source + fail-honest) -----

func clientWithProvider(p LLMProvider) *LLMClient {
	return &LLMClient{Vendor: anthropicVendor, providers: map[string]LLMProvider{p.Vendor(): p}}
}

func TestInvokeAgent_ResolvedDispatchSetsKeySource(t *testing.T) {
	prov := &fakeLLMProvider{vendor: "openai"}
	llm := clientWithProvider(prov)
	agent := registryAgent{Name: "x", SystemPrompt: "be helpful", ResponseField: "answer"}
	resolved := &resolvedLLM{Vendor: "openai", Model: "gpt-5", APIKey: "byok", KeySource: keySourcePartner}

	_, status, resp := invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{"query":"hi"}`), resolved, "")
	if status != "ok" || resp == nil {
		t.Fatalf("status=%q resp=%v, want ok/non-nil", status, resp)
	}
	if prov.gotReq.Model != "gpt-5" || prov.gotReq.APIKey != "byok" {
		t.Errorf("provider got model=%q key=%q, want gpt-5/byok", prov.gotReq.Model, prov.gotReq.APIKey)
	}
	if resp.KeySource != keySourcePartner {
		t.Errorf("resp.KeySource=%q, want partner", resp.KeySource)
	}
}

func TestInvokeAgent_PropagatesRoutingTrace(t *testing.T) {
	// ADR-0159 slice 1 (issue #500): the resolver's routing trace must ride
	// the LLMResponse through to emitLLMUsage — this is the seam between
	// resolveLLM's resolvedLLM and the outbox event.
	prov := &fakeLLMProvider{vendor: "anthropic"}
	llm := clientWithProvider(prov)
	agent := registryAgent{Name: "x", SystemPrompt: "be helpful", ResponseField: "answer"}
	resolved := &resolvedLLM{
		Vendor: "anthropic", Model: "claude-haiku-4-5", APIKey: "byok", KeySource: keySourcePartner,
		RoutedSkillID: "skill-42", RoutingEvalID: "eval-99", RoutingDial: routingFidelityPreClassify,
	}

	_, status, resp := invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{"query":"hi"}`), resolved, "")
	if status != "ok" || resp == nil {
		t.Fatalf("status=%q resp=%v, want ok/non-nil", status, resp)
	}
	if resp.RoutedSkillID != "skill-42" || resp.RoutingEvalID != "eval-99" || resp.RoutingDial != routingFidelityPreClassify {
		t.Errorf("resp trace = (%q,%q,%q), want (skill-42,eval-99,pre_classify)", resp.RoutedSkillID, resp.RoutingEvalID, resp.RoutingDial)
	}
}

func TestInvokeAgent_UnroutedDispatchCarriesNoTrace(t *testing.T) {
	prov := &fakeLLMProvider{vendor: "anthropic"}
	llm := clientWithProvider(prov)
	agent := registryAgent{Name: "x", SystemPrompt: "be helpful", ResponseField: "answer"}
	resolved := &resolvedLLM{Vendor: "anthropic", Model: "claude-haiku-4-5", APIKey: "plat", KeySource: keySourcePlatform}

	_, _, resp := invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{"query":"hi"}`), resolved, "")
	if resp.RoutedSkillID != "" || resp.RoutingEvalID != "" || resp.RoutingDial != "" {
		t.Errorf("expected no trace on an unrouted dispatch, got (%q,%q,%q)", resp.RoutedSkillID, resp.RoutingEvalID, resp.RoutingDial)
	}
}

func TestInvokeAgent_HonestErrorShortCircuits(t *testing.T) {
	llm := clientWithProvider(&fakeLLMProvider{vendor: "openai"})
	agent := registryAgent{Name: "x", SystemPrompt: "p", ResponseField: "answer"}
	resolved := &resolvedLLM{Vendor: "openai", honestErr: "no openai key configured"}

	body, status, resp := invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{}`), resolved, "")
	if status != "error" || resp != nil {
		t.Fatalf("status=%q resp=%v, want error/nil", status, resp)
	}
	if !strings.Contains(string(body), "no openai key configured") {
		t.Errorf("body should carry honest error, got %s", body)
	}
}

func TestInvokeAgent_BYOKErrorFailsHonestNotCanned(t *testing.T) {
	// tell-me-a-joke has a canned reply; a BYOK key error must NOT fall to it.
	llm := clientWithProvider(&fakeLLMProvider{vendor: "openai", err: errors.New("401 invalid key")})
	agent := registryAgent{Name: "tell-me-a-joke", SystemPrompt: "jokes", ResponseField: "joke"}
	resolved := &resolvedLLM{Vendor: "openai", Model: "gpt-5", APIKey: "bad", KeySource: keySourcePartner}

	body, status, resp := invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{}`), resolved, "")
	if status != "error" || resp != nil {
		t.Fatalf("status=%q resp=%v, want error/nil (fail honest)", status, resp)
	}
	if strings.Contains(string(body), "dark mode") {
		t.Errorf("BYOK error must not serve the canned joke, got %s", body)
	}
}

func TestInvokeAgent_PlatformErrorFallsToCanned(t *testing.T) {
	// A platform-key error keeps the long-standing canned dev fallback.
	llm := clientWithProvider(&fakeLLMProvider{vendor: anthropicVendor, err: errors.New("503 overloaded")})
	agent := registryAgent{Name: "tell-me-a-joke", SystemPrompt: "jokes", ResponseField: "joke"}
	resolved := &resolvedLLM{Vendor: anthropicVendor, Model: defaultModel, APIKey: "plat", KeySource: keySourcePlatform}

	body, status, _ := invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{}`), resolved, "")
	if status != "ok" {
		t.Fatalf("status=%q, want ok (canned fallback)", status)
	}
	if !strings.Contains(string(body), "joke") {
		t.Errorf("expected canned joke, got %s", body)
	}
}

// --- #374: invokeAgent must only alert on PLATFORM-key failures -------------

func TestInvokeAgent_PlatformKeyBillingFailure_AlertsAtThreshold(t *testing.T) {
	var buf bytes.Buffer
	billingErr := &ProviderError{Vendor: anthropicVendor, StatusCode: 401, Type: "authentication_error", Message: "invalid x-api-key"}
	llm := clientWithProvider(&fakeLLMProvider{vendor: anthropicVendor, err: billingErr})
	llm.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	agent := registryAgent{Name: "tell-me-a-joke", SystemPrompt: "jokes", ResponseField: "joke"}
	resolved := &resolvedLLM{Vendor: anthropicVendor, Model: defaultModel, APIKey: "plat", KeySource: keySourcePlatform}

	for i := 0; i < consecutivePlatformFailureThreshold; i++ {
		invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{}`), resolved, "")
	}
	if !strings.Contains(buf.String(), "sustained LLM provider failure") {
		t.Fatalf("platform-key billing failures through invokeAgent never alerted; log = %s", buf.String())
	}
}

func TestInvokeAgent_BYOKBillingFailure_NeverAlerts(t *testing.T) {
	// A partner's own bad BYOK key must never page the operator — #374 scopes
	// alerting to the platform key (collective-level infra), never per-partner.
	var buf bytes.Buffer
	billingErr := &ProviderError{Vendor: "openai", StatusCode: 401, Type: "authentication_error", Message: "invalid key"}
	llm := clientWithProvider(&fakeLLMProvider{vendor: "openai", err: billingErr})
	llm.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	agent := registryAgent{Name: "x", SystemPrompt: "p", ResponseField: "answer"}
	resolved := &resolvedLLM{Vendor: "openai", Model: "gpt-5", APIKey: "bad", KeySource: keySourcePartner}

	for i := 0; i < consecutivePlatformFailureThreshold+2; i++ {
		invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{}`), resolved, "")
	}
	if strings.Contains(buf.String(), "sustained LLM provider failure") {
		t.Errorf("a partner's own BYOK key failing must never alert the operator; log = %s", buf.String())
	}
}
