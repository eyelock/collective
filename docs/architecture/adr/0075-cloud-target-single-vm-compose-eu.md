# ADR-0075: Cloud target — single VM + docker-compose on an EU-domiciled provider (Hetzner)

**Status:** Accepted (superseded in part by 0103 — the single-VM-*per-collective* framing; the one-box compose-behind-Caddy shape and the Hetzner-for-EU preference stand)
**Implementation:** Implemented — the single-box compose stack behind Caddy is implemented per ADR-0083's jurisdiction-chooses amendment.
**Date:** 2026-06-04
**Supersedes:** ADR-0008 (cloud target deferred)
**Superseded by:** ADR-0103 **in part** (deployment unit becomes an *installation* hosting N collectives, not a VM per collective)

## Context

ADR-0008 deferred the cloud choice until "a founding Partner asks for a hosted deployment, OR
we need to onboard non-developer Partners, OR we want to run multiple collectives." Phase 5
("Make it live") meets the second trigger: the exit signal is a real person
completing Priya's journey on a hosted URL. Access is
invitation-only, with a single collective.

The stack to deploy: 6 Go services + Postgres + Keycloak + web + concierge, compose-orchestrated,
with a single-host Postgres outbox→logger→meter timing chain. Track A just verified the EU AI
Act / GDPR compliance flows (FR74–76); the deployment must not undercut that story.

The B0 spike evaluated three
candidates — single VM + compose (EU provider), PaaS (Fly.io/Render/Railway), hyperscaler EU
region (AWS/GCP) — against nine ordered criteria: EU residency, operational burden, dev/prod
parity, Postgres PITR, Keycloak hosting, secrets injection, cost at this scale, headroom
(D1 execution sandbox, future FR70 multi-collective), exit cost.

## Decision

**Collective deploys to a single Hetzner dedicated-vCPU VM running the docker-compose stack
behind Caddy.**

- **Provider: Hetzner** (EU-domiciled, outside US CLOUD Act reach). DigitalOcean is excluded —
  US-parented, which fails the residency criterion the compliance story rests on. OVH is the
  recorded runner-up; switch trigger: if B6 concludes first-party managed Postgres under one
  roof outweighs Hetzner's cost advantage.
- **VM: CCX13** (2 vCPU / 8 GB) to build on; size up to **CCX23** (4 vCPU / 16 GB) before wider use. The 8-container stack fits one box; the outbox→logger→meter
  chain stays single-host, preserving the timing assumptions baked into the code.
- **Reverse proxy: Caddy** — automatic HTTPS, two-line config, smallest operator surface for a
  fixed 8-service fleet.
- **Deploy unit: the compose file**, captured as IaC from day one (B2) — no hand-built servers.
  The incident playbook is "redeploy the previous tag" (B7), which this target makes
  literally true.
- **Postgres hosting (managed Ubicloud/OVH vs on-box pgBackRest/WAL-G) is decided in B6**, with
  the constraint that either choice must prove a tested restore before any real Partner data
  lands (a launch invariant). Hetzner has no first-party managed PG; this is the target's one
  real gap and B6 exists to close it.
- **Secrets injection (env-file / Docker secrets / SOPS-age) is decided in B1**, kept
  target-portable by design.
- **D1 sandbox posture:** gVisor + seccomp on the shared VM now (Hetzner Cloud VMs lack nested
  virtualization); a Hetzner dedicated bare-metal server with full KVM is held in reserve if
  micro-VM isolation (Firecracker/Kata) is later required. Headroom staged, not foreclosed.

## Alternatives considered

- **PaaS (Fly.io/Render/Railway)** — weakest fit for this stack: US data controller (residency),
  8 separate manifests + cross-machine outbox chain (parity), no isolation primitives for D1
  (headroom). Its genuine wins — managed restarts, first-class secrets — are reached here with
  one Caddyfile and B1's store.
- **Hyperscaler EU region (AWS/GCP)** — wins managed-PG PITR and first-class secrets, at 3–4×
  the IaC surface, several times the cost, worst exit cost, and a
  US parent behind the EU postcode. Would be revisited only if EU *sovereign-cloud certification*
  beyond GDPR or FR70-scale multi-collective + 1K-agent load testing entered scope — both
  explicitly out of Phase 5.

## Consequences

- B2 (IaC + CD), B3 (TLS/domain/email), B6 (backups), B7 (operations floor) are unblocked and
  written against this target.
- NFR6 (encryption in transit) closes via Caddy TLS + `sslmode=require`; NFR18/30/32 become
  measurable on real infra at this scale only — load validation beyond that is deliberately
  not claimed.
- FR70 multi-collective stays open: one box per collective or compose-project namespacing on a
  bigger box — neither path is foreclosed.
- Exit cost is the lowest available: the deploy artifact is a compose file; any future move is a
  lift-and-shift, not a re-platform.
