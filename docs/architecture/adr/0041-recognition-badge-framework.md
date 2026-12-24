# ADR-0041: Recognition badge framework

**Status:** Accepted
**Implementation:** Implemented — gateway `GET /v1/me/recognition` exposes caller-scoped signals; web `/recognition` composes them (with registry publications + meter owner usage) into badges. Untracked badges render "not yet tracked".
**Date:** 2026-05-25
**Supersedes:** —
**Superseded by:** —

## Context

FR52 asks Partners to see "data-driven recognition metrics derived from interaction data", in three categories — **Capability**, **Community**, **Builder** — plus **milestone levels**. The PRD is emphatic about *how*: *"Recognition is a byproduct of existing metering data, not a standalone feature."*

That framing is the binding constraint. An audit of the data behind each named signal:

| Category | Named signal | Data source today |
|---|---|---|
| Capability | published agents | ✅ registry `agent_publications` (`marketplace.json`) |
| Capability | training completions, multi-domain skills | ❌ no completion record; agents carry no domain/skill tag |
| Community | questions answered | ✅ `questions.status='answered'` (no count read existed) |
| Community | reviews / participated | ✅ `review_threads` (caller is asker or target) |
| Community | "most helpful", mentored | ❌ no rating / helpfulness / mentorship signal anywhere |
| Builder | templates, walkthroughs, workflows, governance, code | ❌ none modelled |
| Milestone | overall progression | ✅ onboarding level 0–3 (already computed) |

Most Builder/Community-helpfulness signals **have no data source**. Honouring the PRD's "byproduct, not a feature" rule means we must *not* invent tracking to populate them.

## Decision

1. **A badge framework, populated only by signals that already exist.** Badges with a real source are computed and tier-graded; badges without one are rendered **"not yet tracked"** with a one-line note on what they're waiting for. Nothing fabricates a metric.

2. **Recognition adds no new behavioural tracking — only reads.** The only backend addition is a read-only count (`CountAnsweredByPartner`) and reuse of existing reads (onboarding level, review list, publications, owner usage). No new event, table, or write path is introduced to *earn* a badge.

3. **Signals are composed at the web edge; the gateway owns only its own.** `GET /v1/me/recognition` (gateway, caller-scoped from the JWT) returns the gateway-owned signals — onboarding level, answered-question count, reviews participated/resolved. The web `/recognition` handler combines that with registry publications and the meter's `group_by=owner` usage, then computes tiers and milestone. Badge-tier logic lives in the handler (pure, unit-tested), not in a service.

4. **Tiers are simple ascending thresholds** (Bronze/Silver/Gold), milestone is the onboarding ladder (Getting started → Workspace founder → Agent author → Published Partner). The exact thresholds are product copy, kept in one place in the handler and catalogued here.

5. **The catalogue is the contract for what lights up later.** Each untracked badge names its data-gate: multi-domain skills → an agent domain tag; "most helpful"/mentor → a helpfulness signal; Builder → contributed-artifact tracking. When those land, the badge flips from "not yet tracked" to graded with no UI rework.

## Consequences

- **FR52 ships honestly.** Partners see real recognition for real activity, and a transparent "not yet" for the rest — which doubles as a roadmap, rather than a hollow or fabricated badge wall.
- **Privacy by construction.** `/v1/me/recognition` is identity-from-token; a Partner can't read or fabricate another's standing. No leaderboard, no cross-Partner exposure.
- **Cheap to extend.** New signals plug into the same composition + tier helpers; the catalogue here tracks the backlog.
- **Composition lives in the web.** That keeps the badge logic where the diff-coverage gate measures it and avoids a bespoke "recognition service", but it does mean the CLI's `collective recognition` sees only the gateway-owned signals (not published-agents / interactions-served, which the web composes). Acceptable: the CLI surfaces the core signals; the full badge view is the web's job.
- **Not gamification.** Thresholds are recognition, not score-maximising incentives; there's no ranking or reward loop. If that's ever wanted it's a separate, deliberate decision.

## Alternatives considered

- **Invent tracking now** (a `badges`/`achievements` table, mentorship flags, artifact registry) to fill all three categories. Rejected — directly violates the PRD's "byproduct, not a standalone feature", and would add write paths and schema for signals no other feature needs yet.
- **Hide categories that have no data.** Rejected — showing "not yet tracked" is more honest and communicates the intended shape of recognition; hiding them would misrepresent FR52 as fully delivered.
- **Compute everything in the gateway** and return finished badges. Rejected — the gateway doesn't own registry publications or meter usage; composing across services is the web's existing role (cf. `/gaps`, `/billing`), and it keeps tier logic unit-testable at the edge.
- **A dedicated recognition service.** Rejected as premature — recognition is a read-time composition of existing data, not a system needing its own state or lifecycle.

## References

- PRD **FR52** (recognition metrics), Phase 3 #5
- [ADR-0040 — engagement-level on the usage aggregate + per-agent analytics](./0040-usage-aggregate-engagement-level-and-per-agent-analytics.md) — the FR73 sibling; supplies the owner rollup recognition reuses
- [ADR-0031 — service-to-service auth hardening](./0031-service-trust-boundary-and-auth-model.md) — caller-from-token scoping
- Tutorial: [`docs/feature-reference/recognition-dashboards.md`](../../feature-reference/recognition-dashboards.md)
