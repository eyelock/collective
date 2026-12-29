// skill_routing.go — ADR-0159 slice 1 (option (a), ratified on issue #443):
// the eval-derived "routable bar" and the resolveModelVendor tier it feeds.
//
// No classifier (that's slice 2 / R3, #504): the tier applies only when EVERY
// enabled skill on the agent has routing_fidelity='pre_classify' AND a valid,
// current derivation — one Static or unproven skill anywhere on the agent
// means no routing at all (most-conservative-among-the-agent's-skills,
// failing toward Static). With one skill this is exactly that skill's own
// dial — the ratified reasoning for why (a) fully solves single-skill agents
// without needing (b)'s classifier.
//
// The cache is the EXISTING skill_evals table (ratified simplification to
// ADR-0159 §2 — no new skill_model_evals table): skill_evals.content_hash
// already provides the skill_version half of the cache key, so an edit to the
// skill knocks the dial back to Static with no write (§4's re-consent
// mechanism). Derivation failing for ANY reason — no passing row, a stale
// hash, a thin suite, a retired model — behaves as Static: fail-closed, no
// error, no log spam (one debug line, never more).
package main

import (
	"context"
	"sort"
)

// skillRoutingTarget is one qualifying (vendor, model) candidate for a
// skill — a row that clears every gate in deriveRoutingTargets. BlendedRate
// is the ordering key: cheapest-per-skill when a single skill is in play,
// and cheapest-within-the-cross-skill-intersection in agentRoutingTarget.
type skillRoutingTarget struct {
	Vendor      string
	Model       string
	EvalID      string
	BlendedRate float64
}

// skillEvalCandidateRow is one skill_evals attempt (kind IN silver, gold) in
// scope for the derivation, joined to its case count and the model
// catalogue's CURRENT state. Deliberately unfiltered by the store (every row
// for the skill ids in play, any status) — the gate itself lives in pure Go
// (deriveRoutingTargets) so each disqualifying reason is independently
// unit-testable without Postgres (ADR-0036).
type skillEvalCandidateRow struct {
	SkillID       string
	EvalID        string
	Status        string // only "passed" can ever qualify
	Vendor        string
	Model         string
	ContentHash   string
	CaseCount     int // count of skill_eval_cases attached to this run
	ModelEnabled  bool
	ModelRetired  bool
	InputPerMTok  float64
	OutputPerMTok float64
	// Unpriced: the price book has no rate for this model. A rate of 0 is a
	// price and leaves this false.
	Unpriced bool
}

// skillRoutingStore is the data seam the derivation reads (ADR-0030): raw
// skill_evals/skill_eval_cases/llm_models/llm_price_book joins, the skill's
// CURRENT content hash (the staleness signal), the collective's LIVE
// min_case_count (the Goodhart bar — re-checked against today's policy, not
// frozen at the row's submission time), and each skill's routing_fidelity
// dial. SQL impl in skill_routing_store.go, E2E-covered, excluded from unit
// diff-coverage; deriveRoutingTargets/resolveSkillRoutingTier are unit-tested
// with a fake.
type skillRoutingStore interface {
	// RoutingCandidateRows returns every skill_evals silver/gold attempt for
	// the given skill ids, any status, joined to case count + model state.
	RoutingCandidateRows(ctx context.Context, skillIDs []string, collectiveID string) ([]skillEvalCandidateRow, error)
	// CurrentContentHashes returns each skill's content hash right now
	// (ADR-0148 §1 signal), keyed by skill id.
	CurrentContentHashes(ctx context.Context, skillIDs []string, collectiveID string) (map[string]string, error)
	// MinCaseCount is the collective's LIVE Goodhart floor
	// (collective_eval_settings.min_case_count); 0 (the platform default) when
	// the collective has set none.
	MinCaseCount(ctx context.Context, collectiveID string) (int, error)
	// RoutingFidelities returns each skill's routing_fidelity dial, keyed by
	// skill id. A skill absent from the result (shouldn't happen — every
	// skill row has a NOT NULL default) is treated as "static" by the caller.
	RoutingFidelities(ctx context.Context, skillIDs []string, collectiveID string) (map[string]string, error)
}

const routingFidelityPreClassify = "pre_classify"

// Dispatch-trace routing_dial values (ADR-0159 slice 2, #504) — distinguish a
// dispatch that routed off a VERIFIED classifier hint (one primary skill's own
// dial applied directly) from one that fell back to slice 1's
// most-conservative-among-the-agent's-enabled-skills rule. Both are the
// "pre_classify" fidelity setting; this is about WHICH resolution path
// authorized the dispatch, so a bad downgrade is attributable to the
// classifier vs the conservative rule.
const (
	routingDialClassified   = "pre_classify:classified"
	routingDialConservative = "pre_classify:conservative"
)

// deriveRoutingTargets computes each skill's FULL set of qualifying
// (vendor, model) candidates (ADR-0159 §2) from its skill_evals history — not
// just the cheapest. A row qualifies only when ALL hold: status is "passed"
// (which already encodes the row's own applied_threshold having been met —
// silverGrade never marks a row passed otherwise); its content_hash matches
// the skill's CURRENT hash (a stale row — the skill was edited since, or a
// fresher run superseded it — never authorizes spend); its case count clears
// the collective's LIVE min_case_count (the Goodhart bar: a thin suite must
// not become a licence to downgrade); the model is enabled and not
// retired; and the model has a price, since "cheapest" means nothing without
// one (a price of 0 is a price). Each skill's candidates are returned cheapest-first (blended
// input+output $/MTok) so a single-skill caller can still just take index 0.
// The full set (rather than one per-skill winner) is what lets
// agentRoutingTarget compute a true cross-skill intersection instead of
// merging independent per-skill winners by price (the bug that let a
// multi-skill agent route to a model proven for only ONE of its skills).
// Pure — unit-tested; every disqualifying reason (stale hash, retired model,
// thin suite, cheaper-but-failing model) is independently exercisable via
// rows.
func deriveRoutingTargets(rows []skillEvalCandidateRow, currentHash map[string]string, minCaseCount int) map[string][]skillRoutingTarget {
	out := map[string][]skillRoutingTarget{}
	for _, r := range rows {
		if r.Status != "passed" {
			continue
		}
		if r.ContentHash == "" || r.ContentHash != currentHash[r.SkillID] {
			continue // stale — ADR-0159 §4's re-consent-by-silence
		}
		if r.CaseCount < minCaseCount {
			continue // Goodhart bar — a thin suite never authorizes spend
		}
		if !r.ModelEnabled || r.ModelRetired {
			continue
		}
		if r.Unpriced {
			continue // no price: its zero rate would rank it as the cheapest
		}
		rate := r.InputPerMTok + r.OutputPerMTok
		out[r.SkillID] = append(out[r.SkillID], skillRoutingTarget{Vendor: r.Vendor, Model: r.Model, EvalID: r.EvalID, BlendedRate: rate})
	}
	for id, ts := range out {
		sort.Slice(ts, func(i, j int) bool { return ts[i].BlendedRate < ts[j].BlendedRate })
		out[id] = ts
	}
	return out
}

// agentRoutingTarget resolves the WHOLE-AGENT routing tier from each enabled
// skill's individual dial + full candidate set (ADR-0159 §1, ratified option
// (a); fixed post-review — see below): every enabled skill must be
// routing_fidelity='pre_classify' AND have at least one qualifying candidate,
// or the agent doesn't route at all — a single Static or unproven skill
// vetoes routing for the whole agent (most-conservative-wins, fail toward
// Static). Among qualifying skills, the agent may ONLY route to a
// (vendor, model) pair that is a qualifying candidate for EVERY enabled
// skill — a true set intersection, not a per-skill-winner merge — because a
// pair proven for skill A alone carries zero eval evidence for skill B's
// injected context. If no pair clears every skill's bar, the intersection is
// empty and the agent stays Static (fails toward the most conservative
// outcome, exactly as an unproven skill would). The CHEAPEST pair within the
// intersection wins. With exactly one enabled skill this reduces to that
// skill's own cheapest-qualifying dial. Pure — unit-tested.
func agentRoutingTarget(skillIDs []string, fidelities map[string]string, targets map[string][]skillRoutingTarget) (skillID string, target skillRoutingTarget, ok bool) {
	if len(skillIDs) == 0 {
		return "", skillRoutingTarget{}, false
	}
	perSkill := make([]map[string]skillRoutingTarget, len(skillIDs))
	for i, id := range skillIDs {
		if fidelities[id] != routingFidelityPreClassify {
			return "", skillRoutingTarget{}, false
		}
		ts, found := targets[id]
		if !found || len(ts) == 0 {
			return "", skillRoutingTarget{}, false
		}
		byKey := make(map[string]skillRoutingTarget, len(ts))
		for _, t := range ts {
			byKey[t.Vendor+"/"+t.Model] = t
		}
		perSkill[i] = byKey
	}
	// Intersect every skill's qualifying (vendor, model) keys — only a pair
	// present in ALL of them may ever route.
	common := map[string]bool{}
	for key := range perSkill[0] {
		inEvery := true
		for _, m := range perSkill[1:] {
			if _, present := m[key]; !present {
				inEvery = false
				break
			}
		}
		if inEvery {
			common[key] = true
		}
	}
	if len(common) == 0 {
		return "", skillRoutingTarget{}, false // no shared qualifying model — fail toward Static
	}
	var winnerKey string
	var winnerRate float64
	haveWinner := false
	for key := range common {
		rate := perSkill[0][key].BlendedRate
		if !haveWinner || rate < winnerRate {
			winnerKey, winnerRate, haveWinner = key, rate, true
		}
	}
	// Attribution for the dispatch trace: skillIDs[0] always has a qualifying
	// row for the winning key (it's in the intersection), so its own row
	// supplies a valid authorizing EvalID — deterministic, not "the" unique
	// proof (every skill in the intersection has its own qualifying row for
	// this pair too, any of which would equally authorize it).
	return skillIDs[0], perSkill[0][winnerKey], true
}

// verifyPrimarySkillHint checks a caller-proposed primary-skill classifier
// hint (ADR-0159 slice 2, #504) against the target agent's ACTUAL enabled
// skills before it is ever trusted. Returns the hint unchanged when it names
// one of the agent's enabled skills, "" otherwise (missing hint, load error,
// or a foreign/disabled skill id) — fail closed to "no hint", one debug line,
// never an error surfaced to the caller.
func (s *server) verifyPrimarySkillHint(ctx context.Context, agentID, hint string) string {
	if hint == "" || s.skillRuntime == nil {
		return ""
	}
	rows, err := s.enabledSkills(ctx, agentID)
	if err != nil {
		s.logger.Debug("skill routing: primary skill hint verification failed", "agent_id", agentID, "err", err)
		return ""
	}
	for _, r := range rows {
		if r.ID == hint {
			return hint
		}
	}
	s.logger.Debug("skill routing: primary skill hint is not an enabled skill, ignoring", "agent_id", agentID, "hint", hint)
	return ""
}

// resolveSkillRoutingTier is the gateway-side seam: loads the agent's enabled
// skill ids and their fidelities/derivations, and returns the tier's
// (vendor, model) plus the routed skill + authorizing eval id + dial for the
// dispatch trace. Returns ok=false (no routing) on any missing store, load
// error, or agentRoutingTarget veto — fail-closed to Static, one debug line,
// never an error surfaced to the caller (ADR-0159 §2).
//
// primarySkillID is an ALREADY-VERIFIED hint (see verifyPrimarySkillHint —
// callers must verify before passing it here, this function trusts it). When
// non-empty, resolution applies ONLY that skill's own dial + derivation
// (agentRoutingTarget reduces to the single-skill case) instead of slice 1's
// most-conservative-among-the-agent's-enabled-skills rule — this is what
// makes "skill as the unit" real for multi-skill agents (ADR-0159's open
// design question, resolved here). Empty hint = identical to slice 1.
func (s *server) resolveSkillRoutingTier(ctx context.Context, agentID, collectiveID, primarySkillID string) (vendor, model, routedSkillID, routingEvalID, routingDial string) {
	if s.skillRuntime == nil || s.skillRouting == nil {
		return "", "", "", "", ""
	}
	rows, err := s.enabledSkills(ctx, agentID)
	if err != nil || len(rows) == 0 {
		if err != nil {
			s.logger.Debug("skill routing: load enabled skills failed", "agent_id", agentID, "err", err)
		}
		return "", "", "", "", ""
	}
	skillIDs := make([]string, len(rows))
	for i, r := range rows {
		skillIDs[i] = r.ID
	}

	fidelities, err := s.skillRouting.RoutingFidelities(ctx, skillIDs, collectiveID)
	if err != nil {
		s.logger.Debug("skill routing: fidelity lookup failed", "agent_id", agentID, "err", err)
		return "", "", "", "", ""
	}
	candidates, err := s.skillRouting.RoutingCandidateRows(ctx, skillIDs, collectiveID)
	if err != nil {
		s.logger.Debug("skill routing: candidate lookup failed", "agent_id", agentID, "err", err)
		return "", "", "", "", ""
	}
	currentHash, err := s.skillRouting.CurrentContentHashes(ctx, skillIDs, collectiveID)
	if err != nil {
		s.logger.Debug("skill routing: content hash lookup failed", "agent_id", agentID, "err", err)
		return "", "", "", "", ""
	}
	minCases, err := s.skillRouting.MinCaseCount(ctx, collectiveID)
	if err != nil {
		s.logger.Debug("skill routing: min case count lookup failed", "agent_id", agentID, "err", err)
		return "", "", "", "", ""
	}

	targets := deriveRoutingTargets(candidates, currentHash, minCases)

	// A verified hint that actually names one of THIS agent's enabled skills
	// (re-checked here, not just trusted from the caller) narrows resolution
	// to that one skill alone. A hint for a skill the agent doesn't carry —
	// stale hint after the agent's skill set changed mid-flight — is ignored,
	// falling back to the conservative rule exactly as an empty hint would.
	if primarySkillID != "" {
		for _, id := range skillIDs {
			if id != primarySkillID {
				continue
			}
			skillID, target, ok := agentRoutingTarget([]string{primarySkillID}, fidelities, targets)
			if !ok {
				return "", "", "", "", ""
			}
			return target.Vendor, target.Model, skillID, target.EvalID, routingDialClassified
		}
	}

	skillID, target, ok := agentRoutingTarget(skillIDs, fidelities, targets)
	if !ok {
		return "", "", "", "", ""
	}
	return target.Vendor, target.Model, skillID, target.EvalID, routingDialConservative
}
