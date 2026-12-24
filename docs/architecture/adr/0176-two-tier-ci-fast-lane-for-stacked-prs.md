# ADR-0176 — Two-tier CI: fast lane for stacked PRs, full suite at the consolidation point

**Status:** Accepted
**Date:** 2026-07-13
**Relates:** ci.yml, e2e-nightly.yml; the v0.9 eval-engine stack (#533/#534/#548-#550) that motivated this

---

## Context

Every non-draft PR into `develop` ran the full CI suite: ~15–16 min wall clock, dominated by the full-stack E2E suite (~9 min, 71 serial chapters against Postgres + Keycloak + six services) chained *after* the ~5.5 min unit suite. PRs land frequently, so CI wait was the single largest component of a PR's life, and with `develop`'s strict up-to-date protection each landing invalidated the next PR's run (update branch → full re-run).

Meanwhile a feature built as a stack of small PRs got the *opposite* failure: `ci.yml`'s `pull_request` trigger was filtered to base branches `main`/`develop`, so a PR targeting a feature branch (e.g. #548 → `feat/agent-evals-engine`) ran **no CI at all** — blind slices, then a cascade of full 15-min runs when the stack collapsed into develop.

Both problems have one root: CI treated every PR identically regardless of what its merge actually put at risk.

## Decision

CI cost is keyed to the PR's **base branch** — a PR pays for what its base protects.

- **Tier 1 — any PR (including stacked PRs into a feature/integration branch):** the cheap guards (docs/ADR/skills/api-lint/e2e-order/abstraction/CSS-regrow), unit tests, and format+lint. ~5–6 min wall clock, no stack boot.
- **Tier 2 — PRs into `develop`/`main` and pushes to `develop`/`main`/`hotfix/*`:** everything above **plus** the full-stack E2E suite and the coverage/diff-coverage gates. Unchanged from the previous behaviour.

Mechanically: the `pull_request` trigger loses its base-branch filter, and `e2e-test` + `coverage` gain a `contains(fromJSON('["main", "develop"]'), github.base_ref)` condition alongside the existing draft-PR skip. `all-clear` is unchanged — skipped heavy jobs still report green, exactly as they already did for docs-only changes.

A draft pull request also skips format+lint, whatever its base. The `run-e2e` label and the nightly run are a separate workflow, `e2e-nightly.yml`: they run on drafts too, do not feed `all-clear`, and its job sets the same test timings as `ci.yml`'s `e2e-test`, which has to be kept in step by hand.

Two side decisions ride along:

1. **`e2e-test` no longer `needs: unit-test`.** The chaining was a fail-fast economy (don't boot the stack if units are red) that cost ~5.5 min of wall clock on every green run. Green runs dominate, so the suite now runs in parallel with the unit job: Tier-2 wall clock drops from ~15 min to ~10 min. The cost is E2E minutes spent on runs whose unit suite fails — rare at PR time, and bounded by the 15-min job timeout.
2. **Go caching actually works now.** `actions/setup-go` was configured with `go-version-file: go.work` but no `cache-dependency-path`; with no root `go.sum` in this workspace-layout repo, its module+build cache silently never engaged. All four jobs now key the cache on `go.work.sum`.

## The safety argument

Nothing reaches `develop` without the full E2E suite passing on the exact tree being merged — the same guarantee as before this ADR. What changes is *where* the guarantee is enforced: at the consolidation PR (integration branch → develop) rather than on every slice of a stack. The intermediate slices are covered by:

- Tier-1 unit + lint on every slice (previously: nothing at all for stacked PRs — this ADR strictly *increases* their coverage);
- the `run-e2e` label (e2e-nightly.yml), which opts any PR into the full suite on demand;
- the nightly full-suite run, unchanged;
- the develop-push full run when strict mode is toggled off, unchanged.

This is the commit-queue/waterfall split (Chromium CQ vs main waterfall): fast curated checks gate each change, the expensive matrix validates the integration points.

## Consequences

- A feature iterated as N stacked slices costs N fast-lane runs + one full run, instead of (previously) N full runs at the develop boundary with no CI on the stack itself. This removes the bulk of both the CI load and the strict-mode rebase treadmill, since only consolidation PRs contend for develop.
- A regression that only the E2E suite would catch can now live *inside a stack* until consolidation. It cannot reach develop. Authors who want earlier certainty use the `run-e2e` label.
- Stacked PRs now use CI time (~11 job-minutes each) where they previously used none — the deliberate price of not flying blind. Prepping branches without opening a PR remains free.
- The base-branch condition names `main`/`develop` literally in two job conditions; a future change to protected branches must update both (grep for `fromJSON('["main", "develop"]')`).
