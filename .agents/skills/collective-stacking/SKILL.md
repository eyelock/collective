---
name: collective-stacking
description: How to build a multi-PR workstream as a git-spice stack on an integration branch under the two-tier CI model (ADR-0176) — branch shape, slice cadence, restack-after-develop-moves, when the full E2E bill is paid, the MANDATORY pre-merge validation, and the drift/renumber gotchas. Load this BEFORE opening the first PR of any workstream that will span more than ~2 PRs, and load it again — non-negotiably — before running ANY merge/land/consolidate action on an existing stack.
metadata:
  last-verified: "2026-07-18"
---

# Collective — stacked-PR workflow (two-tier CI, ADR-0176)

## Why this exists — the CI time model

Since PR #671 (ADR-0176), `.github/workflows/ci.yml` keys CI load to a PR's
**base branch**, checked literally as `github.base_ref`:

- Base is `develop` or `main` → **full tier**: guards, unit tests, format+lint,
  the full-stack E2E suite (~9 min, 71 chapters against Postgres+Keycloak+six
  services), plus coverage + diff-coverage gates. ~10 min wall clock, ~11
  job-minutes of CI time.
- Base is anything else → **fast lane**: guards + unit + format/lint only. No
  stack boot, no E2E, no coverage gate. ~5-6 min wall clock.

A workstream of N slices under this model costs **N fast-lane runs + ONE full
run**, paid **exactly once**, at whichever single PR's base is `develop`/
`main`. That arithmetic is the *entire reason* this pattern exists. It only
holds if **exactly one PR in the whole workstream ever has `develop`/`main` as
its base.** If two do, there are two full runs. If all N slices do —
because someone merged them individually into develop — every one of them runs the full suite, which is worse than not stacking at all.

## The shape — an integration branch is MANDATORY AND ESSENTIAL

**A stack with no integration branch is not this workflow.** If a slice's
ultimate ancestor is `develop` itself with nothing in between, there is
nothing to merge into cheaply — every slice either targets develop (full
cost, every time) or gets stuck with no legal cheap landing spot when its
predecessor is gone. The integration branch is not optional scaffolding, it
is the mechanism that makes the cost model work at all.

1. **Create the integration branch off current develop, first, before any
   slice exists**: `git checkout develop && git pull && git checkout -b
   feat/<workstream>`. Push it; open ONE draft PR `feat/<workstream> →
   develop`. This is the **consolidation PR** — the one and only thing in the
   whole workstream that is allowed to have `develop`/`main` as its base. It
   shows the feature *as landed so far* — before slices are folded down it is
   empty; until then the **tip of the stack** (rule 2) is the branch that
   shows everything.

   **This PR can't be opened until the integration branch has a commit** —
   GitHub's PR-create API rejects a zero-diff PR ("No commits between develop
   and feat/<workstream>"), and the branch starts identical to develop by
   construction. Open it right after the first slice lands into the
   integration branch, not before; don't try to force it earlier.

2. **The integration branch sits at the BOTTOM of the git-spice stack** —
   directly off develop, with every slice stacked *on top of it* (not the
   other way around; it is never a marker sitting on top of the slices with
   nothing underneath it). Concretely: the very first slice's base is the
   integration branch, never `develop` directly.
   ```
   git-spice repo init --trunk develop    # once per clone (already done in the main checkout)
   git checkout feat/<workstream>
   git-spice branch create <slice-1>      # first slice, stacked ON the integration branch
   git-spice branch create <slice-2>      # from the tip of the stack, i.e. on slice-1
   # ...commit as normal...
   git-spice stack submit                 # pushes the stack, opens/updates PRs
   ```
   Slice PRs target their parent branch and get the fast lane.

   **The stack is ONE LINEAR CHAIN with ONE TIP — this is a hard rule, not a
   style choice.** Slice N+1 branches off slice N, even when slices are
   logically independent. The single-checkout property depends on it: because
   every branch contains all the work below it, **checking out the tip shows
   the entire workstream at once** — that IS the demo artifact while slices
   are unlanded (the consolidation branch only shows what has already been
   squash-merged down, which early on is nothing). Overlapping-file conflicts
   between independent slices surface once, at chain-build time — that cost is
   acceptable; losing the single-tip property is not.

   Parallel sibling chains off the integration branch are allowed ONLY with
   a maintainer's explicit opt-in, knowing the cost: "no single
   branch will show all the changes together until slices land."

   **Never invent an untracked local merge/preview branch** (`tmp/preview-*`)
   to fake a combined view — it's unverifiable, outside git-spice, and hides
   the structural problem instead of fixing it. If no combined view exists,
   say so and fix the stack shape.

3. **When develop moves**, never press "update branch":
   ```
   git-spice repo sync                    # pull develop, prune merged branches
   git-spice stack restack                # rebase the stack bottom-up
   git-spice stack submit --update-only
   ```

## Landing — MANDATORY validation before you touch ANY merge command

Read this whole section before running `git-spice branch merge`, `git-spice
downstack merge`, `git-spice stack merge`, `gh pr merge`, or anything that
merges a PR, on any branch in this stack. Do the validation *every time*,
even on a stack you set up yourself, even mid-workstream, even if it looked
fine yesterday — restacks, retargets, and other agents/sessions touching the
same repo can silently change a PR's base between when you last checked and
now.

**Step 1 — enumerate every open PR in the stack and print its actual base:**
```
gh pr list --search "head:<integration-branch-prefix>" --json number,baseRefName,headRefName
# or, per PR: gh pr view <n> --json number,baseRefName,headRefName
```
**Step 2 — validate, for every PR except the consolidation PR:** its
`baseRefName` must be another branch *in this same stack* (the integration
branch or another slice) — **never** `develop`, **never** `main`. If even one
slice PR's base reads `develop`/`main`, STOP. Do not merge anything. That is
not a routine state for a slice — it means either the topology was built
wrong from the start (no integration branch, or slices created directly off
develop), or a previous merge/retarget already broke it. Fix the topology (or
escalate to the user) before merging anything.

**Step 3 — validate exactly one PR has `baseRefName` = `develop`/`main`:**
that must be the consolidation PR (`<integration-branch> → develop`) and
nothing else. If zero PRs target develop, the consolidation PR is missing or
misconfigured — fix that first. If more than one does, stop: you are about
to pay full CI twice (or more), the exact failure this section exists to
prevent.

**Step 4 — only once both checks above pass, use `git-spice stack merge` to
land, never click "Merge" PR-by-PR.** A human clicking the GitHub merge
button on a deep stack has to know the exact dependency order by hand (base
branch of each PR) or risk merging a dependent before its parent.
`git-spice stack merge --branch <any-branch-in-the-stack>` removes that: it
merges bottom-up, restacking and resubmitting each upstack branch as its
parent lands, waiting for forge-mergeable (approved + green) at each step.
Confirm with the human before running it (it performs real merges), then let
it run unattended. Mark the consolidation PR ready when the workstream is
demoable — that one PR's run pays full E2E + coverage + diff-coverage over
the whole feature diff vs develop, once — then merge it. For long
workstreams (10+ slices), consolidate every 5-8 slices by opening a new
consolidation PR for that range rather than one giant PR at the end — but
each of those consolidation PRs is still independently subject to Step 2/3:
exactly one PR per consolidation event may target develop.

**The trap, named explicitly**: `git-spice branch merge`, `downstack merge`,
and `stack merge` all merge each selected branch into whatever it is
*currently tracked to* — literally, no matter what that is (the latter two
are gated behind `spice.experiment.merge`; if you find yourself about to
`git config spice.experiment.merge true`, STOP — that flag existing is not
permission to use it here). **The command is not what makes this safe or
dangerous — Steps 1-3 are.** If they've confirmed every slice's base is
another branch in the stack, `stack merge` walks bottom-up through those
tracked bases exactly as designed: a slice merges into its parent slice or
the integration branch, never straight into develop. But if the topology is
broken — a slice's base silently reads `develop` — the same command will merge that slice straight into
develop with zero warning, full CI run and all. The risk comes from broken topology, not because the command itself is inherently unsafe to run
mid-stack. **Never skip Steps 1-3 to save time, even on a stack you trust.**

If you want to shorten the stack by folding an approved slice's commits down
into the branch below it *without* touching develop, the correct local,
forge-free command is `git-spice branch fold` — it merges a branch into its
base and deletes it, entirely within the stack, no forge API call, no effect
on develop.

## Stack visibility

GitHub shows a PR's base/compare, but nothing shows "this is slice 3 of 10 in
workstream X" at a glance, and there's no single link for the whole stack
before the consolidation PR exists (see the integration-branch note above on
why it can't be opened until the first slice lands). For any stack past ~3
slices, file a tracking issue immediately alongside the first slice: an ASCII
branch diagram, a `- [ ]` checklist of every slice PR (check them off as they
land), and the CI-cost proof (quote `ci.yml`'s actual `base_ref` condition,
don't just assert it). This is the one link to hand the human — update the
checklist as slices land instead of making them re-derive stack state from
`gh pr list`.

## Rules and gotchas

- **Draft PRs skip format/lint too** (draft path = guards + unit only). Mark a
  slice ready when you want the true fast-lane signal.
- **Batch pushes — one `stack submit` per work session, not per branch move.**
  Every submit re-pushes every changed branch and re-triggers a fast-lane run
  per PR; a 12-branch stack submitted after each of 5 restacks is 60 CI runs
  where 12 would do. Do all restacks/moves/edits first, submit once at the end.
- **Never delete a slice's head branch while its child PR still targets it.**
  This repo has `delete_branch_on_merge` ENABLED, and GitHub's auto-retarget
  of child PRs races the deletion — when it loses, the child PR is CLOSED, and
  a closed PR whose base branch is gone can neither be reopened nor
  retargeted; the only recovery is a fresh PR.
  If landing manually instead of via `stack merge`, retarget the child PR to
  the integration branch (submit/`gh pr edit --base`) BEFORE merging its
  parent — never rely on GitHub's auto-retarget.
- **`repo sync` doesn't fast-forward the integration branch** — it only pulls
  trunk (develop). After a slice lands, fetch the integration branch
  explicitly (`git fetch origin feat/<ws>:feat/<ws>`, or `git merge --ff-only`
  if it's checked out) before `stack restack`, or restack silently no-ops
  against the stale base and reports "does not need to be restacked".
- **Early full E2E on one slice**: add the `run-e2e` label — runs the whole
  suite via e2e-nightly.yml without changing anyone else's tier.
- **ADR numbers collide with in-flight stacks.** Check `docs/architecture/adr/`
  on CURRENT develop before numbering. On a collision, renumber in the stack
  (`git mv`, fix references, `make adr-index && make adr-index-check`).
- **Diff-coverage only gates the consolidation PR** (≥60% of changed Go lines
  vs develop). Slices won't nag about coverage — write tests per slice anyway,
  or the consolidation PR becomes a wall.
- **One stack, one owner.** git-spice state is repo-wide; two sessions
  restacking the same stack will fight. Restack also needs to check branches
  out — before restacking, confirm no slice branch is checked out in another
  worktree (`git worktree list`) and no live session is using one (lsof).
- **Semantic drift is the known risk**: a stack can be green on the fast lane
  while develop changed something it depends on (for example, a
  changed function signature). Restack after every
  develop merge you care about; the consolidation E2E is the backstop.
- **Consolidation PR discipline is unchanged** from any develop-bound PR:
  merge develop forward, `make fmt-check lint test` locally, then mark ready.

## Reference

- ADR: `docs/architecture/adr/0176-two-tier-ci-fast-lane-for-stacked-prs.md`
- Workflow definitions: `.github/workflows/ci.yml` (tier conditions on the
  `e2e-test`/`coverage` jobs), `.github/workflows/e2e-nightly.yml` (`run-e2e`)
- git-spice docs: https://abhinav.github.io/git-spice/
