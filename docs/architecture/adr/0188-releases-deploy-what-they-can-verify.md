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

1. **The tagged commit must be on a release branch**: `main` for the prod channel; `main`, `develop`
   or `hotfix/*` for edge, where a pre-release is rehearsed before it reaches `main` (ADR-0163). The
   release workflow checks this before building, as an early failure. The workflow file comes from the
   tagged commit, so the check that decides is the updater's own, made before it deploys.
2. **The build and announce jobs run in the `production` environment.**
3. **Each release publishes a manifest** (`release-manifest.json`: version, commit, image digests),
   signed keylessly by the release workflow and attached to the GitHub Release.
4. **The updater verifies the manifest** and confirms its commit is on a branch the channel may run.
   It then takes the box scripts from that commit and the images from its digests. The signer must be
   `release.yml` in this repository, either run for that tag on the commit the manifest names, or
   dispatched from `main`. Without all of this nothing is deployed.
5. **The updater acts only on a well-formed version:** `vX.Y.Z`, optionally `-rc.N`, `-beta.N` or
   `-alpha.N`.

Keyless signing means there is no signing key to create, store or rotate. The updater runs `cosign`
from a container pinned by digest, so the box needs no new package.

## Consequences

- Only the releases listed in `RELEASE_UNSIGNED` (`infra/prod/release-lib.sh`), each with its commit,
  deploy without a manifest, so rollback to them still works. A release made before this workflow is in
  place must be added to the list. Any other version without a manifest is refused, including the
  image tag of the infra layer.
- Verifying a new version needs GitHub and Sigstore to be reachable. A failure leaves the running
  version in place and retries on the next tick. A verified manifest is kept on the box.
- Deploying by hand with `deploy.sh` uses digests when the box already holds the manifest. It does not
  repeat the branch check.
- A new image in `release.yml` is included in the manifest automatically.

## Not covered

- The first-boot install in cloud-init fetches its scripts by tag.
- The unsigned releases pull their images by tag.
- The edge channel trusts `develop` and `hotfix/*` as far as write access to them is restricted.
- Third-party images (Keycloak, Caddy) are named by tag in compose.
- Who may create release tags, and who approves the `production` environment, are repository
  settings.

## Alternatives considered

- **A signing key held as a repository secret.** Needs a key to be issued, distributed to the box and
  rotated, for the same check.
- **Digests committed to the repository.** They are known only after the build, so this needs a second
  commit on `main` for every release.
