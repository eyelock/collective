// llm_resolve.go — the two orthogonal resolution axes of ADR-0119 §3, resolved
// at dispatch (no optimiser; the model is a deterministic pin, §7):
//
//   - WHICH (vendor, model) runs — the agent owner's call: agent pin →
//     collective default → platform env. (resolveModelVendor, pure.)
//   - WHOSE key pays the resolved vendor — the caller's: caller BYOK →
//     collective key → platform env. (resolveLLM, via llmDispatchStore.)
//
// Orthogonal on purpose: what runs is a behaviour property of the agent; who
// pays follows the caller (the caller-pays spine, ADR-0094 §6 / 0049).
package main

import (
	"context"
	"fmt"
)

// resolvedLLM is the outcome of one dispatch resolution: the vendor/model to
// run, the key that pays, and which tier that key came from (key_source). A
// non-empty honestErr means the resolution failed honestly (ADR-0119 §6) — a
// configured vendor with no usable key — and the invoke must surface it rather
// than fall to the canned dev reply.
type resolvedLLM struct {
	Vendor    string
	Model     string
	APIKey    string
	KeySource string
	honestErr string
	// RoutedSkillID/RoutingEvalID/RoutingDial (ADR-0159 slice 1, issue #500)
	// are set only when the skill-routing tier actually chose the model for
	// this dispatch AND its key resolved — the dispatch-trace substrate the
	// ADR's tripwire requires. Empty on every non-routed resolution.
	RoutedSkillID string
	RoutingEvalID string
	RoutingDial   string
	// CounterfactualVendor/Model (ADR-0159 §6, issue #505) are what the SAME
	// ladder would have resolved to had the skill-routing tier not won — the
	// Static counterfactual a routed dispatch's projected saving is priced
	// against. Set only alongside RoutedSkillID (a real routing win); empty
	// otherwise, since an unrouted dispatch has no counterfactual to project.
	CounterfactualVendor string
	CounterfactualModel  string
}

// resolveModelVendor picks the (vendor, model) to run (ADR-0119 §3 axis 1),
// most-specific wins per tier: agent pin → skill-routing tier (ADR-0159, BELOW
// the agent pin — ratified: an explicit owner pin is a deliberate choice and
// always wins, routing acts only when the owner hasn't pinned) → partner
// default (the agent OWNER's) → collective default → platform. pinned is true
// when any tier above the platform floor set a vendor — a deliberate choice,
// so a missing key for it fails honest rather than silently serving the
// canned dev reply. The skill-routing tier NEVER sets pinned=true (routing is
// purely additive over the ladder, never a deliberate owner choice); its
// caller (resolveLLM) is responsible for falling back to the ladder without
// it when the routed vendor's key doesn't resolve. Pure — unit-tested.
//
// Each tier's vendor+model override is applied ATOMICALLY (bug fix, post
// review): a tier that only specifies a vendor (no model — e.g. a partial
// agent pin, or a partner/collective default set as vendor-only) must never
// let a LOWER tier's model survive under it if that model belongs to a
// DIFFERENT vendor — otherwise a vendor-only override can combine with an
// unrelated tier's cross-vendor model into a mismatched pair (confirmed
// repro: an agent pinned to anthropic with no model, sitting below a
// skill-routing tier that had picked openai/gpt-5-mini, used to resolve to
// anthropic/gpt-5-mini). `apply` tracks this by comparing the tier's vendor
// against the vendor the CURRENT model is already known to belong to
// (`vendor`, updated in lock-step with `model`): a bare vendor change resets
// `model` to "" so the pair can never straddle two vendors.
func resolveModelVendor(agent registryAgent, partVendor, partModel, collVendor, collModel, platVendor, platModel, skillVendor, skillModel string) (vendor, model string, pinned bool) {
	vendor, model = platVendor, platModel

	apply := func(tierVendor, tierModel string, tierPins bool) {
		if tierVendor != "" && tierVendor != vendor && tierModel == "" {
			// Bare vendor change, no accompanying model — the current model
			// (set by some other, possibly different-vendor, tier) must not
			// ride along under the new vendor.
			model = ""
		}
		if tierVendor != "" {
			vendor = tierVendor
			if tierPins {
				pinned = true
			}
		}
		if tierModel != "" {
			model = tierModel
		}
	}

	apply(collVendor, collModel, true)
	apply(partVendor, partModel, true)
	// ADR-0159 skill-routing tier — applies only when nothing more specific
	// (partner/collective) has already pinned, and is itself overridden by an
	// explicit agent pin below. Never sets pinned=true.
	apply(skillVendor, skillModel, false)
	apply(agent.PreferredVendor, agent.PreferredModel, true)

	if vendor == "" {
		vendor = anthropicVendor
	}
	if model == "" {
		// Only the anthropic vendor has a hardcoded platform-floor default
		// model; a bare override to any OTHER vendor with no model anywhere
		// in the chain is left empty rather than stamping a stale
		// cross-vendor model (the bug this fixes) — resolveLLM's key
		// resolution/dispatch will then fail this cleanly instead of
		// silently running the wrong model. A real "default model per
		// vendor" table (extending ADR-0151) would close this narrow gap;
		// tracked as a follow-up, not built here.
		if vendor == anthropicVendor {
			model = defaultModel
		}
	}
	return vendor, model, pinned
}

// platformFloor is the bottom tier of axis 1 — the platform DB default
// (ADR-0151, the llm_models row flagged is_platform_default), falling back
// per-field to the gateway's env-var floor (ANTHROPIC_MODEL / defaultModel)
// when no row is flagged or a store lookup fails. Never contributes to
// pinned — matches the existing env-var floor's behaviour exactly.
func (s *server) platformFloor(ctx context.Context) (vendor, model string) {
	vendor, model = s.llm.platformVendor(), s.llm.Model
	if s.llmDispatch == nil {
		return vendor, model
	}
	v, m, found, err := s.llmDispatch.PlatformLLMDefault(ctx)
	if err != nil {
		s.logger.Error("platform llm default lookup failed", "err", err)
		return vendor, model
	}
	if found {
		vendor, model = v, m
	}
	return vendor, model
}

// resolveLLMKeyForVendor is axis 2 — whose key pays a resolved vendor: the
// caller's BYOK, else the collective's, else the platform env key (valid only
// for the platform vendor). Split out of resolveLLM so the ADR-0159
// routing-fallback path (a re-resolution against a DIFFERENT vendor when the
// routed one's key doesn't resolve) can call it twice without duplicating the
// tier logic.
//
// In a test of an agent that the collective pays for, no member's own key is
// used, whatever the call (ADR-0156 §4).
func (s *server) resolveLLMKeyForVendor(ctx context.Context, collectiveID, callerID, vendor string) (apiKey, keySource string) {
	if payer := testRunPayer(ctx); payer != "" {
		callerID = evalKeyHolder(payer, callerID)
	}
	// The operator's own server takes the operator's key or none: a saved
	// OpenAI key belongs to OpenAI and is not sent elsewhere.
	if s.llm.operatorServes(vendor) {
		return s.llm.openAIServerKey, keySourcePlatform
	}
	if s.llmDispatch != nil {
		k, src, found, err := s.llmDispatch.ResolveLLMKey(ctx, collectiveID, callerID, vendor)
		if err != nil {
			s.logger.Error("llm key resolve failed", "err", err, "vendor", vendor)
		} else if found {
			apiKey, keySource = k, src
		}
	}
	if keySource == "" {
		// No integration key at any scope → the platform env key, valid only
		// for the platform vendor (the platform has no key for other vendors).
		if vendor == s.llm.platformVendor() && s.llm.APIKey != "" {
			apiKey, keySource = s.llm.APIKey, keySourcePlatform
		}
	}
	return apiKey, keySource
}

// resolveLLM resolves both axes for one invocation. Never returns an error: a
// store hiccup degrades to the platform tier (a metering/dispatch miss must not
// fail the interaction), logged for ops. The honest-failure case is carried on
// resolvedLLM.honestErr, not as a Go error.
func (s *server) resolveLLM(ctx context.Context, agent registryAgent, collectiveID, callerID, primarySkillID string) *resolvedLLM {
	// Axis 1 — which (vendor, model). Tiers: agent pin → partner default (the
	// agent OWNER's) → collective default → platform DB default (ADR-0151) →
	// env-var floor.
	var collVendor, collModel string
	if s.llmDispatch != nil {
		v, m, found, err := s.llmDispatch.CollectiveLLMDefault(ctx, collectiveID)
		if err != nil {
			s.logger.Error("collective llm default lookup failed", "err", err, "collective", collectiveID)
		} else if found {
			collVendor, collModel = v, m
		}
	}
	// The partner tier is the agent OWNER's default — only partner-owned agents
	// have one (a collective-owned agent has no owner partner).
	var partVendor, partModel string
	if s.llmDispatch != nil && agent.OwnerPartner != "" {
		v, m, found, err := s.llmDispatch.PartnerLLMDefault(ctx, agent.OwnerPartner)
		if err != nil {
			s.logger.Error("partner llm default lookup failed", "err", err, "owner", agent.OwnerPartner)
		} else if found {
			partVendor, partModel = v, m
		}
	}
	platVendor, platModel := s.platformFloor(ctx)

	// ADR-0159 slice 1 (issue #500) — the skill-routing tier's candidate
	// (vendor, model), computed before resolveModelVendor so the pure
	// ladder function just takes it like any other tier string. primarySkillID
	// is slice 2's (#504) already-verified classifier hint (verification
	// happens at the call site, before it ever reaches here).
	skillVendor, skillModel, routedSkillID, routingEvalID, routingDial := s.resolveSkillRoutingTier(ctx, agent.ID, collectiveID, primarySkillID)

	vendor, model, pinned := resolveModelVendor(agent, partVendor, partModel, collVendor, collModel, platVendor, platModel, skillVendor, skillModel)
	apiKey, keySource := s.resolveLLMKeyForVendor(ctx, collectiveID, callerID, vendor)

	// The routing tier actually decided the dispatch only when BOTH the
	// vendor AND model it targeted survived untouched — an agent pin
	// overriding either (even a same-vendor, different-model pin) means the
	// agent's explicit choice won instead (ADR-0159: agent pin always wins).
	routingWon := skillVendor != "" && vendor == skillVendor && model == skillModel
	if routingWon && !s.llm.canCall(vendor, apiKey) {
		// The routing tier won the ladder but its vendor's key doesn't
		// resolve — fall through to the ladder exactly as if routing had
		// never applied (ADR-0159: routing never pins, so a resolution miss
		// must degrade toward Static, never fail honest).
		vendor, model, pinned = resolveModelVendor(agent, partVendor, partModel, collVendor, collModel, platVendor, platModel, "", "")
		apiKey, keySource = s.resolveLLMKeyForVendor(ctx, collectiveID, callerID, vendor)
		routingWon = false
	}
	var counterfactualVendor, counterfactualModel string
	if !routingWon {
		// The trace fields stay empty: routing did not actually choose the
		// model that ran (agent pin won, or the routed key never resolved).
		routedSkillID, routingEvalID = "", ""
	} else {
		// ADR-0159 §6 (issue #505) — the counterfactual is the SAME ladder
		// with the skill tier absent: exactly the fallback resolution above,
		// recomputed here (cheap, pure) rather than threaded through, so this
		// stays correct even when the fallback branch above never ran (the
		// routed vendor's key DID resolve, so routingWon stayed true).
		counterfactualVendor, counterfactualModel, _ = resolveModelVendor(agent, partVendor, partModel, collVendor, collModel, platVendor, platModel, "", "")
	}

	res := &resolvedLLM{Vendor: vendor, Model: model, APIKey: apiKey, KeySource: keySource}
	if routedSkillID != "" {
		res.RoutedSkillID = routedSkillID
		res.RoutingEvalID = routingEvalID
		res.RoutingDial = routingDial
		res.CounterfactualVendor = counterfactualVendor
		res.CounterfactualModel = counterfactualModel
	}
	if !s.llm.canCall(vendor, apiKey) && pinned {
		// A deliberately configured vendor with no usable key → fail honest
		// (ADR-0119 §6), never the silent canned reply. (Unpinned + no platform
		// key is the genuine "no LLM in this env" case → canned dev path.)
		res.honestErr = fmt.Sprintf("This agent is set to use %s, but no working %s API key is configured for it. The owner or a collective admin needs to add one.", vendor, vendor)
	}
	return res
}
