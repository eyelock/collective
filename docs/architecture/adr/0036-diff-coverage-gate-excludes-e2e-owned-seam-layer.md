# ADR-0036: Diff-coverage gate excludes the E2E-owned seam/wiring layer

**Status:** Accepted
**Implementation:** Done — `tools/diffcov` gains an `-exclude` glob list (default `*_store.go,main.go`) and a `-worktree` mode; CI's gate (ADR-0030 companion, PR #58) passes the exclusion explicitly; a local mirror ships as `tools/sensors/diff-coverage.sh` (a YNH `diff-coverage` sensor, surfaced at `on_stop` and runnable via `make diff-cover`).
**Date:** 2026-05-25
**Supersedes:** —
**Superseded by:** —

## Context

PR #58 added a **diff-coverage gate**: CI fails when fewer than 60% of the Go
statement-lines a PR *changed* (vs the base branch) are covered by unit tests.
A flat per-service floor was rejected because services like `meter`/`notifier`
are legitimately ~30% — irreducible DB/projection code covered by E2E, per the
**ADR-0030** seam strategy. The gate measures *new/changed* code instead.

It immediately mis-fired. **ADR-0030** deliberately splits each data path into:

- a **decision-logic** layer (handlers, e.g. `reviews.go`) — branch-tested with a
  fake store, and rightly held to the 60% bar; and
- a **data-access seam** (`*_store.go`) — the `pgx*Store` methods hold SQL moved
  *verbatim* from the handlers, with **no branching to unit-test**. Its safety
  net is the E2E suite, by explicit design ("the C3 E2E remains the safety net").

The gate counted the seam's SQL lines as "uncovered" and failed PRs that were
built exactly as the architecture intends. The
same applies to `main.go`, the composition root.

## Decision

**The diff-coverage gate excludes the E2E-owned seam/wiring layer from its
denominator.** A changed file matching an exclude glob is removed from *both*
numerator and denominator — it is simply out of scope for *unit* diff-coverage.

- **Default exclusions:** `*_store.go` (the ADR-0030 data-access seam) and
  `main.go` (the composition root / CLI + service wiring).
- **Mechanism:** a checked-in `-exclude` glob list on `tools/diffcov`, so every
  exclusion is a visible, reviewable default in source — not a silent escape
  hatch and not per-line pragmas (which are noisy and easy to sprinkle to dodge
  the gate). A pattern containing `/` matches the full repo-relative path;
  otherwise it matches the basename.
- **Local signal:** the gate is mirrored locally as `tools/sensors/diff-coverage.sh`
  — a YNH `diff-coverage` sensor surfaced at turn-end (`on_stop`) and runnable as
  `make diff-cover`. It uses `tools/diffcov -worktree` so it gates the working
  tree (committed branch work **plus uncommitted edits**), generating coverage
  for only the changed Go modules so it stays fast (~1s). The agent sees red
  before pushing; CI is no longer the first place a coverage regression surfaces.

## Consequences

- **Positive:** the gate now enforces 60% on exactly the code that *should* carry
  unit tests (decision logic), and stops penalising the SQL/wiring that ADR-0030
  routes to E2E. #55/#60 and the Phase-3 web workstream stop fighting the gate on
  their seam lines.
- **Known blind spot (the cost of the `main.go` rule):** excluding `main.go`
  wholesale is correct for a *pure* composition root (e.g. `tools/diffcov/main.go`
  is thin CLI wiring; its testable core — `run`, `computeDiffCoverage` — is 100%
  covered). But **`services/gateway/main.go` currently holds real logic**
  (`handleInteract`, line ~378), which the exclusion now exempts — precisely where
  the Phase-3 keystone's runtime-dispatch branch will land. This is an **ADR-0030
  smell, not a property of the gate**: the fix is to *extract gateway's handlers
  out of `main.go`* into their own files (matching `reviews.go`), after which
  `main.go` becomes pure wiring and the exclusion is unambiguously safe. **Tracked
  as a follow-up.** Until then, cover `handleInteract`'s new branches with a focused
  handler test even though the gate won't compel it.
- **Most-rigorous alternative deferred:** collecting *real* E2E coverage
  (`go build -cover` + `GOCOVERDIR`, merged into the profile) would make the SQL
  lines count as genuinely covered with **zero exclusions** — but it needs Docker +
  a full E2E run, so it cannot run at commit/turn-end and would force a local≠CI
  divergence. Revisit if the exclusion list grows or the blind spot bites.

## Alternatives considered

1. **Per-line `//diffcov:ignore` pragmas** — granular, but noisy across the SQL
   files and trivial to sprinkle to dodge the gate. Rejected.
2. **Lower the threshold / warn-only** — defeats the purpose of a gate.
3. **Real E2E coverage merge** — deferred (see Consequences).
4. **Split each `*_store.go` into interface + a separate `*_pgx.go`** — no net
   gain over a filename rule, and the files already mix interface + impl cleanly.

## References

- ADR-0030 — domain logic and repository seam (the strategy this protects)
- PR #58 — the diff-coverage gate this amends
- `tools/diffcov/main.go`, `tools/sensors/diff-coverage.sh`, `.github/workflows/ci.yml`
