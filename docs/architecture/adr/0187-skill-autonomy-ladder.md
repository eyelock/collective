# ADR-0187: The skill autonomy ladder — per-deployment tiers earned on evidence from real work

**Status:** Proposed
**Implementation:** Not started — design-only
**Date:** 2026-10-27
**Builds on:** ADR-0186 (immutable skill versions — tiers attach to a version), ADR-0074 (handling dial + transition log), ADR-0054 (approval gate), ADR-0133 / 0140 / 0146 / 0156 (medallion evals + LLM judge), ADR-0159 (per-skill dial, evidence-bound consent; slice 2 / PR #711 classify-to-primary-skill), ADR-0160 (drafting layer), ADR-0170 / 0171 (confirm-gated Concierge action tools + the never-build list), ADR-0175 (collective settings store), ADR-0055 / 0056 / 0057 (data rights, consent, deletion), ADR-0158 (capture-from-use)
**Relates:** ADR-0184 (budget caps — §8 refines refusal behaviour for ladder-governed asks), ADR-0034 (demand signals — the unmatched-demand sibling of this evidence stream)

---

## Context

The platform already has most of the parts of a graduated-autonomy system, scattered across decisions that do not know about each other:

- **Who handles an ask** is a dial (ADR-0074), but it is set by the *flow* (question vs assistant), not earned.
- **Pre-invocation approval** exists (ADR-0054), but it is per *agent*, all-or-nothing.
- **Medallions** grade a skill (ADR-0133 ladder), but on author-written cases, pass/fail, every failure weighted equally — and a grade grants nothing.
- **Per-skill policy** exists for model routing (ADR-0159), with the right consent shape — suggest, bind consent to evidence, revert when evidence goes stale — and a classifier that binds an ask to one skill (PR #711).
- **Drafting for human release** is designed (ADR-0160) but not built; **confirm-gated writes** are built (ADR-0170/0171) with a standing never-build list.

What is missing is the thing that ties them together: **for each kind of work, how far is the agent trusted to act alone, and what evidence earned that trust?** Without it, a Partner's only choices are "my agent answers everything" or "my agent answers nothing", and evals measure skills without ever changing what they are allowed to do.

## Decision

**The skill is the unit of work. Each deployment of a skill version on an agent sits on a five-tier ladder. It climbs only on evidence — primarily evidence gathered silently from the owner's own real work — and every promotion is approved by named people. Evidence is portable; trust is local.**

### 1. The tiers

| Tier | Behaviour | Existing mechanism it reuses |
|---|---|---|
| `off` | A human handles the ask; the skill is not invoked for it | `question` engagement |
| `shadow` | A human handles it; the agent answers silently in parallel, for scoring only — never shown to the asker | new |
| `assist` | The agent drafts; the owner reviews and releases | ADR-0160 §2 drafting layer |
| `contain` | The agent answers the asker directly | `assistant` engagement |
| `transact` | The agent may propose state-changing actions, executed only through confirm-gated tools | ADR-0170 / 0171; never-build list applies absolutely |

**Default-closed:** every new deployment, every marketplace install and every newly classified skill starts at `off`. Nothing reaches `shadow` without the owner enabling it, because shadow runs spend tokens.

### 2. Tiers are per deployment; evidence is portable

A tier row is keyed on **(agent, skill, skill version)** — the owner follows from the agent. Every tier change is a transition in the ADR-0074 shape `{at, from → to, actor_kind, actor_id, reason, evidence_ref}`.

Evidence is keyed on the version's plaintext `content_hash` (ADR-0186 §3), so it travels with a skill copied through the marketplace: an install arrives at `off` but carries the source's evidence, and the Concierge may offer "this version passed on 400 cases elsewhere — start at shadow?". **Imported evidence can inform a suggestion; it can never itself promote.** Promotion is always signed off locally (§6).

A new version does not inherit its predecessor's tier. While v3 serves live at `contain`, v4 builds its own evidence as a draft (shadowing both the human *and* the live version); switching live is the owner-approved act of ADR-0186 §4, and the new version takes the tier its own evidence supports.

### 3. Routing an ask to a skill

Adopt ADR-0159 slice 2 (PR #711): the Concierge classifies an ask to a primary skill, the gateway verifies the hint against the agent's enabled skills, and **single-skill agents skip the classifier**. Two additions:

- **Below a confidence floor the ask is `off`** — a human handles it. An unverifiable or missing hint is likewise `off`, not "most conservative tier among siblings".
- **Routing errors and skill errors are scored separately.** A misroute is evidence against the classifier, never against the skill it was sent to. The classifier earns trust on the same shadow data (§4) as the skills do.

### 4. Evidence sources

1. **Live shadow** (primary). Every `question` the owner answers, and every owner step-in on an agent answer (ADR-0074), yields a pair: the human's answer and the shadow answer. Step-ins are the strongest signal — a recorded correction.
2. **Replay of history.** The skill is run against past human-answered cases, offline. In order of build: the collective's own answered questions (already in `interactions`); uploaded exports; integration backfill through the channel adapters (which are event-driven today and gain a read-history mode per adapter).
3. **Authored evals** — the existing medallion suites — remain, as the floor (Bronze is the prerequisite for `shadow`).

**Replay rules (non-negotiable for this ADR, not a follow-up):** third-party content passes through ADR-0055/0056/0057 consent and data rights and is redacted before storage; replayed cases are eval material only and never displayed outside the owner's evidence view; a held-out split is kept so cases used by capture-from-use (ADR-0158) never also grade the skill; the replay is quoted and confirmed before it spends (ADR-0159 §5 `partner_confirm` shape), and counts against budgets (ADR-0184).

**Replayed evidence can promote at most to `assist`.** `contain` and above require a minimum number of **live** shadow cases on the current version, because history drifts.

### 5. Errors are weighted by consequence, rated in the flow

Partners are never asked to define severity in the abstract. Where a shadow answer diverges from the human's, or the owner steps in, the owner sees both and answers one question — **"If someone had acted on this answer, what would have happened?"**:

- *Nothing much — I'd just word it differently* → `minor`
- *They'd have to come back or redo something* → `material`
- *They could lose money, be harmed, or break a rule* → `harmful`

The LLM judge proposes a severity on every divergence; the owner confirms or corrects with one tap. **Judge–owner agreement is tracked per deployment**; once it holds above a threshold (default 90%) the owner is asked only on a sample. At authoring time one question — "What is the worst thing that could happen if this gets it wrong?" — with a Concierge-suggested answer, sets a per-skill **precision/recall bias** and tells the judge what counts as `harmful`.

Weights live in collective settings (defaults 1 / 10 / 100). **Promotion compares the agent's weighted error cost with the human baseline on the same cases**, over a minimum case count — not raw agreement. **Any `harmful` error in the evaluation window blocks promotion beyond `assist`**, regardless of the average.

### 6. Promotion approvals — configurable, with defaults

| Promotion | Partner-owned agent | Collective-owned agent |
|---|---|---|
| → `shadow` / `assist` | Owner | Collective admin |
| → `contain` | Owner + collective admin | Collective admin |
| → `transact` | Owner + collective admin | Collective admin |

All of this is per-collective configuration in the ADR-0175 settings store, plus a **collective ceiling tier** ("nothing in this collective goes beyond `assist`"). The never-build list (ADR-0170 §4) sits above all configuration. The Concierge proposes promotions with their evidence; **nothing promotes automatically**. Consent is bound to the evidence row that justified it (ADR-0159 §4): if that evidence goes stale, the consent lapses.

### 7. Demotion is automatic

A deployment drops — logged as a `system` transition with its reason, owner notified (ADR-0122) — on: a Gold regression/drift alert for its version (ADR-0146); a `harmful` error rated at `contain` or `transact` (drop to `assist`); the routed model being retired (ADR-0149); the collective ceiling being lowered. Demotion never needs approval; re-promotion always does.

### 8. Budget exhaustion degrades to `off`

For a ladder-governed ask, an exhausted budget (ADR-0184) routes the ask to the human rather than returning an error: the asker still gets an answer, from a person. This narrows ADR-0184 §3's fail-honest refusal to asks with no human fallback.

### 9. Relationship to the existing levels and gates

The engagement levels become what the tiers *render as*; they are not replaced. ADR-0054's `requires_approval` remains an agent-wide override that caps every deployment on that agent at `assist`. ADR-0160 §2's drafting layer is built as the `assist` tier rather than as a separate per-user dial.

## Slices

- **S0** — ADR-0186 (versions). Prerequisite.
- **S1** — tier rows + transitions; `off`/`shadow` only; live shadow on `question` answers and step-ins; the one-tap rating; judge-proposed severity; evidence view. Spends nothing until an owner enables shadow.
- **S2** — `assist` (drafting + release); promotion proposals and approvals; collective settings + ceiling.
- **S3** — replay of the collective's own history.
- **S4** — `contain`: live-shadow minimum, weighted-cost comparison, harmful hard gate, automatic demotion.
- **S5** — uploads and per-adapter history backfill.
- **S6** — `transact` through ADR-0170 tools.

## Surfaces — the definition of done

Gateway `/v1/interact` dispatch (tier lookup after classification), Concierge broker + classifier, the question inbox (shadow capture), the ask view (step-in capture), owner evidence + rating UI, skill editor (version tiers), collective settings, notifications (promotion proposals, demotions), metering (shadow runs are metered and attributed like any run; ADR-0117/0118), CLI, E2E tutorial chapters per slice.

## Tripwires

- Every `contain` or `transact` dispatch records the tier row and the approval transition that authorised it; a test asserts a dispatch at those tiers with no authorising transition is impossible.
- Integrity sentinel: every answered question on a shadow-enabled deployment has either a shadow row or a recorded skip reason (ADR-0129 pattern).
- A test that a shadow answer can never be delivered to the asker.

## Open questions

- **Shadow cost bearer** — default proposed: resolves like any run of that agent (ADR-0119), capped per deployment, quoted when the owner enables it. To confirm in S1.
- **Minimum live case count** for `contain`, and whether it scales with the precision/recall bias.
- **Reviews and forum replies** as shadow sources — deferred until question-based shadow proves the shape.

## Rejected alternatives

- **Tier on the skill itself, travelling with it.** Someone else's promotion would grant autonomy inside your agent.
- **Most-conservative tier across an agent's skills.** One unproven skill pins the whole agent at `off`; per-skill tiers would be scaffolding for a per-agent switch (the same argument as ADR-0159's open question).
- **Dollar-valued error costs entered by Partners.** Nobody can price "a wrong answer about X" in advance; consequence-phrased ratings on real cases are answerable, and the weights stay a collective-level default.
- **Auto-promotion on passing evidence.** Promotion stakes the owner's reputation; consent stays human, as in ADR-0159 §4.
