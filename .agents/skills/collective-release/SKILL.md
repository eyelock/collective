---
name: collective-release
description: Release discipline for Collective — gitflow order, tagging rules, image build verification, and the two-channel (prod/edge) SSM deploy model (ADR-0163). Load this whenever cutting a release or a release candidate, merging to main, tagging, or triggering a deploy.
metadata:
  last-verified: "2026-07-06"
  audit-issue: "317"
---

# Collective Release Process

## Two channels (ADR-0163)

The box runs **two app-service channels** on one shared infra layer (Postgres, Keycloak, Caddy):

| Channel | Serves | Tag it takes | SSM parameter |
|---|---|---|---|
| **prod** | real tenants (`c1`+) | stable release `vX.Y.Z` | `/collective/prod/DESIRED_VERSION` |
| **edge** | the demo collective (`c0`) | pre-release `vX.Y.Z-rc.N` | `/collective/edge/DESIRED_VERSION` |

`autoupdate.sh` converges **both** channels every 5 minutes; `deploy.sh --channel prod|edge <tag>` deploys one channel against its own database (`collective_prod` / `collective_edge`). Guardrails hold by construction:

- **A pre-release (`-rc.N`) tag can never reach prod** — `autoupdate.sh` and `deploy.sh` both reject a pre-release-suffixed tag on the prod parameter. The check is on the *suffix*, so it doesn't matter which branch the tag was cut from.
- **Edge accepts any tag** (pre-release *or* a full release) — that's how edge converges with prod after a release ships.
- **Edge is fed a pinned tag, never a branch.** A merge to develop deploys nothing; you cut an `-rc` tag and point the edge parameter at that tag.

The point of edge: dogfood a release candidate on the real box — real Caddy/TLS, OIDC round-trips, SSM secrets, the autoupdate path — **before** prod tenants run it. The stable release becomes the *second* time the bits deploy.

## Where tags come from

- **Stable release `vX.Y.Z` → tag from `main`** (the invariant below). Deploys to **prod** (c1+).
- **Release candidate `vX.Y.Z-rc.N` → tag from `develop`** (feature-integration candidate) **or from a `hotfix/*` branch** (urgent-fix candidate). Deploys to **edge** only. This is the deliberate exception to "tag from main": an RC exists to validate code *before* it reaches main — tagging it from main would defeat the purpose. It's safe because a pre-release tag can never reach prod (the guard above).

## The invariant (stable releases only)

**Tag a stable release only from a verified main.** The sequence is always:

1. All CI passes on the PR
2. PR merges to develop
3. develop → main PR opens; all CI passes
4. main PR merges
5. Tag from main HEAD
6. Release CI builds images from the tag
7. Verify all release images built successfully
8. Update the prod channel's `DESIRED_VERSION` in SSM to trigger the deploy
9. Back-merge main → develop (keep them in sync)

**Never tag a stable release before step 4.** Never trigger a prod deploy before step 7. (RC tags are the documented exception — see "Cutting a release candidate to edge" below — and only ever reach the *edge* channel.)

## Cutting a release candidate to edge (the rehearsal)

Do this to validate a candidate on the real box before the stable release.

```bash
# 1. Tag the candidate off develop (or a hotfix branch) — CI on that commit must be green.
git fetch origin
git tag -a v0.6.0-rc.1 origin/develop -m "v0.6.0-rc.1 — release candidate for edge validation"
git push origin v0.6.0-rc.1
# release.yml builds+pushes images for a vX.Y.Z or vX.Y.Z-rc.N tag on a release
# branch (stable: main; rc: main, develop or hotfix/*) and publishes the signed
# manifest the updater verifies (ADR-0188). It does not deploy; the box converges
# via SSM (below), not the tag push. To re-run it, dispatch from main or the tag.

# 2. Wait for the images (same as a stable release).
gh run list --workflow=release.yml --limit=3   # all jobs: completed / success

# 3. Point the EDGE channel at the RC (never the prod parameter — it rejects -rc).
aws ssm put-parameter --region us-east-1 \
  --name "/collective/edge/DESIRED_VERSION" \
  --value "v0.6.0-rc.1" --type String --overwrite

# 4. Within ~5 min autoupdate.sh deploys it to the edge channel (c0). Validate on c0.
```

Cutting `-rc.N` is deliberate, cheap, and leaves an auditable tag — do **not** point edge at a moving branch.

## Step by step (stable release to prod)

### 1. Merge the feature branch to develop

```bash
gh pr create --base develop --title "..." --body "..."
gh pr view <N> --json statusCheckRollup    # only merge when all checks SUCCESS
gh pr merge <N> --squash
```

### 2. Merge develop → main

```bash
git fetch origin
git checkout -b release/vX.Y.Z origin/develop
gh pr create --base main --title "release: vX.Y.Z — <summary>" --body "..."
gh pr view <N> --json statusCheckRollup --jq '.statusCheckRollup[] | {name, conclusion, status}'
```

Do not tag until this PR shows every check `conclusion: SUCCESS`.

### 3. Merge and tag from main

```bash
gh pr merge <N> --merge          # --merge, NOT --squash, for develop→main
git fetch origin && git checkout main && git pull origin main
# Guard: the release PR head must be an ancestor of main (true only for a merge commit).
git merge-base --is-ancestor <release PR head> origin/main && echo ok
git tag -a vX.Y.Z -m "release: vX.Y.Z — <summary>"
git push origin vX.Y.Z
```

The release PR into main must be a merge commit (`gh pr merge <N> --merge`). Before tagging, run the `git merge-base --is-ancestor <release PR head> origin/main` check above. If it fails, main was squashed or rebased: stop and ask which commit to tag.

### 4. Verify release images

```bash
gh run list --workflow=release.yml --limit=3   # all jobs: completed / success
```

### 5. Trigger the PROD deploy (SSM)

Only after release images are confirmed built:

```bash
aws ssm put-parameter --region us-east-1 \
  --name "/collective/prod/DESIRED_VERSION" \
  --value "vX.Y.Z" --type String --overwrite
```

The box polls every 5 min; `autoupdate.sh` converges the prod channel to this tag via `deploy.sh --channel prod vX.Y.Z`. (It ignores a pre-release value here — the prod channel rejects `-rc` tags.)

### 6. Converge edge, then back-merge

After the stable release ships, point edge at the same full release tag so both channels converge, then keep develop in sync:

```bash
aws ssm put-parameter --region us-east-1 \
  --name "/collective/edge/DESIRED_VERSION" --value "vX.Y.Z" --type String --overwrite
git checkout -b chore/back-merge-vX.Y.Z origin/main
gh pr create --base develop --title "chore: back-merge vX.Y.Z → develop" --body "Keep develop in sync post-release."
gh pr merge <N> --merge
```

The back-merge PR into develop must be merged with a merge commit, never squashed or rebased. develop's ruleset cannot enforce this, because feature PRs squash. After it merges, check:

```bash
git fetch origin
git merge-base --is-ancestor origin/main origin/develop && echo ok
```

If main was squashed, the back-merge is a single `git merge -s ours origin/main` commit, signed off (`git commit -s`), on a branch cut from `origin/develop` and pushed by explicit refspec (`git push -u origin HEAD:<branch>`), because a branch cut from `origin/develop` tracks develop.

## Channel promotion at a glance

Two promotion paths, both ending at prod. The operator runbook `docs/runbooks/change/channel-promotion.md` walks each in full.

- **Feature release:** cut `vX.Y.Z-rc.N` off **develop** → edge/c0 validate → stable `vX.Y.Z` from **main** → prod/c1.
- **Hotfix:** cut `vX.Y.Z-rc.N` off a **hotfix branch** → edge/c0 validate → hotfix release from main → prod/c1.
- **Security advisory fix:** the advisory's merge button is blocked by the branch rulesets. Follow `docs/runbooks/change/security-advisory-merge.md`; a human approves every loosening.

## Monitoring the deploy

```bash
# Each channel has its own DESIRED_VERSION and its own compose project.
ssh deploy@<box-ip> 'sudo tail -f /var/log/collective/autoupdate.log'
ssh deploy@<box-ip> 'cat /opt/collective/prod.VERSION /opt/collective/edge.VERSION'
ssh deploy@<box-ip> 'docker compose -p collective-prod ps'   # or -p collective-edge / -p collective-infra
```

### Confirm the deployed version without box access

Token-gated probe over HTTPS (no SSH/SSM). Hit the host for the channel you care about — `c1.<domain>` is prod, `c0.<domain>` is edge:

```bash
curl -s "https://c1.collectives.eyelock.net/version?token=$VERSION_PROBE_TOKEN"
# → {"version":"vX.Y.Z","commit":"…","branch":"…"}
```

Preconditions: `VERSION_PROBE_TOKEN` set in `/etc/collective/env`; the build must include `/version` (`services/web/handlers_version.go`). Disabled-by-default — a 404 means "not enabled here", not "deploy failed".

The probe does not work on a split-layout box (ADR-0163, which is what an AWS box runs): `fetch-secrets.sh` writes no `VERSION_PROBE_TOKEN` into either channel's env-file. There, read the running tag on the box: `cat /opt/collective/<channel>.VERSION` (`prod` or `edge`).

## What NEVER to do

- **Never tag a *stable* release before all CI is green on main** — release images are built from the tag; untested code becomes the release artifact. (RC tags are the documented exception and only reach edge.)
- **Never put a pre-release (`-rc`) tag on `/collective/prod/DESIRED_VERSION`** — the channel rejects it, but don't try; RCs go to `/collective/edge/DESIRED_VERSION`.
- **Never point the edge parameter at a branch** — always a cut `-rc` tag (auditable, pinned).
- **Never run `tofu apply` from a dirty working directory** — commit first, then plan and apply. See the Tofu Safety Protocol in `collective-infra`.
- **Never commit Terraform changes directly to main** — they go through develop via a PR, same as everything else.

## Release checklist (copy into PR description)

```
- [ ] All CI checks green on the develop PR
- [ ] (optional but recommended) RC cut + validated on edge/c0 first
- [ ] All CI checks green on the main PR
- [ ] Merged to main via --merge (not squash)
- [ ] `git merge-base --is-ancestor <release PR head> origin/main` passes before tagging
- [ ] Tagged from main HEAD (not from the branch)
- [ ] Release workflow completed successfully (all images built)
- [ ] /collective/prod/DESIRED_VERSION updated in SSM
- [ ] /collective/edge/DESIRED_VERSION converged to the release tag
- [ ] Deploy confirmed — prod.VERSION on box, or GET /version, matches tag
- [ ] Back-merge main → develop opened and merged with a merge commit (not squash or rebase)
- [ ] `git merge-base --is-ancestor origin/main origin/develop` passes after the back-merge
- [ ] Milestone vX.Y closed
```

> Issues, labels, and milestones follow the conventions in the `collective-dev` skill.
> A release closes its milestone — that's the last bullet above.
