# ADR-0039: Policy stays hand-rolled in-code; `policy/` deferred

**Status:** Accepted
**Implementation:** N/A — this records a deliberate *non-build*. Closes the open question left by `policy/README.md`.
**Date:** 2026-05-25
**Supersedes:** —
**Superseded by:** —

## Context

`policy/` has been a README-only placeholder since Phase 1: "*Shared policy bundle — access-control rules, engagement-spectrum classification, risk classification — that every service references through a common library… Decision deferred until the first non-trivial policy rule exists.*" The candidates noted were OPA + Rego, Casbin, or hand-rolled.

That deferral has gone stale: non-trivial access rules now exist and are **hand-rolled in code** —
- RBAC checks permission *slugs*, never role slugs (ADR-0015);
- services enforce RBAC by **asking the registry**, not by reading `role_assignments` locally (ADR-0037);
- `collective.admin` gates billing distribution (ADR-0033).

So the "first non-trivial rule" trigger has arrived, but we kept building in-code without recording the choice. Left unrecorded, `policy/` is an unmade decision sitting in the tree, not a deliberate deferral.

## Decision

**Keep authorization hand-rolled in Go, enforced through the registry (ADR-0037), and leave `policy/` an empty placeholder for now.** Do *not* adopt OPA/Rego or Casbin at this stage.

Rationale: the current policy surface is small and well-served by permission-slug checks centralised in the registry. A policy engine (OPA/Casbin) buys language-neutral, externally-authored rules and a dedicated evaluation surface — value that only materialises when (a) rules are authored by non-engineers, (b) multiple languages need to evaluate the same rules, or (c) the rule set outgrows what's legible in Go. None of these hold yet; adopting an engine now is operational weight for no current payoff.

**Revisit trigger (write the superseding ADR when any holds):**
1. A policy rule must be evaluated by both the Go services *and* the TypeScript concierge (or a Partner-hosted runtime) from one shared definition.
2. Risk/engagement-spectrum classification (PRD) needs rules editable without a deploy.
3. The in-code authorization branches sprawl past easy review.

When triggered, `policy/` becomes the home for the shared bundle; until then it stays empty.

## Consequences

- **Positive:** the unmade decision is now made and recorded; no premature dependency on a policy engine; authorization stays in one reviewable place (registry, ADR-0037).
- **Negative / watch:** authorization logic is spread across Go handlers rather than a single declarative bundle — acceptable at today's surface, but the revisit triggers exist precisely because this stops scaling. Cross-service rule duplication (Go vs concierge) is the canary.
- `policy/README.md` should be updated to point at this ADR instead of listing the decision as open. (Follow-up doc tidy.)

## Alternatives considered

1. **Adopt OPA + Rego now** — most powerful + language-neutral, but operationally heavy (sidecar/bundle distribution, Rego authoring) for a rule set that's currently a handful of permission-slug checks. Premature.
2. **Adopt Casbin now** — Go-native, lighter than OPA, but still a model/policy abstraction over what is today a few `if` checks. Premature.
3. **Delete `policy/` entirely** — rejected: the placeholder + this ADR together signal "intended home, deliberately empty," which is more useful than erasing the design intent (cf. `services/auth`, which we *did* delete because its purpose had already moved to `libs/auth`).

## References

- ADR-0015 — RBAC checks permission slugs, not role slugs
- ADR-0037 — services enforce RBAC via the registry, not local `role_assignments`
- ADR-0033 — `collective.admin` billing RBAC
- `policy/README.md`
