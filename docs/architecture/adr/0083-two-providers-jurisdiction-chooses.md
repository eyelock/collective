# ADR-0083: Two providers, jurisdiction chooses — AWS joins Hetzner under one module contract

**Status:** Accepted
**Implementation:** Implemented — both provider modules built under the ADR-0076 contract (`infra/terraform/providers/aws`, `infra/terraform/providers/hetzner`); AWS is the drill proving ground.
**Date:** 2026-06-05
**Builds on:** ADR-0075 (cloud target), ADR-0076 (provider-is-a-detail)
**Supersedes:** — (amends ADR-0075's single-provider posture; Hetzner remains the EU-sovereign default)

## Context

ADR-0075 chose Hetzner on EU sovereignty grounds and named AWS the revisit-trigger option.
Two things matured the question. AWS became readily available. And FR70 turned out to
need more: collectives will carry **jurisdictional residency constraints**, so the
platform's deployment story must place a collective's stack in a provider/region chosen by
its regulatory home, not by a single global default.

## Decision

- The ADR-0076 module contract gains its first two implementations: **aws** (also serves as the slice-2 fulfilment and the drill's proving ground)
  and **hetzner** (remains the **default for EU-sovereign
  collectives** — AWS EU regions stay US-parented under the CLOUD Act, and that criterion
  is unchanged).
- **Deployment-per-collective, provider-per-jurisdiction** is recorded as FR70's intended
  shape: one stack (box, DB, realm, domain) per collective, placed by residency; provisioning
  a collective = module apply + realm import + realm-init + seed + DNS — the chain B2/B4/B5
  already built, awaiting only a wrapper and the FR70 design session.
- In-database multi-tenancy (ADR-0014, the applied ADR-0067 composite-FK net — 97
  relationships, zero cross-tenant anomalies on preflight) becomes **defense-in-depth**
  beneath stack-per-collective isolation, not the primary wall.
- The provider for each collective is chosen at deployment time, not implied by
  module availability.

## Multi-tenant audit (the "is it bottomed out" record)

**Isolation: proven** — collective_id scoping everywhere, registry-checked RBAC, composite
FKs applied + preflight-gated. **Lifecycle: open** — FR70 provisioning does not exist; one
Keycloak realm serves one collective; collective resolution is JWT-claim-based with no
hostname/routing layer; per-collective config, domains, and billing are unbuilt.
Stack-per-collective dissolves the realm/routing/config gaps rather than requiring them
solved in-app; the FR70 session designs the provisioning wrapper.

## Consequences

- The portability drill becomes the cross-provider conformance test: any module
  implementation that passes the drill is a valid home for a collective.
- Cost reality recorded: single-box AWS costs several times what Hetzner does; sovereignty,
  not cost, is the differentiator that keeps Hetzner default for EU.
- No federation, no cross-collective anything — unchanged, post-FR70.
