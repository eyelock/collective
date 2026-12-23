# ADR-0148 — Grade/shield lifecycle: staleness invalidation + CI conformance

**Status:** Accepted
**Implementation:** S9 of epic #341; issue #350 — built (§1-§4 all landed; the §2 model-change check is deliberately scoped to the collective tier of ADR-0119's resolution chain, see §2 below)
**Date:** 2026-07-02
**Implements:** ADR-0133 (medallion grades + security shield) — the "grade and shield are visible, derived state that must be recomputed on edit and on model change" consequence it explicitly deferred
**Builds on:** ADR-0156 (Bronze — `skill_evals`, live-resolution stance), ADR-0140 (Silver — `evals_json`, benchmark shape), ADR-0142 (trigger evals), ADR-0145 (security shield — `skill_security_scans`), ADR-0146 (Gold — `skillContentHash`, per-target `vendor`/`model` on `skill_evals`, the hourly sweep), ADR-0119 (model catalogue + default-chain resolution)
**Amends:** `plugin_store.go::SkillGrade` (adds a staleness clause), `skill_security_store.go` rollup (adds the same), `tools/skills-check.sh` (adds an evals-schema conformance check)
**Relates:** `services/gateway/skill_gold.go::skillContentHash`/`SkillContentHash` (reused, not reimplemented), `services/gateway/llm_resolve.go::resolveLLM` (the default chain Silver/Bronze ride and Gold deliberately doesn't)

---

## Context

ADR-0133 named the gap up front and deferred it to a slice: *"Grade and shield are visible, derived state that must be recomputed on edit and on model change — stale-grade invalidation is a real lifecycle concern."* S2/S2b/S3/S4 (Bronze/Silver) and S6 (shield) shipped the *compute* side — `SkillGrade` reads the latest passing `skill_evals` row live, no denormalised column, "grade always re-derived" (ADR-0156). That live-read design solved *"is the number ever wrong because we forgot to update a cache"* — the number is always fresh **relative to eval history**. It did not solve *"is the eval history itself still true of the skill as it exists right now."*

Two concrete gaps remain, and S7's Gold work (ADR-0146) incidentally shows both the pattern that closes them and the one place they're only half-closed:

1. **Bronze/Silver/shield never re-check after an edit.** A Partner edits a skill's body or `evals_json` after it passed Silver. `SkillGrade` still reads that pre-edit passing row and shows 🥈 Silver — the badge is honest about *eval history* but dishonest about *this skill, today*. Same for the security shield: `skill_security_scans` rolls up to "audited-clean" from whatever scan last completed, with no check that the scanned content is what's live now. Gold does not have this gap for its own tier — the hourly sweep (`GoldSweepWorker`, ADR-0146 §2) diffs `skillContentHash` against each target's `last_content_hash` and re-enqueues a real run within the hour of any edit — but a Gold-enrolled skill's *displayed* badge between the edit and that next sweep tick has the exact same "true of history, not of today" problem, just bounded to ≤1 hour instead of indefinitely. The fix Gold already has (a stored hash, compared against `SkillContentHash` at the moment that matters) is the fix Bronze/Silver/shield need at **read** time, since none of them has a background sweep to self-heal on a clock.
2. **Bronze/Silver never notice the model underneath them changed.** ADR-0146 §4 added `vendor`/`model` columns to `skill_evals` so every row — Bronze and Silver included — records what actually produced it. But nothing reads those columns for Bronze/Silver: a Silver pass recorded against the collective's *then-default* model keeps reading as 🥈 forever, even after an admin changes the collective's default vendor/model (ADR-0119), even though the skill has never been proven against what an agent invoking it will now actually run. Gold sidesteps this by design — its targets are explicit, Partner-chosen pins (ADR-0146 §3), immune to a default-chain change by construction. Bronze/Silver have no pin; they silently ride `resolveLLM`'s default chain, which is exactly what makes them vulnerable to this drift.

A third, narrower gap: `tools/skills-check.sh` (the CI gate, ADR pre-dates this work) lints the four **git-shipped plugin trees** (dev harness, partner/foundations/starter plugins) for spec conformance, path integrity, and manifest completeness. Those trees are static files with no DB row, no live grade, and never will have one (they ship inside a harness, not through the Skills IDE's authored-in-DB path) — CI structurally cannot check their *grade* (there is no eval pipeline for git-shipped skills). What it can and doesn't yet check is that their `evals/evals.json` files conform to the same schema the live eval engine expects, so a shipped skill's evals don't silently rot into a shape the engine (or a future import of that skill into the DB-backed path, ADR-0133 §4) would reject.

## Decision

Three additions, each reusing an existing mechanism rather than inventing a new one.

### 1. Staleness is a read-time flag, not a new table

Extend the existing `skillContentHash` pattern (ADR-0146 §2) to Bronze, Silver, and the security shield. Each tier's row already carries (or gains) the hash of the skill content it actually ran against; the rollup query compares that stored hash to the skill's *current* `SkillContentHash` result and surfaces a `stale: bool` alongside the existing status — the grade/shield value itself is never hidden or downgraded (a stale Silver pass is still meaningful history — "it passed this shape once"), only flagged as no longer provably true of the skill as it stands.

```sql
ALTER TABLE skill_evals            ADD COLUMN content_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_security_scans   ADD COLUMN content_hash TEXT NOT NULL DEFAULT '';
```

Both are populated at write time from the same `skillContentHash(bodyEncrypted, evalsJSON)` helper Gold already calls (`services/gateway/skill_gold.go`) — Bronze's `recordEval`, Silver's `runSilver`/`CompleteRun`, and the security scan's enqueue path each already have the skill row in scope at the point they write, so this is a one-field addition to an existing write, exactly the shape ADR-0146 §4 used to add `vendor`/`model`. Gold's own `skill_evals` rows get the column too (for consistency of the rollup query below), populated from the value `GoldEvalWorker` already resolves.

`plugin_store.go::SkillGrade` and the shield's `GetScan`-equivalent rollup each gain one extra read — `SkillContentHash(ctx, skillID, collectiveID)` (unchanged, reused) — and a comparison: the latest passing/clean row's `content_hash != current hash` ⇒ `stale = true`. This closes gap 1 for Bronze/Silver/shield outright, and closes the ≤1-hour Gold display gap as a side effect of the same query change (no separate Gold-specific code path needed).

Pre-migration rows backfill `content_hash = ''`, which never equals a real hash — existing history reads as stale-by-default until the next run repopulates it. This is the correct default: a pre-ADR row genuinely cannot make a truthful claim about "unchanged since," so it should not silently read as fresh.

### 2. Model-change staleness applies only where the badge claims a model relationship

Bronze's claim ("loads, produces a sensible result") is not model-specific — no model-change check applies to it. Gold's claim is already immune by construction (§Context 2). That leaves **Silver** as the one tier where a stored `vendor`/`model` (ADR-0146 §4) can go stale independently of content: a Silver row recorded against the collective's default at the time reads as proof against a model that may no longer be what `resolveLLM` would pick today.

The check: if the skill's latest passing Silver row did **not** pin an explicit `target_vendor`/`target_model` (ADR-0146 §3 amendment — i.e. it rode the default chain, recorded on `skill_evals.model_pinned`), compare its stored `vendor`/`model` to the current default. A mismatch sets `stale = true` with a distinct reason (`"model_changed"` vs. `"content_changed"`) so the UI copy can say the true thing ("re-run — the default model changed since this passed") instead of the misleading "the skill changed" message content-staleness uses. A Silver row that *did* pin an explicit target is exempt from this check for the same reason Gold is — an explicit pin cannot drift under an unrelated default-chain change.

**Built scope, narrower than the ideal:** the comparison this shipped with reads only `collective_llm_defaults` — the collective tier of ADR-0119's three-tier chain (partner default → collective default → platform env, resolved end-to-end by `resolveLLM` in the gateway). The registry service (where `SkillLifecycle` lives, alongside `SkillGrade`) has no access to the gateway's `llmDispatchStore` seam or the platform-env fallback, and replicating `resolveLLM`'s full precedence correctly (including which partner "owns" the eval harness run) was judged higher-risk than useful for a first cut — a subtly wrong full-chain replication would produce confident-looking but incorrect staleness flags, which is worse than the narrower check's known blind spot. Practically: a drift caused by a partner-level default override or a platform-env change will not be flagged; a drift caused by the collective's own configured default (the common case — the tier most collectives actually set) will be. A conservative false negative here beats a false positive. Widening this to the full chain, if the blind spot proves to matter in practice, is additive — not a redesign.

### 3. Grade/shield become an explicit response shape, not a bare string

`GET /v1/skills/{id}` (or wherever the current grade string is embedded — the existing skill-detail response) gains a structured field in place of the bare grade string:

```json
"lifecycle": {
  "grade": "silver",
  "grade_stale": true,
  "grade_stale_reason": "content_changed",
  "shield": "clean",
  "shield_stale": false
}
```

This is the "first-class skill state" the issue asks for: today a caller (the web skill list, the marketplace browse card, ADR-0133 §4) gets a grade string with no way to know if it is trustworthy right now; after this slice the same read exposes staleness as a first-class sibling of the grade, not something a client has to separately infer by cross-referencing timestamps it doesn't have. No new table backs this — it is the same live-derived read `SkillGrade` already does, widened by one boolean each for grade and shield, per §1/§2.

**Web:** each of the three Tests-tab panels (Bronze/Silver/Security — Gold already has its own regressed-banner precedent from ADR-0146 §11) gets the same stale banner treatment on `*_stale: true`, with copy driven by `*_stale_reason` ("content changed since this passed" / "the default model changed since this passed"). The marketplace browse card (S8, ADR-0147) and skill list badge get a small "stale" indicator (a dimmed badge or a corner mark) rather than hiding the grade — consistent with the decision to keep stale history visible, not erase it.

### 4. CI: `skills-check.sh` gains a static evals-schema conformance check

Scope stays deliberately narrow: `tools/skills-check.sh` covers git-shipped plugin trees, which have no DB row and therefore no live grade or shield to check — extending it to *compute* a grade would require running the live eval engine in CI against every shipped skill on every push, which is out of scope (metered LLM spend in CI, and a different trust model than "this skill is authored and graded through the IDE"). What CI *can* enforce statically, and doesn't yet, is that every shipped `evals/evals.json` parses under the same case shape the Go eval engine (`skill_eval_cases`, ADR-0140) expects — catching a malformed or drifted evals file before it either fails silently at import time (ADR-0133 §4's internal-marketplace import path) or misleads a Partner who copies a shipped skill's evals as a template. This is a sixth check added to the existing five in `skills-check.sh`'s header comment, using the same `evals/evals.json` schema `libs/skillspec` already validates against for DB-authored skills — a shared schema check, not a new one invented for this slice.

## Consequences

**Positive**
- Closes the exact gap ADR-0133 named and deferred, using the mechanism ADR-0146 already proved (`skillContentHash`, stored-hash-vs-current comparison) rather than a new invalidation design — three tiers, one pattern.
- Grade/shield history is never destroyed or silently downgraded on edit — a Partner can still see "this passed once," which matters for audit trails and for not punishing an in-progress edit with a scary red badge before they've even saved.
- The model-change check is scoped to exactly the one tier that needs it (Silver's default-chain rows), rather than over-applying to Bronze (no model claim) or Gold (already pin-immune).

**Costs / deferred**
- Two new columns and one extra read per grade/shield rollup call — cheap (a hash comparison, no LLM call) but not free; on hot paths (skill list, marketplace browse) this is N extra `SkillContentHash` queries for N skills, acceptable at current scale, worth revisiting if a skill list ever needs to page through hundreds of rows in one request.
- Staleness does not *fix* anything — it is a signal, not an automatic re-run. A stale Bronze/Silver/shield badge sits stale until a Partner clicks re-run (or, for Gold, until the next hourly sweep tick). Auto-re-running Bronze/Silver on every edit was considered and rejected here as unbudgeted metered spend the Partner didn't ask for — consistent with ADR-0133 §1's cost-honesty principle ("the Partner opts into spend by choosing to climb").
- The CI addition is intentionally static-only; it does not close the loop between "a shipped skill's evals are well-formed" and "a shipped skill would actually pass Bronze/Silver" — that loop only closes once/if a shipped skill is imported through the DB-backed path (ADR-0133 §4), at which point it earns a real, live grade like any other.
