# Channel promotion — validating a release candidate on edge before prod

**Goal:** ship code to real tenants (`c1`+ on the **prod** channel) only after it has run on the real box as a release candidate (`c0` on the **edge** channel). When you finish, a version has been proven on edge and promoted to prod, or rejected on edge without ever touching a tenant.

This is the operator how-to for the two-channel model in [ADR-0163](../../architecture/adr/0163-three-layer-box-release-channels-external-idp.md). For the full release discipline (gitflow order, tag-from-main invariant) see the `collective-release` skill and [deploy-and-rollback.md](./deploy-and-rollback.md).

## The model in one table

| Channel | Serves | Tag | SSM parameter |
|---|---|---|---|
| **prod** | real tenants (`c1`+) | stable `vX.Y.Z` | `/collective/prod/DESIRED_VERSION` |
| **edge** | demo (`c0`) | pre-release `vX.Y.Z-rc.N` | `/collective/edge/DESIRED_VERSION` |

Both channels share one infra layer (Postgres, Keycloak, Caddy) and each runs against its own database. `autoupdate.sh` converges both every 5 minutes. Invariants that make wrong states unrepresentable:

- A pre-release (`-rc.N`) tag on the **prod** parameter is **rejected** (`autoupdate.sh` + `deploy.sh`, suffix-based — branch of origin is irrelevant).
- The **edge** parameter takes any tag (pre-release or full).
- Edge is always pointed at a **cut tag**, never a branch.

## Prerequisites

- `aws` CLI configured for the installation's account/region.
- Push access to cut a tag.
- The candidate commit's CI is green (on `develop` for a feature release, or on the `hotfix/*` branch for a hotfix).

## Path A — feature release (develop → edge → prod)

### 1. Cut the RC off develop

```bash
git fetch origin
git tag -a v0.6.0-rc.1 origin/develop -m "v0.6.0-rc.1 — release candidate for edge validation"
git push origin v0.6.0-rc.1
```

`release.yml` builds and pushes images to GHCR for any `v*` tag, including `-rc`. It does not deploy — the box converges via SSM (below), not the tag push.

### 2. Wait for the images

```bash
gh run list --workflow=release.yml --limit=3   # all jobs: completed / success
```

### 3. Point edge at the RC

```bash
aws ssm put-parameter --region us-east-1 \
  --name "/collective/edge/DESIRED_VERSION" \
  --value "v0.6.0-rc.1" --type String --overwrite
```

Within ~5 minutes `autoupdate.sh` runs `deploy.sh --channel edge v0.6.0-rc.1` — migrations against `collective_edge` only, images pinned to the RC tag. **Do not** put this value on the prod parameter; it would be rejected.

### 4. Validate on edge (c0)

Exercise `c0.<domain>` — the edge channel serves it through the same real Caddy/OIDC path prod uses. Confirm the running build:

```bash
curl -s "https://c0.collectives.eyelock.net/version?token=$VERSION_PROBE_TOKEN"
# → {"version":"v0.6.0-rc.1", ...}
```

The probe answers only where `VERSION_PROBE_TOKEN` reaches web, and a split-layout box does not
deliver it (see [secrets-setup.md](/runbooks/lifecycle/secrets-setup.md#activating-version_probe_token)).
There, read the running tag on the box: `cat /opt/collective/edge.VERSION`.

If it's wrong, iterate: cut `-rc.2`, repeat. `c0` is reseedable — nothing here can harm a tenant.

### 5. Promote to prod

Once edge is good, ship the stable release the normal way (see the `collective-release` skill): merge `develop → main`, tag `v0.6.0` **from main**, verify images, then:

```bash
aws ssm put-parameter --region us-east-1 \
  --name "/collective/prod/DESIRED_VERSION" --value "v0.6.0" --type String --overwrite
```

### 6. Converge edge

Point edge at the same full release tag so both channels run the same code between cycles:

```bash
aws ssm put-parameter --region us-east-1 \
  --name "/collective/edge/DESIRED_VERSION" --value "v0.6.0" --type String --overwrite
```

## Path B — hotfix (hotfix branch → edge → prod)

Identical to Path A, except the RC is cut from the `hotfix/*` branch instead of develop:

```bash
git tag -a v0.5.26-rc.1 origin/hotfix/0.5.26-<slug> -m "v0.5.26-rc.1 — hotfix candidate for edge validation"
git push origin v0.5.26-rc.1
```

Then steps 2–4 as above (point edge at it, validate on c0), and promote by cutting the stable hotfix release `v0.5.26` from main. Validating an urgent fix on the real box before it touches a tenant is exactly what edge earns its keep on.

## Rollback

Per channel, unchanged from single-stack:

```bash
# Point the channel's parameter at a prior tag; autoupdate detects the regression
# and deploy.sh runs in --rollback mode (no migrations, forward-only).
aws ssm put-parameter --region us-east-1 \
  --name "/collective/prod/DESIRED_VERSION" --value "<prior vX.Y.Z>" --type String --overwrite
```

Edge rollback is the same against `/collective/edge/DESIRED_VERSION`; edge data is reseedable, so a bad edge deploy is never a data emergency.

## What NOT to do

- Do not point `/collective/prod/DESIRED_VERSION` at an `-rc` tag — it is rejected, but don't try.
- Do not point either parameter at a branch — always a cut tag.
- Do not skip the edge validation for a change with any real risk — that is the whole reason the channel exists.
