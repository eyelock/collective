package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// --- selectOutputEstimator (pure) --------------------------------------------

func TestSelectOutputEstimator_HistoricalMeanWhenFound(t *testing.T) {
	tokens, estimator := selectOutputEstimator(120, true, 50)
	if tokens != 120 || estimator != estimatorSkillHistoricalMean {
		t.Fatalf("got (%d,%q), want (120,%q)", tokens, estimator, estimatorSkillHistoricalMean)
	}
}

func TestSelectOutputEstimator_ServedProxyFallbackWhenNoHistory(t *testing.T) {
	tokens, estimator := selectOutputEstimator(0, false, 50)
	if tokens != 50 || estimator != estimatorServedOutputProxy {
		t.Fatalf("got (%d,%q), want (50,%q) — no history must fall back honestly to the served count", tokens, estimator, estimatorServedOutputProxy)
	}
}

// --- counterfactualEstimate (the server-side seam) ---------------------------

type fakeRoutingEstimatorStore struct {
	mean  int64
	found bool
	err   error
}

func (f fakeRoutingEstimatorStore) HistoricalMeanOutputTokens(context.Context, string, string) (int64, bool, error) {
	return f.mean, f.found, f.err
}

func TestCounterfactualEstimate_UsesHistoricalMeanWhenAvailable(t *testing.T) {
	s := &server{logger: quietLogger(), routingEstimator: fakeRoutingEstimatorStore{mean: 200, found: true}}
	tokens, estimator := s.counterfactualEstimate(context.Background(), "skill-1", "claude-opus-4-8", 42)
	if tokens != 200 || estimator != estimatorSkillHistoricalMean {
		t.Fatalf("got (%d,%q), want (200,%q)", tokens, estimator, estimatorSkillHistoricalMean)
	}
}

func TestCounterfactualEstimate_FallsBackToServedOutputWhenNoHistory(t *testing.T) {
	s := &server{logger: quietLogger(), routingEstimator: fakeRoutingEstimatorStore{found: false}}
	tokens, estimator := s.counterfactualEstimate(context.Background(), "skill-1", "claude-opus-4-8", 42)
	if tokens != 42 || estimator != estimatorServedOutputProxy {
		t.Fatalf("got (%d,%q), want (42,%q)", tokens, estimator, estimatorServedOutputProxy)
	}
}

func TestCounterfactualEstimate_StoreErrorFallsBackRatherThanFailing(t *testing.T) {
	s := &server{logger: quietLogger(), routingEstimator: fakeRoutingEstimatorStore{err: errors.New("db down")}}
	tokens, estimator := s.counterfactualEstimate(context.Background(), "skill-1", "claude-opus-4-8", 42)
	if tokens != 42 || estimator != estimatorServedOutputProxy {
		t.Fatalf("got (%d,%q), want the honest fallback (42,%q) on a store error", tokens, estimator, estimatorServedOutputProxy)
	}
}

func TestCounterfactualEstimate_NilStoreFallsBack(t *testing.T) {
	s := &server{logger: quietLogger()}
	tokens, estimator := s.counterfactualEstimate(context.Background(), "skill-1", "claude-opus-4-8", 42)
	if tokens != 42 || estimator != estimatorServedOutputProxy {
		t.Fatalf("got (%d,%q), want the honest fallback (42,%q) when routingEstimator is nil", tokens, estimator, estimatorServedOutputProxy)
	}
}

// --- resolveLLM's counterfactual capture -------------------------------------

func TestResolveLLM_RoutedDispatchCarriesCounterfactual(t *testing.T) {
	dispatch := fakeLLMDispatchStore{
		defVendor: "anthropic", defModel: "claude-sonnet-4-6", defFound: true,
		keys: map[string]struct{ key, src string }{"anthropic": {"plat-key", keySourcePlatform}},
	}
	s := resolverServer(dispatch, "plat-key")
	s.skillRuntime = fakeSkillStore{rows: []skillRuntimeRow{{ID: "s1"}}}
	s.skillRouting = fakeSkillRoutingStore{
		fidelities: map[string]string{"s1": routingFidelityPreClassify},
		hashes:     map[string]string{"s1": "h1"},
		candidates: []skillEvalCandidateRow{
			{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 0, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
		},
	}
	got := s.resolveLLM(context.Background(), registryAgent{ID: "agent-1"}, "c1", "caller", "")
	if got.Model != "claude-haiku-4-5" {
		t.Fatalf("model = %q, want claude-haiku-4-5 (routing tier wins)", got.Model)
	}
	if got.CounterfactualVendor != "anthropic" || got.CounterfactualModel != "claude-sonnet-4-6" {
		t.Fatalf("counterfactual = (%q,%q), want the collective default (anthropic,claude-sonnet-4-6) — what Static would have resolved to", got.CounterfactualVendor, got.CounterfactualModel)
	}
}

func TestResolveLLM_NonRoutedDispatchCarriesNoCounterfactual(t *testing.T) {
	dispatch := fakeLLMDispatchStore{
		defVendor: "anthropic", defModel: "claude-sonnet-4-6", defFound: true,
		keys: map[string]struct{ key, src string }{"anthropic": {"plat-key", keySourcePlatform}},
	}
	s := resolverServer(dispatch, "plat-key")
	s.skillRuntime = fakeSkillStore{rows: nil}
	s.skillRouting = fakeSkillRoutingStore{}
	got := s.resolveLLM(context.Background(), registryAgent{ID: "agent-1"}, "c1", "caller", "")
	if got.CounterfactualVendor != "" || got.CounterfactualModel != "" {
		t.Fatalf("expected no counterfactual on a non-routed dispatch, got (%q,%q)", got.CounterfactualVendor, got.CounterfactualModel)
	}
}

func TestResolveLLM_AgentPinWinsCarriesNoCounterfactual(t *testing.T) {
	dispatch := fakeLLMDispatchStore{
		keys: map[string]struct{ key, src string }{"anthropic": {"plat-key", keySourcePlatform}},
	}
	s := resolverServer(dispatch, "plat-key")
	s.skillRuntime = fakeSkillStore{rows: []skillRuntimeRow{{ID: "s1"}}}
	s.skillRouting = fakeSkillRoutingStore{
		fidelities: map[string]string{"s1": routingFidelityPreClassify},
		hashes:     map[string]string{"s1": "h1"},
		candidates: []skillEvalCandidateRow{
			{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 0, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
		},
	}
	agent := registryAgent{ID: "agent-1", PreferredVendor: "anthropic", PreferredModel: "claude-opus-4-8"}
	got := s.resolveLLM(context.Background(), agent, "c1", "caller", "")
	if got.Model != "claude-opus-4-8" {
		t.Fatalf("model = %q, want claude-opus-4-8 (the agent pin)", got.Model)
	}
	if got.CounterfactualVendor != "" || got.CounterfactualModel != "" {
		t.Fatalf("expected no counterfactual when the agent pin wins over routing, got (%q,%q)", got.CounterfactualVendor, got.CounterfactualModel)
	}
}

// --- emitLLMUsage stamps the counterfactual trace ----------------------------

func TestEmitLLMUsage_RoutedDispatchCarriesCounterfactualTrace(t *testing.T) {
	ob := &fakeOutboxStore{}
	s := &server{logger: quietLogger(), outbox: ob, routingEstimator: fakeRoutingEstimatorStore{mean: 300, found: true}}
	agent := registryAgent{ID: "agent-1", Name: "x", OwnerPartner: "owner-1"}
	usage := &LLMResponse{
		Vendor: "anthropic", Model: "claude-haiku-4-5",
		Tokens:               LLMTokenUsage{Input: 10, Output: 5, Total: 15},
		KeySource:            keySourcePlatform,
		RoutedSkillID:        "skill-42",
		RoutingEvalID:        "eval-99",
		RoutingDial:          routingFidelityPreClassify,
		CounterfactualVendor: "anthropic",
		CounterfactualModel:  "claude-opus-4-8",
	}
	s.emitLLMUsage(context.Background(), "c1", "interaction-1", agent, "caller-1", "2026-07-06T00:00:00Z", usage)

	var got map[string]any
	if err := json.Unmarshal(ob.events[0].payload, &got); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if got["counterfactual_vendor"] != "anthropic" || got["counterfactual_model"] != "claude-opus-4-8" {
		t.Fatalf("counterfactual trace = (%v,%v), want (anthropic,claude-opus-4-8)", got["counterfactual_vendor"], got["counterfactual_model"])
	}
	if got["counterfactual_output_tokens_est"] != float64(300) {
		t.Errorf("counterfactual_output_tokens_est = %v, want 300 (the historical mean)", got["counterfactual_output_tokens_est"])
	}
	if got["counterfactual_output_estimator"] != estimatorSkillHistoricalMean {
		t.Errorf("counterfactual_output_estimator = %v, want %q", got["counterfactual_output_estimator"], estimatorSkillHistoricalMean)
	}
}

func TestEmitLLMUsage_NonRoutedDispatchCarriesNoCounterfactualTrace(t *testing.T) {
	ob := &fakeOutboxStore{}
	s := &server{logger: quietLogger(), outbox: ob}
	agent := registryAgent{ID: "agent-1", Name: "x", OwnerPartner: "owner-1"}
	usage := &LLMResponse{Vendor: "anthropic", Model: "claude-haiku-4-5", Tokens: LLMTokenUsage{Input: 10, Output: 5, Total: 15}, KeySource: keySourcePlatform}
	s.emitLLMUsage(context.Background(), "c1", "interaction-1", agent, "caller-1", "2026-07-06T00:00:00Z", usage)

	var got map[string]any
	if err := json.Unmarshal(ob.events[0].payload, &got); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	for _, key := range []string{"counterfactual_vendor", "counterfactual_model", "counterfactual_output_tokens_est", "counterfactual_output_estimator"} {
		if _, present := got[key]; present {
			t.Errorf("non-routed dispatch must carry no %s key at all, got %v", key, got[key])
		}
	}
}
