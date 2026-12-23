# ADR-0142 — Trigger-evals + description optimization (Silver, the "reliably triggers" half)

**Status:** Accepted
**Implementation:** S4 of epic #341; issue #345
**Date:** 2026-06-30
**Implements:** ADR-0133 §Grade ladder — the Silver tier's *"a description that reliably triggers"* clause, deferred out of S3
**Builds on:** ADR-0140 (S3 — the eval loop, `evals_json`, the scorecard, River jobs), ADR-0138 (runtime skill injection), ADR-0081 (skill-spec), S1's `libs/skillspec/advice.go`

---

## Context

ADR-0133 defined Silver as *"tested — has `evals/evals.json` whose assertions pass, **a description that reliably triggers**, and a measured win over the no-skill baseline."* ADR-0140 (S3) shipped the assertions-pass and beats-baseline halves and **explicitly scoped the Silver grade to those two**. This slice is the third clause: **does the skill's `description` reliably cause the skill to be reached for?** — and the authoring loop that improves it.

Two things already exist and frame the work:

1. **S1 coaches descriptions, but never measures them.** `libs/skillspec/advice.go::Advise` emits advisory (never-gating) suggestions — "say WHEN to use this skill, not just what", "don't be generic". It's heuristic and static. S4 turns "is this description good?" from a heuristic into a *measurement*.

2. **The load-bearing nuance — on the Sovereign path, injection is wholesale.** `composeSkillsContext` (ADR-0138) injects the **full body of every enabled skill** into the run context regardless of its description; the model does **not** select skills by description at runtime here. So on-platform, a description does **not** gate runtime loading. Where the description *does* decide whether a skill fires:
   - **Exported/portable use** — when a Partner pulls their plugin down the ADR-0062 git endpoint and runs it in a real vendor harness (Claude Code etc.), the vendor's skill-discovery reads the `description` to decide when to load it. This is the dominant real-world trigger surface.
   - **The future Native path** (deferred, ADR-0138) — same vendor-discovery semantics.
   - **Multi-skill discrimination** — even with wholesale injection, when an agent carries several skills the model still needs each description to know *when each applies*; a vague/overlapping description makes the model misapply or ignore it.

   So "reliably triggers" is a real, measurable quality — it just isn't an on-platform runtime gate. S4 measures the description's **discriminative power**, which is what portability and multi-skill correctness both depend on.

---

## Decision

### 1. Trigger score is a third Silver gate (Q1 — resolved: gate)

The trigger score is a **hard Silver condition** alongside pass-rate ≥ threshold and beats-baseline. Threshold: 75% of eval-case prompts must select this skill over decoys. When decoy generation fails entirely (LLM infra failure), the gate is skipped (nil result) so infrastructure failures never block a valid run.

### 2. Trigger mechanic — description-selection among synthetic decoys (Q2 — resolved)

A trigger-eval measures the **description alone** (body excluded): given this skill's `description` presented alongside *decoy* descriptions and a realistic prompt, would an LLM router select this skill?

- **Positive prompts** — reuse the `evals/evals.json` case prompts (S3 suite).
- **Decoy descriptions** — always LLM-generated synthetic near-misses (`syntheticDecoyPrompt`), supplemented by sibling-skill descriptions when available (up to 5).
- **Judge** — one LLM "router" call per prompt: present `[this description, …decoys]` + the prompt, reply with the selected index; index 0 = this skill selected correctly.
- **Score** — correct selections / total prompts, rounded to 2 decimal places.

### 3. Decoys — always synthetic, no minimum skill count (Q3 — resolved)

Always generate synthetic near-miss decoys via one LLM call (`syntheticDecoyPrompt`) so the trigger gate has no minimum sibling-skill requirement. Sibling descriptions from the same workspace are merged in as additional decoys when available. Deduplication is applied before judging.

### 4. Both coaching and optimization (Q4 — resolved)

- **Coach (always on, free)** — S1's `advice.go` advisory suggestions remain in the editor; `skillspec.Advise` also runs as a preflight on Silver submit.
- **Optimize (on-demand, metered)** — "Improve description" button drafts 2–3 candidate descriptions, scores each with a trigger-eval against the eval-case prompts, returns them ranked by trigger score. The Partner edits/accepts; nothing auto-saves.

### 5. Folded into the Silver run with preflight (Q5 — resolved)

The trigger leg runs **inline within the Silver worker** after the assertion/check loop — one click, one cost notice. A separate "trigger-only" run type is not introduced.

**Preflight on Silver submit:** Before queuing the River job, the Silver submit button calls `skillspec.Advise` (free) against the current description. If issues are found, a warning fragment (`fragment_silver_precheck`) is shown with an escape hatch ("Run anyway"). The Partner can bypass with `?bypass=1`.

---

## Implementation

### New files
- `services/gateway/skill_trigger.go` — pure trigger functions (decoy prompt, judge prompt, verdict parsing, score) + improve-candidates helpers
- `services/gateway/skill_trigger_test.go` — unit tests for all pure trigger functions
- `services/gateway/skill_silver_improve.go` — `handleImproveDescription` HTTP handler

### Modified files
- `services/gateway/skill_silver.go` — `benchmarkDoc.Trigger *triggerSummary`; `silverGrade(b, threshold, trig)` extended with trigger gate; `LoadSiblingDescriptions` added to `silverStore` interface
- `services/gateway/skill_silver_worker.go` — `runTriggerLeg` method; `silverGrade` call updated
- `services/gateway/skill_eval_store.go` — `pgxSilverStore.LoadSiblingDescriptions` SQL impl
- `services/gateway/skill_silver_test.go` — `fakeSilverStore.LoadSiblingDescriptions`; `silverGrade` calls updated; trigger gate tests added
- `services/gateway/main.go` — `POST /v1/skills/{id}/description/improve` route
- `services/web/handlers_evals.go` — preflight in `handleSilverRunWeb`; `handleImproveDescriptionWeb`; `gwRun.Benchmark.Trigger`; scorecard trigger panel
- `services/web/main.go` — `POST /workspaces/{slug}/skills/{id}/description/improve` route
- `services/web/templates/skill_editor.html` — "Improve description" button; `fragment_silver_precheck`; `fragment_improve_description`; trigger panel in scorecard

### No new migration

The trigger result lives in `skill_evals.benchmark JSONB` (flexible envelope from S3). No new tables or columns are needed.

### Trigger threshold

75% (`triggerThreshold = 0.75` in `skill_silver_worker.go`). Not yet configurable per-collective — a future Gold-tier concern.

---

## Consequences

**Positive**
- Closes ADR-0133's third Silver clause with a *measurement*, not a heuristic.
- Reuses the entire S3 spine (River, scorecard, metering, store) — trigger is a new judge leg, not new infrastructure.
- The optimize loop turns description quality into a closed feedback loop.
- Preflight integrates the existing free `skillspec.Advise` coaching into the Silver flow.

**Costs / constraints**
- Another metered LLM surface; the optimize loop is N candidates × trigger-eval each.
- A model-judged routing score is inherently noisier than deterministic checks — infra failures skip the gate rather than blocking the run.
- Decoy quality drives signal quality: future work could let Partners supply `negatives` explicitly (deferred).

**Deferred**
- Per-collective configurable trigger threshold (currently hard-coded at 75%).
- Author-supplied `negatives` in `evals.json`.
- Auto-rewriting `name`/when-clause beyond the `description`.
- Continuous trigger re-measurement on model change (Gold cadence, S7).
