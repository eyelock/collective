# ADR-0188: Releases build and deploy only what they can verify

**Status:** Proposed
**Implementation:** In the release workflow and the updater. Repository settings and first-boot install are follow-ups.
**Date:** 2026-12-23
**Builds on:** ADR-0076 (tag-driven releases), ADR-0125 / 0126 (release trigger), ADR-0163 (prod and edge channels)

---

## Context

A release is named by a tag, and the box converges on the version it is told to run. We want each
step from tag to running container to check that it has the thing it was meant to have.

## Decision

1. **The tagged commit must be on a release branch** before anything is built: `main` for a stable
   release; `main`, `develop` or `hotfix/*` for a pre-release, which is rehearsed on edge before it
   reaches `main` (ADR-0163).
2. **The build and announce jobs run in the `production` environment.**
3. **Each release publishes a manifest** (`release-manifest.json`: version, commit, image digests),
   signed keylessly by the release workflow and attached to the GitHub Release.
4. **The updater verifies the manifest** and then takes the box scripts from its commit and the
   images from its digests. The signer must be `release.yml` in this repository, run for that tag or
   dispatched from `main`. Without a verified manifest nothing is deployed.
5. **The updater acts only on a well-formed version:** `vX.Y.Z`, optionally `-rc.N`, `-beta.N` or
   `-alpha.N`.

Keyless signing means there is no signing key to create, store or rotate. The updater runs `cosign`
from a container pinned by digest, so the box needs no new package.

## Consequences

- Releases before `RELEASE_FIRST_MANIFEST` (`infra/prod/release-lib.sh`) have no manifest and deploy
  by tag, so rollback to them still works. That constant must name the first release built with this
  workflow.
- Verifying a new version needs GitHub and Sigstore to be reachable. A failure leaves the running
  version in place and retries on the next tick. A verified manifest is kept on the box.
- Deploying by hand with `deploy.sh` uses digests when the box already holds the manifest.
- A new image in `release.yml` is included in the manifest automatically.

## Not covered

- The first-boot install in cloud-init fetches its scripts by tag.
- Third-party images (Keycloak, Caddy) are named by tag in compose.
- Who may create release tags, and who approves the `production` environment, are repository
  settings.

## Alternatives considered

- **A signing key held as a repository secret.** Needs a key to be issued, distributed to the box and
  rotated, for the same check.
- **Digests committed to the repository.** They are known only after the build, so this needs a second
  commit on `main` for every release.
