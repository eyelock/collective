# ADR-0159 — Eval-proven smart model routing (Concierge-suggested, per-skill fidelity)

**Status:** Accepted
**Implementation:** Slice 1 (option (a), issue #500) implemented — the resolver tier, eval-derived dial, and dispatch trace. Slice 2 (issue #504) implemented — the open design question below is now RESOLVED as (b): the concierge classifies a brokered request to one primary skill (a free deterministic shortcut for single-skill agents, one cheap metered call otherwise), the gateway re-verifies the hint against the agent's actual enabled skills before ever trusting it, and a verified hint narrows resolution to that skill's own dial instead of slice 1's most-conservative-among-enabled-skills fallback. Slices 3-4 (R2/R4, #503/#505) implemented — candidate detection, the sweep, the Concierge suggestion and consent (§3-§5), and the projected saving on the costs page (§6). Not built: §1's third setting, cascade/escalate; `routing_fidelity` allows only `static` and `pre_classify`.
**Date:** 2026-07-04
**Builds on:** ADR-0118 (true-cost distribution + per-key-source metering — the measurement this trades on), ADR-0119 / ADR-0151 (multi-vendor catalogue + the axis-1 resolution chain routing slots into), ADR-0062 (skills as injected context — why the *skill* is the unit), ADR-0133 (Skills IDE medallion — the Bronze/Silver/Gold mental model this reuses), the skills-eval harness (the proving mechanism), ADR-0140 (metered eval-suggest gateway call — the recommendation shape), ADR-0058 (concierge — where the suggestion surfaces).
**Motivated by:** the industry "smart model routing" trend (Factory Router, Not Diamond/OpenRouter, Weave, LiteLLM et al.) — a 10–20× cheap-vs-frontier price gap with ~60% of work adequately served by cheaper models.

---

## Context

A whole tooling category (Factory Router, Not Diamond, OpenRouter, Weave, LiteLLM, Kilo, Requestly, Envoy) now exists to do one thing: look at an incoming request, judge how hard it is, and route it to the cheapest model that will still do the job — 20–35% savings claimed. Collective already owns most of the substrate these routers need and something none of them have:

- The **model catalogue + price book** (`llm_models` / `llm_price_book`, ADR-0119).
- **True-cost metering per request**, per key-source, per collective (ADR-0118) — so a routing decision's saving is *measurable*, not asserted.
- **Multi-vendor BYOK dispatch** (ADR-0117) — the physical ability to send a request to any vendor/model.
- **Per-skill evals** (the skills-eval harness) — a skill's *own* measured quality bar.
- **Attribution + staked reputation**: an agent owner stakes their standing on the answers their agent gives.

That last point is why we cannot copy the category wholesale. A generic router that *silently* downgrades a request to a cheap model spends the Partner's reputation — and the collective's trust — without either party's consent. So for Collective, the automatic lever cannot be "invisible and unaccountable." The insight this ADR turns on: **the automatic part is detection and suggestion, not the switch.** The platform observes cost and quality evidence and *recommends*; the Partner (or collective admin) consents; the meter proves the saving.

Cold-vs-hot economics (YAGNI/DRY) decide *when* the machinery earns its keep. A skill two people use occasionally should keep the model its author tested with — proving an optimization there costs more than it will ever save. A constantly-used skill compounds the price gap across thousands of calls, and *there* it is worth spending real money to prove a cheaper model holds up.

## Decision

**1. Routing fidelity is a per-Skill dial — the cost/quality analogue of LLM "effort" — reusing the medallion metaphor (ADR-0133).** The skill, not the agent, is the unit of expertise (ADR-0062) and therefore the thing that owns a quality bar. The dial has three settings, and its **default is the floor** (today's behaviour):

- **Static (default)** — the skill runs the model its author pinned/tested. No router, no eval spend, no machinery. For a cold skill this *is* the correct answer.
- **Pre-classify** — route a typical request to the cheapest *eval-proven* model for this skill (see §2).
- **Cascade / escalate** — run the cheap eval-proven model first, verify the answer, escalate to the frontier model on a weak result; the escalation feeds back as a new eval data point.

"Always use this model" is not a separate setting — it is the Static floor.

**2. The dial is populated by evidence, not set blind — a skill's own eval suite is the router's proving ground.** *(Derived from the existing `skill_evals` table; no new table.)* Each skill's eval suite is run once per candidate model via the Silver/Gold engine (ADR-0140/0146), and every attempt already lands in `skill_evals` keyed by `(skill_id, vendor, model)` with a **`content_hash`** column that stands in for `skill_version × suite-version` — `content_hash = sha256(body_encrypted, evals_json)` changes iff the skill body or its eval cases change. A (vendor, model) qualifies as a skill's routing target only when a `skill_evals` row exists with `kind IN ('silver','gold')`, `status = 'passed'`, `content_hash` equal to the skill's CURRENT hash, and the suite cleared the collective's `min_case_count` (the Goodhart bar — see Consequences); among qualifiers the cheapest by the current price book wins. This is the mechanism that closes the trust gap: **a downgrade only ever happens to a model that has provably met the skill's own quality bar.** Routing to an unproven model is impossible by construction — the router selects only from passing, current-hash rows.

The `content_hash` in the gate is load-bearing, not cosmetic: the skill body *is* the injected context that shapes the answer (ADR-0062), so an edit to that body invalidates every proof taken against the old text. A stale row keyed on `skill × model` alone would keep authorizing a cheap model against content it never actually passed with — and §6's audit story ("a bad downgrade traces to the exact eval row that authorized it") is worthless if that row proved a different skill. Therefore **any edit to a skill's content knocks its dial back to Static until re-proven** against the new version, with no write required — the live derivation simply stops finding a matching row.

**3. The trigger is data-driven, gated on projected saving (YAGNI/DRY + default-closed near spend).** The meter (ADR-0118) already knows each skill's call volume and true cost. A skill is a routing *candidate* only when `volume × price_gap` over a window clears the cost of the eval sweep needed to prove it. Cold skills never trip the trigger, so they incur no eval spend and keep their pinned model. The proving eval sweep is **real spend** (the skills-eval harness runs `claude -p` subprocesses) and therefore defaults closed — it is authorized per the cost-bearer policy in §5 before a dollar is burned.

**4. The Concierge suggests; it never silently switches.** When a candidate skill's sweep shows a cheaper model clears its bar, the Concierge surfaces a recommendation (modeled on ADR-0140's metered eval-suggest): *"Skill X served N calls last month at \$Y. It passes its own evals on ⟨cheaper model⟩ at \~40% of cost. Enable routing to save \~\$Z/mo — here's the eval evidence."* The Partner (skill owner) or collective admin accepts → the dial flips off Static → savings are tracked and shown back on the costs surface. Consent is the boundary that protects staked reputation.

**Consent is bound to the evidence, not granted forever.** An accepted dial is valid only while the evidence that justified it holds. If the proving row goes stale — the target model is retired (ADR-0146), its price changes such that it is no longer the cheapest passer, or the suite is re-versioned or the skill edited (§2) — the dial **reverts to Static and the Concierge re-suggests** against fresh evidence. There is no "once accepted, always routed" state; re-consent rides every material change to the counterfactual.

**5. The eval-sweep cost-bearer is configurable at the Collective level, defaulting to platform-pays-once.** A skill's eval-vs-model result is *portable the same way the skill is* — prove it once and every collective using that skill inherits the recommendation for free. That portability makes **platform-pays-once** the sensible default. But the economic policy is deliberately a Collective-level knob at this stage rather than hard-coded:

- `platform` (default) — platform bears the sweep; the cached result is shared across all collectives using the skill.
- `collective` — the collective that benefits bears its own sweep.
- `partner_confirm` — the Concierge quotes the sweep ("run a \~\$4 sweep that could save \~\$200/mo?") and the Partner authorizes the spend.

**6. Metering records the served cost as fact and the saving as a labelled projection.** Every routed dispatch records the model that actually served (a real ADR-0118 measurement), the router rationale (dial setting + the exact eval row that authorized it), and a **projected saving**. The saving is a *projection*, not a measurement, and the surface must label it as such: input tokens transfer to the counterfactual Static model, but the Static model's **output tokens are unknowable** for a request it never served — different models produce different-length answers. So `projected_saving = default_cost_est − served_cost`, where `default_cost_est` prices the real input tokens plus an **estimated** output-token count for the Static model (the estimator — e.g. the skill's historical mean output tokens on that model, from its own eval and prior-serve history — is recorded alongside so the number is reconstructable, not magic). This keeps the audit chain honest — a downgrade still traces to the exact eval row that authorized it — without overselling a projection as metered fact. The costs surface shows "projected saving," never a bare "saving."

## Open design question — RESOLVED (issue #443, built as #500/Slice 1 + #504/Slice 2)

**Resolution:** (b), Classify-to-skill first, is now fully implemented, built on (a)'s plumbing. Slice 1 (#500) shipped (a) alone — no classifier, most-conservative dial among the agent's enabled skills, failing toward Static — which fully solves single-skill agents (most-conservative == that one skill's dial) and lands every plumbing piece (b) also needs. Slice 2 (#504) adds the actual classify step: the concierge broker classifies a brokered request to one primary skill among the target agent's enabled skills (a free deterministic shortcut when the agent has exactly one; one cheap metered LLM call, source=concierge, otherwise), proposes it as `primary_skill_id` on `/v1/interact`, and the gateway RE-VERIFIES the hint against the agent's actual enabled skills before ever trusting it (`verifyPrimarySkillHint`, services/gateway/main.go) — a missing, foreign, or stale hint degrades silently to (a)'s conservative rule, never an error. A verified hint narrows `resolveSkillRoutingTier` to that one skill's own dial + derivation, bypassing the conservative veto a Static/unproven sibling skill would otherwise impose — this is what makes "skill as the unit" real for multi-skill agents, per this section's own precondition below. The dispatch trace's `routing_dial` now distinguishes `pre_classify:classified` (a verified hint won) from `pre_classify:conservative` (the fallback rule won), so a bad downgrade is attributable to the classifier vs the conservative rule. `TestEmitLLMUsage_TripwireTraceMatchesProvingSkillAndEval` (services/gateway/skill_routing_test.go) asserts a routed dispatch's emitted `llm.usage` event carries `routed_skill_id`/`routing_eval_id` tracing to the exact skill + `skill_evals` row that authorized it, and `TestResolveLLM_VerifiedHintRoutesOnClassifiedSkillAlone` extends it to the classified case specifically.

Option (c), Bind invocation to a primary skill, was not needed — (b) on (a)'s plumbing fully resolves the design question without tightening the agent-invocation model itself.

**A request does not arrive labeled with a skill.** Skills are injected context (ADR-0062); an agent may carry several, and dispatch happens at the agent/request level. The per-skill dial cannot apply until a request resolves to a policy. Three candidate resolutions were considered:

- **(a) Resolve from the agent's skill set** — take the most conservative dial among the skills the agent carries. Simplest; may over-pin.
- **(b) Classify-to-skill first** — the concierge already does intent-routing; extend it to bind a request to a primary skill, then apply that skill's dial.
- **(c) Bind invocation to a primary skill** — tighten the model so an agent-invocation *is* a skill invocation.

This is not a peripheral detail — it is the unit-of-design choice itself. **Only (b)/(c) make "skill as the unit" real.** Option (a) quietly degrades the whole design to a *per-agent* dial: because a single eval-less skill on the agent forces the most-conservative setting to Static, and most skills today have no evals, (a) would pin nearly every agent forever and reduce all of §1–§2's per-skill machinery to scaffolding for a simpler per-agent design. If (a) is what turns out to be buildable, this ADR is the wrong shape and the real decision belongs in a smaller per-agent-routing ADR that supersedes this one. (b)/(c) are therefore not just "harder options" — they are the precondition for this ADR being the right one.

## Consequences

**Positive**
- Turns our metering trail (ADR-0118) into a product: the platform finds money on the table and *shows its work*.
- Defensible automatic lever no generic router can match — a downgrade is backed by the skill's *own* evals, not a third-party difficulty guess.
- Portable proving (platform-pays-once) amortizes eval spend across every consumer of a skill, the same economics as the skill itself.
- Consent-gated, so it never spends a Partner's reputation without their say — the trust model stays intact.

**Costs / deferred**
- Cascade/escalate (§1) needs a verifier to judge a "weak answer" — not designed here; the medium Pre-classify tier is the first shippable rung.
- Eval suites must exist and be trustworthy for a skill to be routable at all — a skill with no evals is permanently Static. This is intentional pressure toward the medallion (ADR-0133), not a bug.
- **Goodhart pressure — this promotes eval suites from a quality *signal* to a financial *authorization gate*.** Once a suite decides whether real money is routed to a cheap model, its own quality matters far more than the medallion enforces today, where starter suites are thin. A weak or gamed suite becomes a licence to downgrade. Making suites a routing gate therefore raises the required suite-quality bar above ADR-0133's current floor — a gap that must close before Pre-classify ships, not after.
- Under BYOK the saving accrues to whichever key-source served (ADR-0118 markup), so "who benefits" and "who bears the sweep" (§5) can differ across collectives — the reason §5 is configurable rather than fixed.

## Supersession / portability contract

The Static default (§1) is the retirement path: if this whole mechanism is abandoned, every skill reverts to its pinned model with zero migration — routing is purely additive over ADR-0151's resolution chain. A future ADR that changes the *proving* mechanism (e.g. LLM-judge difficulty scoring instead of full eval sweeps) supersedes §2 only, leaving the suggestion/consent flow (§4) and cost-bearer policy (§5) intact.
