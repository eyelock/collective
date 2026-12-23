# ADR-0163 — Three-layer box: shared infra, release channels, and Keycloak as an external IdP

**Status:** Proposed
**Implementation:** Design + one agreed build slice — the Keycloak IdP seam refactor (§4, slice S1) is in scope now; the compose split and edge channel (S2–S5) are design-only until scheduled. Captured on `investigate/develop-releases`.
**Date:** 2026-07-05
**Builds on:** ADR-0103/0104 (one stack, realm-per-collective — the model this ADR keeps for *tenancy* while splitting *deployment*), ADR-0123 (Keycloak rides the app Postgres — amended by §5: own database, same server), ADR-0107 (render-config single source), ADR-0108 (verified backups / fail-degraded archiving), ADR-0110 (tfvars resilience), ADR-0145 (security-scanner sidecar — moves to the infra layer), ADR-0155 (service-addressing convention)
**Amends:** ADR-0123 — Keycloak's datastore moves from a schema inside the app database to its own database on the same Postgres server; the backup-coverage rationale is preserved (§5).

---

## Context

Before this ADR, a production box runs **one** compose stack (`infra/prod/compose.yml`). Every app image in it is pinned to a single `COLLECTIVE_IMAGE_TAG`, and the stack is multi-tenant by realm (ADR-0103/0104): `c0` is the dev-seeded demonstration collective, `c1`+ are tenant collectives. All realms share one Postgres, one Keycloak, one running version of the code.

A single stack cannot run a release candidate apart from tenant collectives. A realm is a tenant, not a deployment unit: `c0` cannot run different code than `c1` because realms don't run code; the stack does. A second box would solve it and is ruled out on cost.

Looking at why the stack can't simply be duplicated cheaply, a second problem surfaces: `compose.yml` fuses two different kinds of service into one lifecycle.

- **App services** — gateway, registry, web, logger, meter, notifier, and the migrate one-shot. These *are* the versioned product; `COLLECTIVE_IMAGE_TAG` is their identity.
- **Infrastructure that happens to live in the app stack** — Postgres + the pgBackRest sidecar (would be RDS in a managed world), Keycloak (would be an external IdP), Caddy (would be a load balancer), the security-scanner sidecar (a box-level concern, ADR-0145). Each is already pinned to its *own* upstream version (`keycloak:24.0`, `postgres:16`); none has any business redeploying on the product's release cadence. They live inside the app stack for one-box economics — most explicitly ADR-0123, which moved Keycloak's datastore into the app Postgres so pgBackRest covers it for free.

The Keycloak coupling deserves its own note because it turned out to be thinner than it looks. Services validate tokens via standard OIDC — `OIDC_ISSUER_URL` + JWKS discovery (`libs/auth`), which would work unchanged against any conformant IdP. The **only** Keycloak-specific code surface in the platform is one file: `services/gateway/keycloak.go`, an Admin-REST client (user create / update / disable, driving invitations and offboarding) behind a `KEYCLOAK_URL` env var. Everything else that feels "coupled" is deployment topology: the shared datastore (ADR-0123), the migrate one-shot creating the `keycloak` schema, and compose `depends_on` ordering.

## Decision

### 1. Three layers on one box

The single compose stack splits into three compose projects with independent lifecycles, all on the existing box:

| Layer | Contents | Version / trigger | Realms served |
| --- | --- | --- | --- |
| **Box infra** | Postgres server + pgBackRest, Keycloak, Caddy, security-scanner | Own upstream pins; redeployed rarely, by its own explicit trigger | — (shared substrate) |
| **Prod channel** | App services + migrate one-shot | Release tags `vX.Y.Z` via `/collective/prod/DESIRED_VERSION` (unchanged) | `c1`+ |
| **Edge channel** | App services + migrate one-shot (second copy) | Pre-release tags `vX.Y.Z-rc.N` via `/collective/edge/DESIRED_VERSION` | `c0` only |

Tenancy stays realm-per-collective (ADR-0103/0104) *within* a channel. What changes is that the deployment unit — the app channel — is finally distinct from both the tenancy unit (realm) and the substrate (infra layer). "Realms served" is enforced, not just declared: §7 scopes each channel's trusted OIDC issuers to exactly this table's row.

The duplication cost is only the Go services and a migrate one-shot per channel — a few hundred MB on the same instance. The heavy services (Keycloak ≈ 1 GB JVM, Postgres) exist once, in the infra layer.

### 2. Deploys are tag-triggered on both channels — never per-merge

A merge to `develop` deploys nothing. CI builds and pushes images on **pre-release tags** (`v0.7.0-rc.1`) exactly as it does on release tags today; setting `/collective/edge/DESIRED_VERSION` to that tag deploys it to the edge channel within the existing 5-minute `autoupdate.sh` cycle. Cutting an actual release is unchanged. Rules that make wrong states unrepresentable:

- **A pre-release tag can never reach the prod channel.** `autoupdate.sh` rejects a `DESIRED_VERSION` containing a pre-release suffix on the prod parameter, and `deploy.sh` re-checks (defense in depth — the check is two lines in each).
- **A full release tag on the edge parameter is allowed** — that's how edge converges with prod after a release ships.
- Rollback semantics (`deploy.sh --rollback` on version regression) apply per-channel, unchanged.

Rejected: deploy-every-green-merge to edge. It maximizes freshness but makes `c0`'s availability hostage to any bad merge, and it decouples "what is on the box" from an auditable tag. An `-rc` tag is deliberate, cheap, and leaves a trail.

### 3. One Caddy, host-routed per channel

Caddy already host-routes per realm; it moves to the infra layer and gains exactly one new fact: `c0.<domain>` upstreams to the edge gateway, all other hosts to the prod gateway. Adding a tenant still needs no Caddy change (wildcard → prod). ACME, ports 80/443, and the JWKS-via-public-URL boot path (ADR-0071) are untouched.

### 4. Keycloak becomes an external-feeling IdP — and the code seam is built now (S1)

Keycloak moves to the infra layer with its own lifecycle. Both channels consume it the way they'd consume Okta: connection parameters only.

The agreed build slice, **S1 — the IdP seam refactor**:

- Extract the operations in `services/gateway/keycloak.go` behind an `IdentityProvider` interface in the gateway (create user, set/reset credentials, update profile, disable/enable — the invitation and offboarding surface). Keycloak's Admin-REST client becomes the sole implementation, selected and configured by env (`KEYCLOAK_URL`, admin credentials — names unchanged to avoid a config migration).
- Standard-OIDC consumption (`libs/auth`, `services/web/auth_oidc.go`) is already vendor-neutral and needs **no change** — the refactor must not touch token validation paths.
- The interface is the *boundary marker*, not a promise of a second implementation. Its value now: it makes the Keycloak-specific surface enumerable and testable (a fake `IdentityProvider` for unit tests of invitation/offboarding logic), and it is the line any future IdP swap happens behind.
- Surfaces to sweep (definition of done): gateway invitation flow, offboarding freeze (ADR-0154 era, PR #451), provisioning (`infra/prod/provision.sh` drives the Admin API directly — stays shell, but its endpoint set must match the interface's, documented in the interface's doc comment), and the e2e chapters covering invite + offboard.

Realm administration (`provision.sh`, `gen-realms.sh`) keeps talking to the shared Keycloak; realms are disjoint across channels (`c0` vs `c1`+), so channel provisioning cannot collide by construction.

### 5. Datastores: one Postgres server, one database per concern (amends ADR-0123)

The infra-layer Postgres server hosts three databases: `collective_prod`, `collective_edge`, and `keycloak`.

- **Keycloak leaves the app database.** ADR-0123 put it in a `keycloak` *schema* inside the app DB so the migrate one-shot could bootstrap it and pgBackRest would cover it. With two app databases that placement is incoherent (which app DB would own it?). Own database, same server: pgBackRest still covers it (it archives the cluster), and the app migrate one-shot no longer creates IdP schemas — Keycloak bootstraps its own database, as an external IdP would.
- **Each channel's migrate one-shot runs against its own database only.** Develop-branch migrations can never touch prod data — impossible by construction, not by care.
- **Accepted trade-off:** databases isolate schema and data, not compute. RDS-grade isolation is what one box declines to pay for. Tripwire: the existing box health sensors must alarm on sustained Postgres CPU/IO saturation *before* prod tenants notice — added in S5, and S5 is not done without it.
- **Backups:** `collective_prod` and `keycloak` keep the ADR-0108 verified-backup posture. `collective_edge` is reseedable by definition (`seed-c0.sh`) and is explicitly *excluded* from restore-drill scope, so drills stay focused on what must survive.

### 6. c0 moves wholesale to the edge channel

`c0` stops cohabiting a stack (and today, a database) with real tenant data — which is where it always awkwardly sat; `seed-c0.sh` and `suspend-c0.sh` exist precisely because it is a special case inside the prod stack. Those scripts become edge-channel tooling. `c0`'s Keycloak realm stays where it is (the shared Keycloak, untouched by the move); its logins and sessions were always realm-scoped.

What edge is **for**: driving a release candidate on real deployed infrastructure — real Caddy, real OIDC round-trips, real SSM secrets, real autoupdate path — with seeded data, before the same bits are tagged for prod. What it is **not**: a second production environment, a data-durability domain, or a per-merge CI target.

### 7. Fresh-box bring-up: channel-scoped issuers break the virgin-box deadlock (#546)

A fresh split box with **no restored data** cannot boot its channels without this — not a swap/DR case (#519's awaiting-restore hold already covers those), but the ADR-0112 fresh-install path under the split. The chain (#546):

1. A virgin box's Keycloak has only the `master` realm — nothing has created `c0`/`c1` yet.
2. Each channel's gateway fails closed at startup (`libs/auth.NewMulti`, ADR-0104): it primes a JWKS cache for every issuer in `OIDC_ISSUER_URLS` with a 2-minute retry-with-backoff, then `os.Exit(1)` if any issuer is still unreachable. It restarts (`restart: unless-stopped`) and retries, but never becomes healthy while its issuer is missing.
3. `deploy.sh` polled for channel health *before* running `provision.sh` (the step that actually creates realms, via `provision-partner converge`). Health never arrives, `provision.sh` never runs — deadlock, every deploy tick.

The fix has two parts, and the second is what makes the first actually work:

- **`render-config.sh` now scopes `OIDC_ISSUER_URLS` per channel.** Before this fix, `COLLECTIVE_SLUGS` (and therefore the issuer allow-list) was the SAME full slug list for both channels' env-files — so prod's gateway also trusted c0's issuer and edge's trusted c1's, contradicting this ADR's own §1 (edge = c0 only, prod = c1+). That meant even a naive reorder wouldn't have been enough: prod's gateway would still wait on c0's realm (created only by edge's own `provision.sh --channel edge`), a cross-channel dependency nothing sequenced. Scoping the issuer list to the realm(s) a channel actually serves — the same c0→edge / everything-else→prod rule `provision.sh` and `seed.sh` already use — makes each channel self-sufficient for its own bring-up. (Redirect/origin allow-lists and Caddy hosts stay box-wide on purpose: Keycloak client config and Caddy routing are infra-layer concerns that need every realm regardless of which channel's env-file happens to carry the rendered value.)
- **`deploy.sh` runs tenant convergence (`provision.sh`) right after `up -d`, before the health poll**, not after. `web`'s `depends_on: gateway` is `service_started`, not `service_healthy` (compose.channel.yml), so every channel container — including the one `provision.sh` eventually restarts — already exists by the time convergence runs. The channel's own realm gets created while gateway is still inside its own retry-with-backoff window, so it succeeds there instead of crash-looping until a human intervenes. **No gateway code change was needed** — the existing fail-closed-with-retry-then-crash-then-restart behavior IS the self-heal; it only needed something to run before it exhausted its window.

Rejected: a virgin-only marker/hold gated on "Keycloak has only master", mirroring #519's `awaiting-restore`. Unlike a restore (which needs an external actor — `restore.sh` — to clear the hold), realm creation is exactly what `provision.sh` already does unconditionally on every deploy; once issuers are channel-scoped there is no cross-channel ordering left to coordinate, so a hold would add state to track for no corresponding benefit. The reorder is self-contained per channel and needs no new marker.

## Alternatives considered

- **Second box.** Clean isolation, roughly doubles infra cost (instance + EBS + IP + a second Terraform stack). Ruled out by the constraint that motivated this ADR.
- **Realm-level versioning** (c0 runs develop inside the one stack). Impossible without per-realm routing to per-version service replicas *and* per-realm schema versioning in one database — a service mesh's worth of machinery to avoid a compose file.
- **Duplicate the full stack per channel** (two Keycloaks, two Postgreses). Works, but ~doubles the RAM footprint for zero isolation benefit over §5's per-database split, forces an instance upsize, and entrenches the infra-fused-to-app lifecycle this ADR exists to undo.
- **Deploy every green develop merge to edge.** Rejected in §2.
- **Keep `keycloak.go` unrefactored.** The seam is one file today; after the compose split it would be the only place where "Keycloak is external" is false in spirit. Cheapest moment to cut the interface is now, while the surface is a single file (detection-left guardrail).

## Consequences

- Release candidates get exercised on the real box, by the real deploy path, before prod tenants run them — the release itself becomes the *second* time the bits deploy.
- The infra layer stops redeploying eleven services to ship a Keycloak or Caddy version bump, and vice versa.
- `deploy.sh` / `autoupdate.sh` / `render-config.sh` grow a channel dimension — the largest implementation risk, since this code class has been a source of defects (0107, 0108, 0130). S2/S3 must extend the restore-drill and fresh-box bring-up receipts to the two-channel shape before the edge channel is declared live — the virgin-box deadlock piece of that is closed by §7 (#546); the restore-drill receipt itself remains S5's job.
- One more SSM parameter, one more env-file, one more compose project to reason about on the box. `docs/runbooks/` gains a channel-promotion runbook (`rc` tag → edge verify → release tag → prod).
- The `IdentityProvider` interface (S1) lands independently of everything else and is pure win regardless of whether S2–S5 ever ship.

## Slices

| Slice | Contents | Status |
| --- | --- | --- |
| **S1** | Gateway `IdentityProvider` seam: interface + Keycloak impl + fake for tests; sweep invite/offboard surfaces | **Agreed — build now** |
| S2 | Compose split: infra project (Postgres, Keycloak, Caddy, scanner) + channel project template; Keycloak to own database (ADR-0123 amendment); migration for the existing box | Design-only |
| S3 | CI: image build+push on `-rc` tags; `autoupdate.sh`/`deploy.sh` channel awareness + prod pre-release rejection; `/collective/edge/DESIRED_VERSION` | Design-only |
| S4 | c0 migration to edge channel; Caddy channel routing; `seed-c0.sh`/`suspend-c0.sh` rehomed | Design-only |
| S5 | Two-channel restore drill + fresh-box bring-up receipts; Postgres saturation alarm (§5 tripwire) | Design-only |

S2→S4 are ordered; S1 is independent and first.
