# ADR-0103: Collective Installation Model

**Status:** Accepted
**Implementation:** Implemented — phases 0–4 shipped in #207 (`provision-collective` subcommand in `tools/provision-partner`, `realm-template-prod.json` + `gen-realms.sh`, per-collective Caddy host blocks, web host→realm resolver); fresh-box deploy fixes in #211/#213; multi-collective installation shipped in v0.5.x.
**Date:** 2026-06-11
**Supersedes:** ADR-0075 (single-VM framing; the Hetzner-for-EU preference is retained)
**Refines:** ADR-0083 (provider abstraction extended to installation concept)

## Context

ADR-0075 chose a single Hetzner VM running docker-compose for Phase 5, scoped to one
collective with invitation-only access. It left FR70 (multi-collective) open with
"one box per collective or compose-project namespacing."

We are now building the deployment infrastructure. Two things are true simultaneously:

- Some collectives will have EU data residency requirements (GDPR, EU AI Act). Their data
  must stay on EU-domiciled infrastructure.
- Running a separate VM per collective is expensive and operationally unsustainable.

The application data model already handles multi-tenancy (`collective_id` on every table,
ADR-0014). The deployment model should match. One Keycloak instance natively supports
multiple realms. The signing/member-token plane (ADR-0071) already carries `collective_id`
as a per-mint claim — one shared signing key works for all collectives.

## Decision

The unit of deployment is an *installation*, not a collective.

An installation:
- Hosts one or more collectives (multi-tenant)
- Has a jurisdiction (e.g. EU, US) determined by where it runs — this enforces data residency
- Runs on any supported provider (Hetzner, AWS, bare metal) — provider choice is an operator
  decision
- Has a base domain (e.g. `collectives.eyelock.net`); each collective gets a subdomain
  (`c0.collectives.eyelock.net`)
- Contains one shared Postgres (collective_id-scoped — already the case, ADR-0014)
- Contains one shared Keycloak with one realm per collective
- Contains one shared app stack (gateway, registry, notifier, web, concierge — all already
  collective_id-aware at the query layer)
- Contains one Caddy with per-collective hostname routing

A collective is a *tenant within an installation*, provisioned by an operator via
`provision-*` tooling — NOT Terraform. Provisioning creates: a Keycloak realm, a DNS
record, a Caddy route entry, and a `collectives` row.

### Jurisdiction and provider

- EU-resident collectives → Hetzner (EU-domiciled, outside US CLOUD Act reach) —
  ADR-0075's Hetzner preference is retained for this case
- Non-EU collectives → any provider (AWS, Hetzner, bare metal)
- An operator running collectives with mixed residency needs stands up separate installations
  in the appropriate jurisdictions

### What this does not decide

- Federation between installations (can members across installations interact?) — deferred
- Scale beyond a single VM (load balancing, managed Postgres) — deferred to 0.6.0
- Pricing model for hosting multiple collectives — deferred

## Consequences

- One VM hosts tens of collectives at small scale. Adding a collective is tooling,
  not infrastructure.
- EU residency is enforced at the installation level, not the collective level.
- The gateway OIDC validation must become multi-realm aware (ADR-0104 — hard gate before a
  second collective activates).
- `provision-partner realm-init` and the new `provision-collective` subcommand handle
  collective provisioning.
- ADR-0075's Hetzner preference is retained for EU installations. AWS is valid for non-EU
  installations.
- ADR-0101 (SSM secrets) applies to AWS installations only; Hetzner installations use a
  different secret source (to be decided in a future ADR).

## Alternatives considered

- **One VM per collective (the ADR-0075 path):** Operationally unsustainable; does not
  satisfy the multi-tenant goal; adding each collective is infrastructure, not config.
- **Per-collective compose projects on one box:** Doubles resource usage; no shared app
  stack; still requires the identity-layer multi-realm work, so it is the same effort with
  worse architecture.

## References

- ADR-0014 (collective_id scoping)
- ADR-0071 (signing/call tokens — already collective-agnostic)
- ADR-0075 (superseded single-VM framing; Hetzner-for-EU preference retained)
- ADR-0083 (provider abstraction)
- ADR-0104 (multi-realm OIDC — the implementation gate)
