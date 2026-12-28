package main

import (
	"context"
	"encoding/json"
	"testing"
)

// --- deriveRoutingTargets (the routable-bar gate, pure) ---------------------

func TestDeriveRoutingTargets_CheapestPassingWins(t *testing.T) {
	rows := []skillEvalCandidateRow{
		{SkillID: "s1", EvalID: "e-expensive", Status: "passed", Vendor: "anthropic", Model: "claude-opus-4-8", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, InputPerMTok: 5, OutputPerMTok: 25},
		{SkillID: "s1", EvalID: "e-cheap", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
	}
	got := deriveRoutingTargets(rows, map[string]string{"s1": "h1"}, 0)
	targets, ok := got["s1"]
	if !ok || len(targets) == 0 || targets[0].Model != "claude-haiku-4-5" || targets[0].EvalID != "e-cheap" {
		t.Fatalf("got %+v ok=%v, want the cheaper haiku row first", targets, ok)
	}
}

func TestDeriveRoutingTargets_StaleHashDisqualifies(t *testing.T) {
	rows := []skillEvalCandidateRow{
		{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "old-hash", CaseCount: 5, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
	}
	// Current hash differs — the skill was edited since this row proved.
	got := deriveRoutingTargets(rows, map[string]string{"s1": "new-hash"}, 0)
	if _, ok := got["s1"]; ok {
		t.Fatalf("expected no target — stale content_hash must disqualify")
	}
}

func TestDeriveRoutingTargets_RetiredModelDisqualifies(t *testing.T) {
	rows := []skillEvalCandidateRow{
		{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, ModelRetired: true, InputPerMTok: 1, OutputPerMTok: 5},
	}
	got := deriveRoutingTargets(rows, map[string]string{"s1": "h1"}, 0)
	if _, ok := got["s1"]; ok {
		t.Fatalf("expected no target — a retired model must disqualify")
	}
}

func TestDeriveRoutingTargets_DisabledModelDisqualifies(t *testing.T) {
	rows := []skillEvalCandidateRow{
		{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 5, ModelEnabled: false, InputPerMTok: 1, OutputPerMTok: 5},
	}
	got := deriveRoutingTargets(rows, map[string]string{"s1": "h1"}, 0)
	if _, ok := got["s1"]; ok {
		t.Fatalf("expected no target — a disabled (not in catalogue) model must disqualify")
	}
}

func TestDeriveRoutingTargets_ThinSuiteDisqualifies(t *testing.T) {
	rows := []skillEvalCandidateRow{
		{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 2, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
	}
	// Collective requires >= 5 cases (the Goodhart bar) — this run only had 2.
	got := deriveRoutingTargets(rows, map[string]string{"s1": "h1"}, 5)
	if _, ok := got["s1"]; ok {
		t.Fatalf("expected no target — a thin suite (below min_case_count) must disqualify")
	}
}

func TestDeriveRoutingTargets_CheaperButFailingModelDisqualifies(t *testing.T) {
	rows := []skillEvalCandidateRow{
		{SkillID: "s1", EvalID: "e-fail", Status: "failed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
		{SkillID: "s1", EvalID: "e-pass", Status: "passed", Vendor: "anthropic", Model: "claude-sonnet-4-6", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, InputPerMTok: 3, OutputPerMTok: 15},
	}
	got := deriveRoutingTargets(rows, map[string]string{"s1": "h1"}, 0)
	targets, ok := got["s1"]
	if !ok || len(targets) == 0 || targets[0].Model != "claude-sonnet-4-6" {
		t.Fatalf("got %+v ok=%v, want the more expensive PASSING sonnet row, not the cheaper failing haiku one", targets, ok)
	}
}

func TestDeriveRoutingTargets_NoPassingRowIsNoTarget(t *testing.T) {
	got := deriveRoutingTargets(nil, map[string]string{}, 0)
	if len(got) != 0 {
		t.Fatalf("expected empty derivation for no rows, got %+v", got)
	}
}

// --- agentRoutingTarget (most-conservative-among-the-agent's-skills) -------

func TestAgentRoutingTarget_SingleSkillFullySolvesTheAgent(t *testing.T) {
	targets := map[string][]skillRoutingTarget{
		"s1": {{Vendor: "anthropic", Model: "claude-haiku-4-5", EvalID: "e1", BlendedRate: 6}},
	}
	fidelities := map[string]string{"s1": routingFidelityPreClassify}
	skillID, target, ok := agentRoutingTarget([]string{"s1"}, fidelities, targets)
	if !ok || skillID != "s1" || target.Model != "claude-haiku-4-5" {
		t.Fatalf("got skill=%q target=%+v ok=%v, want s1/haiku/true", skillID, target, ok)
	}
}

func TestAgentRoutingTarget_OneStaticSkillVetoesTheWholeAgent(t *testing.T) {
	targets := map[string][]skillRoutingTarget{
		"s1": {{Vendor: "anthropic", Model: "claude-haiku-4-5", EvalID: "e1", BlendedRate: 6}},
	}
	// s2 is Static — no fidelity entry at all (defaults away from pre_classify).
	fidelities := map[string]string{"s1": routingFidelityPreClassify, "s2": "static"}
	_, _, ok := agentRoutingTarget([]string{"s1", "s2"}, fidelities, targets)
	if ok {
		t.Fatalf("expected no routing — a single Static skill on the agent must veto the whole tier")
	}
}

func TestAgentRoutingTarget_UnprovenSkillVetoes(t *testing.T) {
	// Both skills opted into pre_classify, but only s1 has a derived target.
	targets := map[string][]skillRoutingTarget{
		"s1": {{Vendor: "anthropic", Model: "claude-haiku-4-5", EvalID: "e1", BlendedRate: 6}},
	}
	fidelities := map[string]string{"s1": routingFidelityPreClassify, "s2": routingFidelityPreClassify}
	_, _, ok := agentRoutingTarget([]string{"s1", "s2"}, fidelities, targets)
	if ok {
		t.Fatalf("expected no routing — an unproven skill (no derivation) must veto the whole tier")
	}
}

// TestAgentRoutingTarget_NoSharedQualifyingModelFallsToStatic is the bug-1
// repro: skill A is proven ONLY on anthropic/claude-haiku-4-5, skill B is
// proven ONLY on openai/gpt-5-mini — no (vendor, model) pair clears BOTH
// skills' bars, so the agent must NOT route at all (fail toward Static),
// never pick either skill's individual winner (the old, broken
// most-expensive-wins behaviour would have routed the whole agent to
// openai/gpt-5-mini even though skill A has zero evidence for it).
func TestAgentRoutingTarget_NoSharedQualifyingModelFallsToStatic(t *testing.T) {
	targets := map[string][]skillRoutingTarget{
		"s1": {{Vendor: "anthropic", Model: "claude-haiku-4-5", EvalID: "e1", BlendedRate: 6}},
		"s2": {{Vendor: "openai", Model: "gpt-5-mini", EvalID: "e2", BlendedRate: 20}},
	}
	fidelities := map[string]string{"s1": routingFidelityPreClassify, "s2": routingFidelityPreClassify}
	skillID, target, ok := agentRoutingTarget([]string{"s1", "s2"}, fidelities, targets)
	if ok {
		t.Fatalf("expected no routing (Static) — got skill=%q target=%+v; no vendor/model pair is proven for BOTH skills", skillID, target)
	}
}

// TestAgentRoutingTarget_SharedButNotIndividuallyCheapestModelWins proves the
// intersection actually computes a genuine shared bar: s1's own cheapest is
// haiku (6), s2's own cheapest is opus (30, not shared) — but sonnet (18) is
// the cheapest pair BOTH skills independently qualify for, so sonnet must
// win, not either skill's own per-skill winner.
func TestAgentRoutingTarget_SharedButNotIndividuallyCheapestModelWins(t *testing.T) {
	targets := map[string][]skillRoutingTarget{
		"s1": {
			{Vendor: "anthropic", Model: "claude-haiku-4-5", EvalID: "e1a", BlendedRate: 6},
			{Vendor: "anthropic", Model: "claude-sonnet-4-6", EvalID: "e1b", BlendedRate: 18},
		},
		"s2": {
			{Vendor: "anthropic", Model: "claude-sonnet-4-6", EvalID: "e2b", BlendedRate: 18},
			{Vendor: "anthropic", Model: "claude-opus-4-8", EvalID: "e2c", BlendedRate: 30},
		},
	}
	fidelities := map[string]string{"s1": routingFidelityPreClassify, "s2": routingFidelityPreClassify}
	skillID, target, ok := agentRoutingTarget([]string{"s1", "s2"}, fidelities, targets)
	if !ok || target.Model != "claude-sonnet-4-6" {
		t.Fatalf("got skill=%q target=%+v ok=%v, want the shared sonnet pair to win (neither skill's own cheapest is provable for the other)", skillID, target, ok)
	}
}

func TestAgentRoutingTarget_NoEnabledSkillsIsNoRouting(t *testing.T) {
	_, _, ok := agentRoutingTarget(nil, nil, nil)
	if ok {
		t.Fatalf("expected no routing for an agent with no enabled skills")
	}
}

// --- fakeSkillRoutingStore ---------------------------------------------------

type fakeSkillRoutingStore struct {
	candidates []skillEvalCandidateRow
	hashes     map[string]string
	minCases   int
	fidelities map[string]string
	err        error
}

func (f fakeSkillRoutingStore) RoutingCandidateRows(context.Context, []string, string) ([]skillEvalCandidateRow, error) {
	return f.candidates, f.err
}
func (f fakeSkillRoutingStore) CurrentContentHashes(context.Context, []string, string) (map[string]string, error) {
	return f.hashes, f.err
}
func (f fakeSkillRoutingStore) MinCaseCount(context.Context, string) (int, error) {
	return f.minCases, f.err
}
func (f fakeSkillRoutingStore) RoutingFidelities(context.Context, []string, string) (map[string]string, error) {
	return f.fidelities, f.err
}

// --- resolveSkillRoutingTier (gateway-side seam) -----------------------------

func TestResolveSkillRoutingTier_SingleQualifyingSkill(t *testing.T) {
	s := &server{
		logger:       quietLogger(),
		skillRuntime: fakeSkillStore{rows: []skillRuntimeRow{{ID: "s1"}}},
		skillRouting: fakeSkillRoutingStore{
			fidelities: map[string]string{"s1": routingFidelityPreClassify},
			hashes:     map[string]string{"s1": "h1"},
			candidates: []skillEvalCandidateRow{
				{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
			},
		},
	}
	vendor, model, skillID, evalID, dial := s.resolveSkillRoutingTier(context.Background(), "agent-1", "c1", "")
	if vendor != "anthropic" || model != "claude-haiku-4-5" || skillID != "s1" || evalID != "e1" || dial != routingDialConservative {
		t.Fatalf("got (%q,%q,%q,%q,%q), want (anthropic,claude-haiku-4-5,s1,e1,%s)", vendor, model, skillID, evalID, dial, routingDialConservative)
	}
}

func TestResolveSkillRoutingTier_VerifiedHintNarrowsToThatSkillAlone(t *testing.T) {
	// Two enabled skills, only s1 is proven/consented — with no hint the
	// conservative rule vetoes routing (s2 is Static). A verified hint naming
	// s1 must route on s1's own dial alone, ignoring s2 entirely.
	s := &server{
		logger:       quietLogger(),
		skillRuntime: fakeSkillStore{rows: []skillRuntimeRow{{ID: "s1"}, {ID: "s2"}}},
		skillRouting: fakeSkillRoutingStore{
			fidelities: map[string]string{"s1": routingFidelityPreClassify, "s2": "static"},
			hashes:     map[string]string{"s1": "h1"},
			candidates: []skillEvalCandidateRow{
				{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
			},
		},
	}
	vendor, model, skillID, evalID, dial := s.resolveSkillRoutingTier(context.Background(), "agent-1", "c1", "s1")
	if vendor != "anthropic" || model != "claude-haiku-4-5" || skillID != "s1" || evalID != "e1" || dial != routingDialClassified {
		t.Fatalf("got (%q,%q,%q,%q,%q), want (anthropic,claude-haiku-4-5,s1,e1,%s) — a verified hint must bypass the conservative veto", vendor, model, skillID, evalID, dial, routingDialClassified)
	}
}

func TestResolveSkillRoutingTier_HintForSkillNotOnAgentFallsBackToConservative(t *testing.T) {
	// A hint naming a skill the agent doesn't actually carry (stale hint,
	// e.g. the agent's skill set changed mid-flight) must be ignored, falling
	// back to the conservative rule exactly as an empty hint would — never
	// trusted blind, even though the gateway caller is expected to verify too.
	s := &server{
		logger:       quietLogger(),
		skillRuntime: fakeSkillStore{rows: []skillRuntimeRow{{ID: "s1"}}},
		skillRouting: fakeSkillRoutingStore{
			fidelities: map[string]string{"s1": routingFidelityPreClassify},
			hashes:     map[string]string{"s1": "h1"},
			candidates: []skillEvalCandidateRow{
				{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
			},
		},
	}
	vendor, _, skillID, _, dial := s.resolveSkillRoutingTier(context.Background(), "agent-1", "c1", "foreign-skill")
	if vendor != "anthropic" || skillID != "s1" || dial != routingDialConservative {
		t.Fatalf("got vendor=%q skillID=%q dial=%q, want the conservative fallback (anthropic/s1/%s) — a foreign hint must never be trusted", vendor, skillID, dial, routingDialConservative)
	}
}

func TestResolveSkillRoutingTier_NoSkillsIsNoRouting(t *testing.T) {
	s := &server{
		logger:       quietLogger(),
		skillRuntime: fakeSkillStore{rows: nil},
		skillRouting: fakeSkillRoutingStore{},
	}
	vendor, _, _, _, _ := s.resolveSkillRoutingTier(context.Background(), "agent-1", "c1", "")
	if vendor != "" {
		t.Fatalf("expected no routing for an agent with no enabled skills, got vendor=%q", vendor)
	}
}

func TestResolveSkillRoutingTier_NilStoresIsNoRouting(t *testing.T) {
	s := &server{logger: quietLogger()}
	vendor, _, _, _, _ := s.resolveSkillRoutingTier(context.Background(), "agent-1", "c1", "")
	if vendor != "" {
		t.Fatalf("expected no routing when skillRuntime/skillRouting are nil (zero behaviour change), got vendor=%q", vendor)
	}
}

// --- resolveLLM tier order + the tripwire trace ------------------------------

func TestResolveLLM_SkillRoutingWinsOverPartnerCollectivePlatform(t *testing.T) {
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
		t.Fatalf("model = %q, want claude-haiku-4-5 (routing tier wins over the collective default)", got.Model)
	}
	if got.RoutedSkillID != "s1" || got.RoutingEvalID != "e1" || got.RoutingDial != routingDialConservative {
		t.Fatalf("trace fields = (%q,%q,%q), want (s1,e1,%s) — the tripwire's dispatch trace", got.RoutedSkillID, got.RoutingEvalID, got.RoutingDial, routingDialConservative)
	}
}

// TestResolveLLM_VerifiedHintRoutesOnClassifiedSkillAlone is slice 2's (#504)
// own tripwire extension: a multi-skill agent where only the classified skill
// (s1) has a consented dial routes when the hint verifies — s2's Static
// setting would otherwise veto the whole agent under the conservative rule.
func TestResolveLLM_VerifiedHintRoutesOnClassifiedSkillAlone(t *testing.T) {
	dispatch := fakeLLMDispatchStore{
		defVendor: "anthropic", defModel: "claude-sonnet-4-6", defFound: true,
		keys: map[string]struct{ key, src string }{"anthropic": {"plat-key", keySourcePlatform}},
	}
	s := resolverServer(dispatch, "plat-key")
	s.skillRuntime = fakeSkillStore{rows: []skillRuntimeRow{{ID: "s1"}, {ID: "s2"}}}
	s.skillRouting = fakeSkillRoutingStore{
		fidelities: map[string]string{"s1": routingFidelityPreClassify, "s2": "static"},
		hashes:     map[string]string{"s1": "h1"},
		candidates: []skillEvalCandidateRow{
			{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 0, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
		},
	}
	got := s.resolveLLM(context.Background(), registryAgent{ID: "agent-1"}, "c1", "caller", "s1")
	if got.Model != "claude-haiku-4-5" || got.RoutingDial != routingDialClassified {
		t.Fatalf("model=%q dial=%q, want claude-haiku-4-5/%s — a verified hint must bypass s2's conservative veto", got.Model, got.RoutingDial, routingDialClassified)
	}
}

// TestResolveLLM_UnverifiedHintFallsBackToConservative proves resolveLLM
// itself doesn't trust an unverified primarySkillID any more than
// resolveSkillRoutingTier does — an s2 hint the agent doesn't actually carry
// falls back to the conservative rule (which here still vetoes, s2's own
// Static setting has no bearing since it isn't even on the agent).
func TestResolveLLM_UnverifiedHintFallsBackToConservative(t *testing.T) {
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
	got := s.resolveLLM(context.Background(), registryAgent{ID: "agent-1"}, "c1", "caller", "s2-not-on-this-agent")
	if got.Model != "claude-haiku-4-5" || got.RoutingDial != routingDialConservative {
		t.Fatalf("model=%q dial=%q, want the conservative fallback claude-haiku-4-5/%s", got.Model, got.RoutingDial, routingDialConservative)
	}
}

func TestResolveLLM_AgentPinWinsOverSkillRouting(t *testing.T) {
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
		t.Fatalf("model = %q, want claude-opus-4-8 — an explicit agent pin must win over skill routing", got.Model)
	}
	if got.RoutedSkillID != "" {
		t.Fatalf("expected no routing trace when the agent pin wins, got routed_skill_id=%q", got.RoutedSkillID)
	}
}

// TestResolveLLM_PartialAgentPinDoesNotInheritCrossVendorRoutedModel is the
// bug-2 repro at the resolveLLM level (see also TestResolveModelVendor_Precedence's
// unit-level cases in llm_resolve_test.go): agent.PreferredVendor="anthropic"
// with no PreferredModel, while the skill-routing tier resolved to
// openai/gpt-5-mini. Pre-fix this returned vendor=anthropic,
// model=gpt-5-mini — an OpenAI model name stamped under the Anthropic vendor.
func TestResolveLLM_PartialAgentPinDoesNotInheritCrossVendorRoutedModel(t *testing.T) {
	dispatch := fakeLLMDispatchStore{
		keys: map[string]struct{ key, src string }{"anthropic": {"plat-key", keySourcePlatform}},
	}
	s := resolverServer(dispatch, "plat-key")
	s.skillRuntime = fakeSkillStore{rows: []skillRuntimeRow{{ID: "s1"}}}
	s.skillRouting = fakeSkillRoutingStore{
		fidelities: map[string]string{"s1": routingFidelityPreClassify},
		hashes:     map[string]string{"s1": "h1"},
		candidates: []skillEvalCandidateRow{
			{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "openai", Model: "gpt-5-mini", ContentHash: "h1", CaseCount: 0, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
		},
	}
	agent := registryAgent{ID: "agent-1", PreferredVendor: "anthropic"} // vendor pinned, model NOT set
	got := s.resolveLLM(context.Background(), agent, "c1", "caller", "")
	if got.Vendor != anthropicVendor {
		t.Fatalf("vendor = %q, want anthropic (the agent's explicit pin)", got.Vendor)
	}
	if got.Model == "gpt-5-mini" {
		t.Fatalf("model = %q — an openai model must never be paired with the anthropic vendor", got.Model)
	}
	if got.Model != defaultModel {
		t.Fatalf("model = %q, want the platform floor's anthropic default %q", got.Model, defaultModel)
	}
}

func TestResolveLLM_UnprovenSkillMeansNoRouting(t *testing.T) {
	dispatch := fakeLLMDispatchStore{
		defVendor: "anthropic", defModel: "claude-sonnet-4-6", defFound: true,
		keys: map[string]struct{ key, src string }{"anthropic": {"plat-key", keySourcePlatform}},
	}
	s := resolverServer(dispatch, "plat-key")
	s.skillRuntime = fakeSkillStore{rows: []skillRuntimeRow{{ID: "s1"}}}
	s.skillRouting = fakeSkillRoutingStore{
		fidelities: map[string]string{"s1": "static"}, // the skill hasn't opted in
	}
	got := s.resolveLLM(context.Background(), registryAgent{ID: "agent-1"}, "c1", "caller", "")
	if got.Model != "claude-sonnet-4-6" {
		t.Fatalf("model = %q, want claude-sonnet-4-6 (the collective default — no routing applied)", got.Model)
	}
	if got.RoutedSkillID != "" {
		t.Fatalf("expected no routing trace, got routed_skill_id=%q", got.RoutedSkillID)
	}
}

func TestResolveLLM_RoutedVendorNoKeyFallsThroughToLadder(t *testing.T) {
	// The routing tier picks "openai", but no key resolves for it anywhere —
	// resolution must fall through to the ladder (here: the platform anthropic
	// key), never fail honest (routing never pins).
	dispatch := fakeLLMDispatchStore{
		keys: map[string]struct{ key, src string }{"anthropic": {"plat-key", keySourcePlatform}},
	}
	s := resolverServer(dispatch, "plat-key")
	s.skillRuntime = fakeSkillStore{rows: []skillRuntimeRow{{ID: "s1"}}}
	s.skillRouting = fakeSkillRoutingStore{
		fidelities: map[string]string{"s1": routingFidelityPreClassify},
		hashes:     map[string]string{"s1": "h1"},
		candidates: []skillEvalCandidateRow{
			{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "openai", Model: "gpt-5-mini", ContentHash: "h1", CaseCount: 0, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
		},
	}
	got := s.resolveLLM(context.Background(), registryAgent{ID: "agent-1"}, "c1", "caller", "")
	if got.Vendor != anthropicVendor || got.APIKey != "plat-key" {
		t.Fatalf("got vendor=%q key=%q, want the ladder's anthropic/plat-key fallback", got.Vendor, got.APIKey)
	}
	if got.honestErr != "" {
		t.Fatalf("expected no honest error — routing never pins, so a key miss degrades toward Static, got %q", got.honestErr)
	}
	if got.RoutedSkillID != "" {
		t.Fatalf("expected no routing trace when the routed vendor's key didn't resolve, got routed_skill_id=%q", got.RoutedSkillID)
	}
}

// --- the ADR-0159 tripwire: a routed dispatch's emitted usage event traces
// back to the exact proving skill + authorizing skill_evals row -------------

func TestEmitLLMUsage_TripwireTraceMatchesProvingSkillAndEval(t *testing.T) {
	ob := &fakeOutboxStore{}
	s := &server{logger: quietLogger(), outbox: ob}
	agent := registryAgent{ID: "agent-1", Name: "x", OwnerPartner: "owner-1"}
	usage := &LLMResponse{
		Vendor: "anthropic", Model: "claude-haiku-4-5",
		Tokens:        LLMTokenUsage{Input: 10, Output: 5, Total: 15},
		KeySource:     keySourcePlatform,
		RoutedSkillID: "skill-42",
		RoutingEvalID: "eval-99",
		RoutingDial:   routingFidelityPreClassify,
	}
	s.emitLLMUsage(context.Background(), "c1", "interaction-1", agent, "caller-1", "2026-07-06T00:00:00Z", usage)

	if len(ob.events) != 1 {
		t.Fatalf("expected exactly one llm.usage event, got %d", len(ob.events))
	}
	var got map[string]any
	if err := json.Unmarshal(ob.events[0].payload, &got); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if got["routed_skill_id"] != "skill-42" {
		t.Errorf("routed_skill_id = %v, want skill-42 (the proving skill)", got["routed_skill_id"])
	}
	if got["routing_eval_id"] != "eval-99" {
		t.Errorf("routing_eval_id = %v, want eval-99 (the exact authorizing skill_evals row)", got["routing_eval_id"])
	}
	if got["routing_dial"] != routingFidelityPreClassify {
		t.Errorf("routing_dial = %v, want %q", got["routing_dial"], routingFidelityPreClassify)
	}
}

func TestEmitLLMUsage_NonRoutedDispatchCarriesNoTrace(t *testing.T) {
	ob := &fakeOutboxStore{}
	s := &server{logger: quietLogger(), outbox: ob}
	agent := registryAgent{ID: "agent-1", Name: "x", OwnerPartner: "owner-1"}
	usage := &LLMResponse{Vendor: "anthropic", Model: "claude-haiku-4-5", Tokens: LLMTokenUsage{Input: 10, Output: 5, Total: 15}, KeySource: keySourcePlatform}
	s.emitLLMUsage(context.Background(), "c1", "interaction-1", agent, "caller-1", "2026-07-06T00:00:00Z", usage)

	var got map[string]any
	if err := json.Unmarshal(ob.events[0].payload, &got); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if _, present := got["routed_skill_id"]; present {
		t.Errorf("non-routed dispatch must carry no routed_skill_id key at all, got %v", got["routed_skill_id"])
	}
}

func TestResolveLLM_NoDialsIsZeroBehaviourChange(t *testing.T) {
	// The acceptance-criteria case: with skillRouting wired but nothing routed
	// (fidelities absent/static, or no skillRuntime rows), resolution must be
	// byte-identical to the pre-ADR-0159 ladder.
	dispatch := fakeLLMDispatchStore{
		defVendor: "anthropic", defModel: "claude-sonnet-4-6", defFound: true,
		keys: map[string]struct{ key, src string }{"anthropic": {"plat-key", keySourcePlatform}},
	}
	s := resolverServer(dispatch, "plat-key")
	s.skillRuntime = fakeSkillStore{rows: nil}
	s.skillRouting = fakeSkillRoutingStore{}
	got := s.resolveLLM(context.Background(), registryAgent{ID: "agent-1"}, "c1", "caller", "")
	if got.Model != "claude-sonnet-4-6" || got.RoutedSkillID != "" || got.RoutingDial != "" {
		t.Fatalf("got model=%q routed_skill_id=%q routing_dial=%q, want unrouted collective default", got.Model, got.RoutedSkillID, got.RoutingDial)
	}
}

// A model with no price is never a routing target, whatever it passed. A price
// of 0 is a price.
func TestDeriveRoutingTargets_SkipsUnpricedModels(t *testing.T) {
	row := func(model string, rate float64, unpriced bool) skillEvalCandidateRow {
		return skillEvalCandidateRow{SkillID: "s1", EvalID: model, Status: "passed", Vendor: "openai", Model: model,
			ContentHash: "h1", ModelEnabled: true, InputPerMTok: rate, OutputPerMTok: rate, Unpriced: unpriced}
	}
	hashes := map[string]string{"s1": "h1"}

	got := deriveRoutingTargets([]skillEvalCandidateRow{row("priced", 1, false), row("unpriced", 0, true)}, hashes, 0)["s1"]
	if len(got) != 1 || got[0].Model != "priced" {
		t.Errorf("targets %+v, want only the priced model", got)
	}
	got = deriveRoutingTargets([]skillEvalCandidateRow{row("priced", 1, false), row("free", 0, false)}, hashes, 0)["s1"]
	if len(got) != 2 || got[0].Model != "free" {
		t.Errorf("targets %+v, want the free model first", got)
	}
	if got := deriveRoutingTargets([]skillEvalCandidateRow{row("unpriced", 0, true)}, hashes, 0); len(got) != 0 {
		t.Errorf("targets %+v, want none", got)
	}
}
