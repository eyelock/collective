# Branch Protection Configuration

Collective follows gitflow: `develop` is the default branch and takes feature PRs; `main` takes PRs
only from `develop`, `release/*` and `hotfix/*`. Each is protected by one repository ruleset. There
is no classic branch protection: the rulesets are the single source of truth. They are managed in
Terraform (`infra/terraform/github-repo/branches.tf`), not by hand, including the one on
[`hotfix/*`](#hotfix-branch-protection-hotfix).

## Required checks

**All Clear** must pass before merging to either branch. It is the last job of the `ci` workflow,
depends on every other job in it and fails if any of them failed or was cancelled. Jobs that skip
by design (the heavy E2E and coverage jobs on a docs-only change, a draft PR, or a stacked PR into
a feature branch — ADR-0176) still leave All Clear green. Add or rename CI jobs freely; keep All
Clear's `needs` list in step.

Pull requests into `main` also require **Verify PR source branch** (`protect-main.yml`), which
fails for any source branch other than `develop`, `release/*` or `hotfix/*`.

## "Develop Branch Protection" (develop)

- Changes reach `develop` through a pull request (squash or merge commit; rebase is off)
- All review conversations must be resolved; no approving review is required
- All Clear and DCO sign-off must pass. The branch need not be up to date with `develop` before merging, so PRs
  land without a rebase-and-rerun cycle; `develop`'s own push run is the check on the merged tree
- Force pushes blocked
- Branch deletion blocked
- Repository admins can bypass in emergencies, only through a pull request (never by pushing)

## "Main Branch Protection" (main)

Everything above for `main`, plus:

- Verify PR source branch must pass, so `main` moves only by release or hotfix
- Merge commits are the only method allowed on `main`. Release and hotfix PRs are merge commits, so the back-merge into `develop` is clean

Another ruleset, "Never Delete Main or Develop", blocks deletion and force-push on both branches with no bypass actor.

## "Hotfix Branch Protection" (hotfix/*)

- All Clear and DCO sign-off must pass (not enforced when the branch is created)
- Force pushes and branch deletion blocked
- Nobody can bypass it

## "Protect version tags" (v*)

Only repository admins can create, move or delete a `v*` tag.

## Security advisory merges

The merge button on a security advisory is blocked by these rulesets, because no check runs in the
temporary private fork. A human approves a short loosening: follow
[Merging a security advisory fix](../docs/runbooks/change/security-advisory-merge.md).
