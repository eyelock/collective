# ADR-0076: IaC + CD pipeline — provider-is-a-detail, tag-driven deploy, portability by drill

**Status:** Accepted
**Implementation:** Partial — the pipeline is the deploy path: per-service Dockerfiles + GHCR push (#140/#141), OpenTofu module contract + AWS provider (#160, ADR-0083), pgBackRest fulls/WAL/PITR (#200). The cross-provider portability drill is outstanding.
**Date:** 2026-06-04
**Supersedes:** —
**Builds on:** ADR-0075 (cloud target), ADR-0053 (goose migrations)

## Context

ADR-0075 chose the deployment shape: a single VM running the compose stack behind Caddy, EU,
Hetzner as the current provider. B2 (Phase 5 plan) must now make that real, and the starting
point is further back than "write a deploy workflow": the repo has **zero Dockerfiles** — every
app service runs as `go run`/`tsx` under mprocs — and CI is test-only. Tag-driven release
automation already exists and is the repo's release model.

Two open sub-decisions from ADR-0075 land here: the secrets *injection interface* (mechanism is
B1's) and Postgres hosting (was deferred to B6; the design session resolved it — see below).

The governing concern from the design session: **how much should the deployment be coupled to
any one provider?** The runtime (images + compose) is inherently portable; the only
provider-shaped residue is "give me a box", DNS, and an S3-compatible bucket.

## Decision

### Principle: provider is a detail

The provider-specific surface is confined to one **thin OpenTofu module** with a documented
contract — *provides: a Linux VM with Docker (via cloud-init), a firewall, a DNS zone, an
S3-compatible bucket*. Everything above that line (images, compose file, Caddy, deploy
workflow, backups) is provider-blind. No provider-managed services in the application path.
Hetzner (CCX13 → CCX23) is the **current value of a config variable**, not an architectural
commitment.

**Portability is a property we test, not declare.** The standing drill: *from a fresh VM on any
provider + the IaC + the latest archive, the stack is healthy in under one hour.* This drill is
simultaneously the portability proof, B6's tested-restore invariant (which gates real Partner
data), and B7's disaster-recovery procedure. It runs before wider use, then quarterly.

### Postgres: on-box + archive PITR (resolves ADR-0075's B6 deferral)

Postgres stays a container in the compose stack, with **pgBackRest (or WAL-G) archiving fulls +
WAL to S3-compatible EU object storage** for real point-in-time recovery. Managed Postgres was
rejected deliberately: data gravity is the strongest provider lock-in, and it would hollow out
the portability principle. The whole system state is then: **IaC + images + one encrypted
archive.**

### Containerization

- Multi-stage Dockerfiles: static Go binaries on distroless for gateway, registry, logger,
  meter, notifier, web; node build for concierge; a **migrate image** wrapping `tools/migrate`
  (goose).
- Registry: **GHCR** (`ghcr.io/eyelock/collective-<service>`), images tagged `vX.Y.Z` + git SHA.
- A production compose file: dev topology minus mailhog, plus Caddy (auto-TLS) and the backup
  sidecar; healthchecks, restart policies, log rotation.
- Secrets reach the stack via an **env-file at a fixed path** (root-only). That interface is
  B2's; the mechanism that writes the file is B1's.

### CD: tag-driven, push over SSH

A release tag (existing automation) triggers: CI gates → build + push images → SSH to the box →
run the **in-repo deploy script**: `compose pull` → `goose up` → `up -d` → health-poll every
service → report. The deploy script is versioned with the release it deploys.

- **Migrations run before rollout and are forward-only, one-version backward compatible** —
  so "new schema, old code" is always a safe state. If migration fails, the script aborts with
  the old stack untouched.
- **Rollback is `workflow_dispatch` with a tag**: redeploy that release's images. No
  down-migrations, ever. The incident playbook stays one line: redeploy the previous tag.
- Pre-release tags (`vX.Y.Z-rc.N`) flow through the same pipeline, so the first real deploy
  already has a rollback target and the pipeline has been exercised end to end.
- IaC state: OpenTofu with encrypted state in the S3-compatible EU bucket.
- Bootstrap: **cloud-init** only (docker, compose, deploy user, SSH hardening). Drift is
  answered by rebuilding via the drill, not by configuration management.

### Deliberately not included

- **No staging environment** — the local stack is the functional rehearsal; the drill is the
  operational one. A staging VM at this scale is a second pet with no proof
  value.
- **No zero-downtime choreography** — a compose `up -d` blip is acceptable at this scale.
- **No auto-updating agents on the box** — infra-image bumps (postgres, Keycloak, Caddy) ride
  releases like everything else; push-only keeps migrate-before-rollout sequencing and a single
  audit trail in the Actions run.

## Alternatives considered

- **Terraform** (BUSL) — OpenTofu chosen for the open licence, identical provider ecosystem, and
  native state encryption. **Pulumi/Go** — attractive language fit, heavier toolchain than ~100
  lines of provider module justifies.
- **Ansible bootstrap** — idempotent pet management; rejected because it legitimizes drift the
  drill is designed to make irrelevant.
- **Pull-based deploy (watchtower/GitOps agent)** — better inbound posture, but auto-pullers
  cannot orchestrate migrate-before-rollout, splitting that logic onto the box and the audit
  trail across two systems.
- **Managed Postgres (Ubicloud/OVH)** — someone else's pager, at the cost of the only real
  lock-in. The drill makes the on-box restore a rehearsed procedure rather than a hope.
- **Continuous deploy from develop/main** — faster loop, but people rely on prod; prod
  runs version numbers only.

## Consequences

- The provider question becomes permanently low-stakes: switching = rewrite one small module,
  re-run the drill, repoint DNS.
- Schema discipline tightens: every migration must be deployable before its code and survivable
  by the previous release. This is a standing constraint on all future work, not just B2.
- The first-hour experience of an incident is scripted: redeploy previous tag; if the box is
  lost, run the drill.
- NFR6 closes on deploy (Caddy TLS, `sslmode` local-only traffic on one host); NFR19/22
  extend to box loss via the archive.
- CI grows build/publish jobs on tags; image build time joins the release path.
