# ADR-0107 — Provisioning self-heal + an end-to-end verify gate

**Status:** Accepted  
**Date:** 2026-06-15  
**Closes:** #241  
**Amends:** ADR-0076 (the "cloud-init only; drift is answered by the drill, not config management" stance)

---

## Context

The gateway mints `iss=GATEWAY_PUBLIC_URL` into every collective-signed token, so a
box whose `COLLECTIVE_ISSUER` names a different URL (the internal
`http://gateway:7100`, say) fails member-token and call-token verification. The
registry's boot cross-check (#218) detects the skew, but can only fail the boot.

Two structural gaps let a one-line config error degrade a box:

1. **No self-heal.** cloud-init writes `/etc/collective/env` once, on first boot.
   Nothing re-asserts canonical config afterwards — `deploy.sh` pulls images and
   rolls the stack but never touches config. A value that was stale (or written
   by an older cloud-init) stays stale forever. ADR-0076 deliberately chose
   "cloud-init only; drift is answered by the drill" — that holds for *machine*
   drift, but the env-file is config, and config drift had no answer.

2. **Nothing verifies a box end to end.** The deploy health-poll proves every
   container is *live* (`/health` 200). It cannot prove the box is *correct*: a
   stack can be green while the issuer is wrong, the platform agents are
   unseeded, or the welcome guide / concierge are dead. A box can look
   healthy while silently broken.

The canonical non-secret config also lived **duplicated** across three places
that could drift independently: the cloud-init template, the (unused, already
stale) `bootstrap-env.sh`, and `env.example`.

---

## Decision

### 1. Canonical non-secret config has a single source: `render-config.sh`

Every non-secret value the stack needs — issuer, public URLs, internal service
URLs, ports, OIDC realm list, CORS origins, Caddy hosts, retention cadences — is
**derived from one declared input**, `INSTALLATION_DOMAIN` (plus optional
`PRIMARY_SLUG` / `COLLECTIVE_SLUGS`). `infra/prod/render-config.sh` is the sole
producer of that block. Because the values are derived, they can be reproduced —
and therefore *re-asserted* — at any time.

`render-config.sh` owns **no secrets and no operator knobs**. Secrets
(`COLLECTIVE_ROOT_KEY`, `DATABASE_URL`, channel creds, the signing PEM) and
tunables that an operator may legitimately change (`ANTHROPIC_MODEL`,
`CADDY_ACME_EMAIL`) live in `/etc/collective/env` and are preserved untouched.

Modes:

- `render-config.sh` — emit the canonical block to stdout.
- `render-config.sh --merge FILE` — re-assert the canonical keys over an
  existing env-file, dropping any stale inline assignment and preserving
  everything else. The managed block is delimited by markers so re-runs are
  **byte-idempotent**: a healthy box produces identical output, so
  `docker compose up` sees no change and recreates nothing.
- `render-config.sh --diff FILE` — report only the canonical keys whose value
  would change (non-secret, so safe to print — it makes a heal visible in the
  deploy log).

### 2. `deploy.sh` self-heals config on every deploy

Before the rollout (after secrets are fetched, before migrate/`up`), `deploy.sh`
runs `render-config.sh --diff` (to log drift) then `--merge` (to repair it). A
box that booted with a stale `COLLECTIVE_ISSUER` heals itself the next time any
release deploys — no SSH, no box replacement, no manual edit. The merge is a
no-op on a correct box. `INSTALLATION_DOMAIN` absent ⇒ skip with a note (the
local acceptance run, whose env-file is already canonical and carries no domain).

### 3. cloud-init writes bootstrap-minimum only

Since `render-config.sh` is the single source, cloud-init no longer duplicates
the canonical block. It writes **secrets + declared inputs**
(`INSTALLATION_DOMAIN`, `COLLECTIVE_COMPOSE_OVERLAY`, the operator knobs) and the
first `deploy.sh` fills in the rest. `bootstrap-env.sh` — unused, and a third
stale copy — is deleted (its job decomposes into cloud-init + `fetch-secrets.sh`
+ `render-config.sh`).

> **Operational note.** The AWS instance is declared with
> `user_data_replace_on_change = true`, so this cloud-init change takes effect
> only on the **next box replacement** — a `tofu apply` that carries it will
> replace the instance (new IP, DNS reconverges). It is *not* urgent: an existing
> box is healed by the `deploy.sh` self-heal above, which needs no apply. Apply
> the cloud-init change deliberately (a drill or a planned rebuild), never
> incidentally.

### 4. `provision-verify.sh` — a box is not done until it is green

One script, run as the final gate of `deploy.sh` and standalone as ongoing
health. It asserts **correctness**, not just liveness:

1. `COLLECTIVE_ISSUER == GATEWAY_PUBLIC_URL` (the #241 invariant), and the
   gateway actually advertises that issuer at
   `/v1/.well-known/collective-configuration`.
2. Each collective in the DB has its platform trio — `onboarding-guide`,
   `concierge`, `agent-builder` (mirrors `provision-collective`'s verify-after,
   #222).
3. The welcome guide (web `/`) and gateway `/health` respond through Caddy, and
   the concierge + web containers report healthy (concierge has no public route,
   so its own healthcheck is the proof it serves).
4. Backups are real: `pgbackrest check` is green (the box has a provable restore
   path; deeper backup verification is owned by the backups issue).

A failed gate fails the deploy with a named cause; `autoupdate.sh` leaves
`VERSION` unadvanced, so the next 5-minute tick retries — a transient cause
clears itself, a real one stays loud. `COLLECTIVE_SKIP_VERIFY=1` is the
break-glass escape if a check is itself the broken thing.

---

## Consequences

- The #241 failure class cannot recur silently: a stale issuer self-heals on the
  next deploy, and if anything is still wrong the deploy goes red instead of
  green.
- Canonical config has exactly one definition. Adding a collective is
  `COLLECTIVE_SLUGS="c0 c1 c2"` in the env-file once; the next deploy re-derives
  the issuer URLs, CORS origins, and Caddy hosts from it.
- `deploy.sh` now depends on `render-config.sh` and `provision-verify.sh` being
  present in `/opt/collective` (they ship in the release tarball, so
  `autoupdate.sh` copies them before calling `deploy.sh`). Both degrade with a
  logged skip if absent, so a partial upgrade never wedges.
- The self-heal preserves operator knobs but **does** re-assert topology: an
  operator cannot pin a non-canonical public URL on the box and have it survive a
  deploy. That is intentional — topology is owned by source, not by the box.
- The cloud-init change is inert until the next instance replacement; documented
  in the cloud-bootstrap and deploy runbooks.

---

## Alternatives considered

- **Keep cloud-init authoritative, just re-run it.** cloud-init runs once by
  design and re-running it means a box replacement. Rejected: the env-file, not
  the machine, is the thing that drifts.
- **A config-management agent (Ansible/etc.) on the box.** Heavier than the
  problem; ADR-0076's "no config management daemon" stance still holds. A
  versioned generator invoked by the existing deploy path gives the re-assert
  property without a standing agent.
- **Leave verification to the #218 boot cross-check.** That check can only
  crash-loop a single service; it is a tripwire, not a gate, and says nothing
  about unseeded agents or a dead welcome guide.
