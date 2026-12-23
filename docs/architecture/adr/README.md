# Architecture Decision Records

ADRs capture *why* an architectural decision was made — context, decision, alternatives
considered, consequences. They are numbered and superseded by new ADRs rather than rewritten.
The **decision body is immutable** once accepted; only the `Status` and `Implementation`
header fields are living metadata.

## Before you write — hard-won guardrails

Distilled from our retrospectives on the corpus. The cheapest
corrections happen at design review (0014, 0015); corrections made later cost more
(0107, 0108, 0123, 0130). These exist to shift detection left. Skim them before
drafting — the parenthetical ADRs are where each lesson was paid for.

- **Tripwire deferrals, don't just name them.** Every "deferred / for now / proven later" gets
  an owner *and* a failing test or alert that goes red if its closing condition isn't met. The
  deferred restore drill can hide a disk-fill failure (0076 → 0108).
- **Prefer "impossible by construction" over "we'll verify."** If a wrong state can exist, it
  eventually will. Make it unrepresentable — archiving can't be on without a proven repo
  (0108); compose can't recreate a durable volume (0130).
- **List the surfaces, and make that the definition of done.** A model-changing ADR must
  enumerate every consumer surface; it isn't done until each is swept. Two correct, unswept
  ADRs created a latent breakage (0069/0077 → 0120).
- **Default-closed near visibility or spend.** Any state change touching who-can-see / spend /
  act defaults closed and requires an explicit confirm — in *this* ADR, not a follow-up
  (0091, 0128).
- **Make dev diverge from prod where prod diverges from itself.** Internal ≠ public URLs,
  fast-expiring tokens, the real inbound path — so divergence bugs surface locally, not in
  production (0071, 0105, 0107).
- **Add an integrity sentinel for every projection/pipeline.** "Source count == projection
  count"; any nonzero gap is a regression signal. Silent projection loss is a costly, hard-to-see bug class (0129).
- **Ask "is this a preset of something we already have?"** Unify at the *second* instance, not
  the fourth — but don't unify prematurely either (0073, 0086, 0122).
- **Pre-write the supersession contract for any "for now" decision.** A proxy that states how
  it will be replaced retires for free (0033 → 0118).
- **Reserve the ADR number when you open the PR** to avoid collisions — claim from the current tip and check in-flight PRs, don't reuse a stale pick (see [Reserving an ADR number](#reserving-an-adr-number-avoid-collisions); the 0062/0071/0139/0141 collisions were all this race).

## Process

1. Identify a non-trivial architectural choice (anything affecting more than one service, or anything reversing later would cost real work).
2. Draft an ADR under this directory, numbered sequentially: `NNNN-short-kebab-title.md`.
3. Open a PR. Discuss in the PR comments.
4. Merge as `Accepted` once agreed.
5. To change the *decision* later: write a new ADR marked `Supersedes ADR-NNNN`. Don't edit the old one.
6. To record that a decision got *built*: update its `Implementation` field (and the index column). This is the only mutation allowed to an accepted ADR.

## Conventions

- **Status** (decision lifecycle): `Proposed`, `Accepted`, `Deprecated`, `Superseded`.
- **Implementation** (build state — *living* metadata): `Not started`, `In progress`, `Partial`, `Implemented`, `Design-only`, `N/A`. Reconciled on periodic sweeps — `Status: Accepted` means "we agreed", not "it exists in code".
- Short — 1–2 pages. If it's longer, you're probably describing implementation, not decision.
- Cite PRD requirements (FR/NFR) where relevant.
- Cite prior ADRs that this one builds on or contradicts.

> **Implementation column is best-effort, reconciled on sweeps.** Pre-0029 entries reflect
> that the Phase 1 / Phase 2 decisions shipped with the running product; do a sweep before
> relying on any single value.

## Reserving an ADR number (avoid collisions)

ADR numbers are a shared, monotonically-increasing namespace. Every collision this
repo has had (0062, 0071, 0139, 0141) came from the **same** race: two branches open
in parallel each ran "next free number is N", both took N, and both merged. The number
isn't reserved by *intending* to use it — only by *landing* it. So:

1. **Claim late, from the current tip.** Just before you open the PR, refresh and take
   the real next number — don't reuse one you picked days ago on a stale branch:
   ```sh
   git fetch origin
   ls docs/architecture/adr/ | grep -oE '^[0-9]{4}' | sort -u | tail -1   # highest number that exists
   gh pr list --state open --search 'ADR in:title'                        # numbers already in flight
   ```
   Your number is `max(highest-on-disk, highest-in-an-open-PR) + 1`. The in-flight check
   is the step the collisions skipped.
2. **Put the number in the PR title** (`feat(x): … (ADR-0157)`) so the next author's
   `gh pr list` search sees it reserved.
3. **If you rebase and find your number taken, you renumber — not the other ADR.** The
   one that merged first owns the number. Move yours to the next free number, rename the
   file, fix the `# ADR-NNNN` heading, add a **`Formerly numbered: ADR-XXXX …`** line to
   the header, and update any cross-references. (When resolving an *existing* collision,
   move the **less-referenced / superseded** side instead — see "Numbering collisions —
   resolved" below.)
4. **The CI gate is the backstop, not the plan.** `make adr-index-check` (the `adr index
   check` job) fails the build if two files share a number or if `INDEX.md` is stale — so
   a slipped collision can't merge, but catching it at PR-open time is cheaper than at the
   gate. Run `make adr-index` whenever you add or renumber an ADR and commit the result.

## Numbering collisions — resolved (ADR-cleanup #434, 2026-07-04)

Four numbers had been claimed twice by parallel branches. Each collision was resolved by
keeping the more-referenced ADR at its number and renumbering the other to the next free
number, with a **Formerly numbered** header note in the moved file and every
cross-reference updated:

- **0062** — `collective-mcp-adapter` moved to **0154** (Superseded, few refs); `collective-plugin-model` keeps 0062 (workspace keys / skills encryption — referenced everywhere).
- **0071** — `service-addressing-convention` moved to **0155**; `call-token-sole-auth` keeps 0071 (auth spine, referenced by the security-ADR cluster + gateway/notifier code).
- **0139** — `bronze-smoke-run-eval-engine` moved to **0156**; `list-pagination-link-header-standard` keeps 0139 (the platform-wide pagination convention).
- **0141** — `trigger-evals` was a byte-identical duplicate of **0142** (a botched renumber left both files); the 0141-numbered copy was removed and forum-live-updates keeps 0141.

To prevent recurrence, reserve the number when you open the PR — see
[Reserving an ADR number](#reserving-an-adr-number-avoid-collisions).

## Index

The ledger of every ADR — number, title, status, supersedes/superseded-by — lives in
[`INDEX.md`](./INDEX.md), generated from each ADR's own header fields. It is *the*
index: don't hand-maintain a second copy here. Regenerate it with `make adr-index`
whenever you add or renumber an ADR; `make adr-index-check` (CI) fails the build if it's
stale or if two files share a number.
