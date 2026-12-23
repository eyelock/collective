# ADR-0008: Cloud target deferred

## Status

Superseded by [ADR-0075](./0075-cloud-target-single-vm-compose-eu.md) — 2026-06-04
(originally Accepted — 2026-05-19)

## Context

A typical platform decision early-on is "which cloud?" — AWS, GCP, Azure, Fly.io, Render, self-hosted Kubernetes. The choice cascades into IaC tooling, secret management, observability stack, and CI/CD.

For Collective Phase 1, the deciders observed:

- The local-first dev posture (ADR-0007) means we can exercise the whole platform without cloud.
- Choosing a cloud commits to tooling that won't be revisited cheaply later.

## Decision

**Cloud target is explicitly deferred** until we have something worth deploying.

- No `terraform/` or equivalent in the Phase 1 repo (despite YNH having one as reference).
- No production secrets management — dev uses Keycloak-issued credentials only.
- No CI deploy job — CI runs tests, that's it.
- Cloud decision will be made when:
  1. A founding Partner asks for a hosted deployment, OR
  2. We need to onboard non-developer Partners (Phase 2 Wave 3 onboarding), OR
  3. We want to run multiple collectives where deployment-per-collective makes sense.

When the time comes, we'll write a new ADR proposing the target (this ADR is then superseded with `Supersedes ADR-0008`).

## Consequences

**Positive:**
- No premature commitment to tooling that's hard to back out of.
- All energy goes to product surface in Phase 1 and Phase 2.
- The first cloud deployment will be informed by *actual* Partner needs, not speculation.

**Negative:**
- "Deploy" is not a one-click operation today; when we want to demo to a Partner or a stakeholder over the internet, we have to set something up bespoke.
- Some architectural decisions might benefit from cloud-shaped feedback we don't have yet.

## Alternatives considered

- **Pick a cloud now (e.g. Fly.io for simplicity).** Easy to defer the cost; harder to defer the decision once made.
- **Self-host on a single VPS.** Cheap and educational; not useful for Phase 2 Wave 3 onboarding scale.

## References

- ADR-0007 (Local-first development)
- PRD §"Phase boundaries"
