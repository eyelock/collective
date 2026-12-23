# ADR-0112 — Declarative tenant provisioning, demo seed, and persistent data: a fresh box converges to *usable*

**Status:** Accepted
**Date:** 2026-06-17
**Amends:** ADR-0107 (extends config self-heal + verify from *config* to *tenants + data*)
**Amended by:** ADR-0163 §7 (#546) — under the two-channel split, `provision.sh` runs BEFORE the health poll, not after; a virgin box's channel gateway can't go healthy without the realm `provision.sh` creates.
**Relates:** ADR-0103/0104 (multi-tenant, realm-per-collective, host→issuer), ADR-0095/0106 (platform agents born per collective), ADR-0100 (c0 "day-60" demo seed), ADR-0108 (verified backups), ADR-0110/0111 (tofu owns infra, values out-of-band; multi-box backend)

---

## Context

A clean rebuild can come up with every service healthy and still be unusable, because of three structural gaps and one bug:

1. **`autoupdate.sh` fails on a box without demo personas.** The six `DEMO_*_PASSWORD=$(grep … | cut …)` reads (autoupdate.sh:133-138) are unguarded under `set -euo pipefail`. On a box without demo personas the lines are absent, `grep` exits 1, `pipefail` propagates it, and the script dies at `status=1` with no `die`, no log — before any deploy. A box without a demo seed could never deploy. The script's *own comment* admitted the vars are optional; the code treated them as mandatory.

2. **Tenant provisioning is entirely out-of-band.** Bring-up (cloud-init → autoupdate → deploy) sets up the stack and imports the Keycloak realms, and stops. The `collectives` table is empty. `web`'s `resolveCollective` builds its host→issuer map from `SELECT slug,hostname FROM collectives WHERE hostname IS NOT NULL`; when that map is empty it falls back to **c0 for every host** — so c0 "works" only by accident and c1 silently redirects to c0. Making a tenant real is a manual multi-step `tools/provision-partner` walk (collective row → realm-init → owner → admin grant → restart web), proven live but documented only in a runbook.

3. **The c0 demo seed has no automated trigger.** The prod-safe seeder exists (`infra/prod/seed-c0.sh` + `tools/demo-seed`, idempotent via live-API preload), but it is run by hand, needs the demo passwords present in SSM, and needs registry reachable.

4. **Box replacement is destructive.** There is no separate data volume — Postgres, Keycloak, and **Caddy's ACME certs** all live on the root volume (`delete_on_termination = true`). Every rebuild wipes the database and re-requests Let's Encrypt certificates (rate-limit risk: 50/domain/week).

The throughline is the same disease ADR-0107 named for *config*: a box that **looks** healthy while being silently incomplete. ADR-0107 fixed it for canonical config (single source, self-heal each deploy, verify gate). This ADR extends the identical philosophy to the two things ADR-0107 left out — **tenants** and **data** — and closes the autoupdate bug that makes the whole chain fragile.

The standing principle, restated: **a fresh box must converge to a fully usable, multi-tenant, rebuild-safe state from declarative source, with no hand-holding beyond a one-time secret/identity generation step.** "Usable" is defined and audited.

---

## Decision

### 1. `autoupdate.sh` is robust to optional env vars

Every `grep`-from-env assignment for an *optional* value (`DEMO_*_PASSWORD`) gets `|| true` so absence yields an empty string rather than killing the script. *Required* values (`INSTALLATION_DOMAIN`, `COLLECTIVE_COMPOSE_OVERLAY`) keep their explicit `[ -z … ] && die` check — which the bare `grep` failure currently preempts; `|| true` lets the named `die` actually fire. Optional inputs degrade with a logged note, never a silent `status=1`.

### 2. A collective is declared, not hand-built: a manifest + convergent provisioning

The set of collectives a box should have becomes **declarative source**, exactly as canonical config did in ADR-0107:

- **Manifest in SSM** (`/collective/prod/COLLECTIVES_MANIFEST`, a small JSON document): for each collective — `slug`, `name`, `hostname`, first-owner `username`/`email`/`display_name`, and a `seed` flag. SSM (not the repo) because it carries owner identities and is per-box; values never transit tofu state (ADR-0110) and never the operator's terminal.
- **`provision.sh` converges the box to the manifest on every deploy.** A new script, run by `deploy.sh` after the health poll and before the final verify gate. (Amended by ADR-0163 §7 — now runs right after `up -d`, BEFORE the health poll, so a virgin box's realm exists while its gateway is still inside its own JWKS retry window instead of deadlocked against one that never arrives.) For each collective it runs the existing, *idempotent* `tools/provision-partner` operations: `provision-collective` (`ON CONFLICT (slug) DO NOTHING` — also seeds the platform agents), `realm-init` (no-op if already hardened), and an **ensure-owner** step (check-then-create, since `direct` refuses an existing user), then restarts `web` to re-prime the host map. A missing collective is created; a present one is skipped. Self-healing, like `render-config.sh --merge`.
- **The `provision-partner` binary ships in the release tarball** (`infra/prod/bin/`), so the box runs it via the existing throwaway-container pattern with **no cross-compile + scp**. This removes the only step that required an operator workstation.

### 3. The c0 demo seed runs automatically, once, gated to demo tenants

`seed-c0.sh` becomes an opt-in step of the provisioning convergence, driven by the manifest's `seed` flag (true for c0, never for c1 / real collectives):

- Runs **on the box** (registry reachable on the compose network — no SSM tunnel), with `DEMO_SEED_DSN` derived from `DATABASE_URL` so backdating works.
- **Marker-gated** (a `seeded_at` row / sentinel) so it runs once and is skipped thereafter; the seeder is also idempotent (live-API preload) as a second guard.
- Requires the six `DEMO_*_PASSWORD` to exist in SSM → env → c0 realm import (the dependency the autoupdate bug exposed). `gen-secrets.sh` must emit them; a readiness preflight fails loud if they're missing rather than importing a c0 realm with no personas.

### 4. Data survives a rebuild: a persistent EBS volume + verified S3 backstop

- **A separate `gp3` EBS data volume** (`aws_ebs_volume` + `aws_volume_attachment` — these two are additive, `+2`) holds the Docker named volumes for **Postgres, Keycloak, and Caddy certs**, bind-mounted from the volume. It is **not** `delete_on_termination`, so it survives `aws_instance.box` replacement. ⚠️ The cutover apply **does replace the box** (the cloud-init `user_data` changes + `user_data_replace_on_change=true`) — it is *not* a "0 destroys" plan; the box's current root volume is destroyed. That replacement is the intended cutover, so it must be done **while the box has no real data** (fresh empty volume — never a risky live migration). The pinned subnet only avoids an *additional* replace cause, not the user_data one.
- **pgBackRest → S3 is the disaster backstop** (ADR-0108), and getting it **on and proven-restorable** is in scope for "usable" — not deferred. With no backup bucket configured, WAL archiving is off; the verify gate must confirm a real restore path.
- Caddy certs on the persistent volume removes the Let's Encrypt rate-limit exposure on repeated rebuilds.

A persistent volume **pins the box to one Availability Zone** (the volume is AZ-local; an AZ loss means restore-from-S3, not a bare relaunch). This is the accepted tradeoff for simplicity over a pure-cattle, restore-on-boot box; it is logged as an enhancement to revisit (see Alternatives).

### 5. `provision-verify.sh` asserts *usable*, not just *provisioned*

ADR-0107's verify gate already checks the issuer invariant and the per-collective platform trio. It is extended so a box cannot go green while incomplete:

- Every collective in the manifest exists in the DB **with its hostname** (the routing precondition).
- Seed-flagged collectives carry the seed marker.
- A real backup/restore path exists (`pgbackrest check` green, archiving on).

A failed gate fails the deploy with a named cause; `VERSION` stays unadvanced; the 5-minute tick retries. `COLLECTIVE_SKIP_VERIFY=1` remains the break-glass.

### 6. Generated credentials are read from SSM, never from tofu

Demo-persona passwords are high-entropy (`openssl rand`, ≥24 bytes), generated by `gen-secrets.sh` straight into SSM SecureString. First-**owner** passwords are generated lazily by `provision.sh` (one `OWNER_<SLUG>_PASSWORD` per declared owner, on first converge — so only declared owners ever get one) into the same SSM SecureString store. Either way they are surfaced to the operator by a small **`show-credentials` helper** (script + a matching skill) that reads them back with `--with-decryption`. They are **never** a tofu output or variable — that would re-introduce secret values into state, the exact thing ADR-0110 removed.

---

## Consequences

- **A fresh box converges to usable from one `tofu apply`**: stack up → realms imported → collectives provisioned from the manifest → seed-flagged collectives seeded → verify green. The "looks done but isn't" class is closed for tenants and data the same way ADR-0107 closed it for config.
- **Rebuilds become non-destructive.** After the one volume-cutover rebuild (done while empty), Postgres/Keycloak/Caddy data persist across instance replacement; future rebuilds carry the data and re-prove via the verify gate.
- **Adding a collective is a manifest edit + a deploy.** No runbook walk, no workstation, no SSH ceremony. The `provision-partner` runbook becomes the break-glass path, not the happy path.
- **One-time manual residue, by design:** `gen-secrets.sh` once per box (secrets + owner identities → SSM;  operator runs it), and capturing each generated owner/demo password via `show-credentials`. DNS is already tofu-managed.
- **AZ pinning** is now a property of the box (the data volume is AZ-local). Acceptable for a single-box install; revisited by the enhancement issue.
- `deploy.sh` gains a dependency on `provision.sh` + the bundled `provision-partner` binary being present in `/opt/collective`; both degrade with a logged skip if absent (same contract as `render-config.sh`/`provision-verify.sh`), so a partial upgrade never wedges.

---

## Alternatives considered

- **Pure-cattle box, restore-from-S3 on every boot (no persistent volume).** More cloud-native and AZ-agnostic, but adds boot-time restore complexity, slower rebuilds, and still needs a Caddy-cert answer. Rejected for now in favour of the simpler persistent volume; **logged as enhancement issue #255** to revisit (the AZ-pin tradeoff is the trigger).
- **Manifest committed in the repo** (git-auditable). Rejected: it carries owner emails/usernames; SSM keeps per-box identity out of version control and consistent with the secrets-out-of-band stance (ADR-0110). The *shape* of the manifest and the provisioning logic are in source; only the per-box values are in SSM.
- **Surface generated passwords via tofu output / a generated tfvars.** Rejected: puts secret values back into state, reversing ADR-0110. The SSM-read `show-credentials` helper achieves the same operator convenience with zero state exposure.
- **Seed c0 via a migration or a tofu resource.** Rejected: the seed is narrative API traffic against a running stack (ADR-0100), not schema or infra; it belongs in the post-deploy convergence step, gated and marker-guarded.
- **Leave provisioning to the runbook (status quo).** Rejected: it is the direct cause of the incomplete-box failure mode this ADR exists to end. Provisioning must be declarative and convergent, not a remembered sequence of manual steps.
