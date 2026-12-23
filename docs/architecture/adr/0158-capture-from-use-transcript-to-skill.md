# ADR-0158 — Capture-from-use: turning a concierge transcript into a skill (S5)

**Status:** Proposed
**Implementation:** S5 of the Skills IDE Medallion epic (#341); issue #346
**Date:** 2026-07-04
**Builds on:** ADR-0133 (Skills IDE — names capture-from-use as the retention half of the authoring↔capture loop, §S5), ADR-0140 (Silver on-demand evals — the metered "draft, save nothing" pattern this copies: `resolveLLM` → `invokeAgent` → emit-usage, response is a draft the Partner adopts, nothing persists until a later explicit save), ADR-0117/0118 (llm.usage ledger + true-cost distribution — the billing spine the metered draft rides), ADR-0062 (per-workspace-encrypted skill bodies — the crypto boundary the "append" read-modify-write crosses)
**Relates:** ADR-0152 (external skill import — the sibling create-and-redirect flow this reuses on the "new" path), ADR-0058 (the Concierge front door whose transcript is the raw material), ADR-0146 (`llm_usage.eval_kind` — the per-kind spend column capture reuses)

---

## Context

ADR-0133 frames the Skills IDE as an authoring↔capture loop: authoring is deliberate (a Partner sits down to write a skill), capture is opportunistic (a Partner just solved something in a live Concierge conversation and wants to keep the know-how before it evaporates). Every slice so far built the authoring side — the editor, Bronze/Silver/Gold grading, the security shield, marketplace, external import. S5 is the first capture slice, and #346 scopes it to exactly two moves a Partner can make from a concierge conversation:

1. **"Turn this into a skill"** — draft a brand-new skill from the whole transcript.
2. **"Add that correction as a gotcha"** — draft a short addendum for a skill the Partner already owns.

The distilling is done by a real, metered LLM call — not a raw transcript dumped into the editor. A transcript is a conversation ("how do I…", "try X", "no, that broke", "ah, Y works"); a skill is reusable instruction to a future agent. Turning one into the other is model work, and it is billed like the other authoring assists.

## Decision

**One metered gateway call drafts content from the transcript; the web layer owns all persistence and all human review. Nothing the model drafts is ever saved without a Partner's explicit act.**

### 1. Gateway — `POST /v1/skills/draft-from-transcript`, metered, saves nothing

Modeled byte-for-shape on `handleSuggestEvals` (ADR-0140): resolve the caller's LLM, invoke a small drafter agent, emit one usage event, return the draft. Body `{"transcript": string, "mode": "new"|"append", "skill_id"?: string}`; response `{"content": string}`.

- **`mode="new"`** prompts for a complete SKILL.md (YAML frontmatter + Markdown body) distilled from the transcript as instructions to a future agent. No `skill_id`.
- **`mode="append"`** requires `skill_id`; it loads the skill's current body through the same `evalLoader.loadSkillForEval` seam Bronze/Silver use (collective-scoped, decrypted) and prompts for **just a short gotcha/correction snippet** — never a rewrite. The existing body is context, not something the model is asked to reproduce.

The handler **persists nothing** — same contract as `evals/suggest`. The draft is a proposal the Partner adopts (or not) downstream.

### 2. Metering — capture bills on the eval source bucket with `eval_kind="capture"`

The draft call reuses `emitEvalLLMUsage` (ADR-0140) via a thin `emitCaptureLLMUsage` wrapper that passes `eval_kind="capture"`. This is a deliberate choice over minting a new `llm.usage.source` value:

- "Billed the same way eval-suggestion is" (the #346 requirement) is most literally satisfied by riding the **same `source="eval"` bucket** — same ledger path, same price-book join, same true-cost distribution (ADR-0118), no new source enum to teach the meter, the pricing book, or the cost UI about.
- `eval_kind` (ADR-0146) is the column that already distinguishes `bronze`/`silver`/`gold` spend per skill; `capture` is simply a fourth kind on the same axis, so "how much has capture cost this collective / this skill" is queryable the moment it ships, with zero schema change.
- On `mode="new"` there is no skill yet, so `skill_id` is empty → NULL in the ledger (the shape the `llm_usage` insert already accepts for concierge-discovery rows). On `mode="append"` it is the target skill's id, so append spend attributes to the skill it refined.

**No migration.** Capture introduces no new column, table, or enum value.

### 3. Web — two modes, one hard rule: an LLM edit to *existing* content never auto-saves

The capture flow is a small page/flow at `GET/POST /concierge/capture`, reached from a 4th item in the Concierge transcript menu. The transcript is assembled **server-side from the session's concierge turns** (ADR-0058's `conciergeTurn` list — the same source the drawer renders), not carried from the client: `/concierge/capture` is a full-page navigation, so the drawer's DOM transcript is gone by the time the page loads, and the session already holds the authoritative turns. The Partner picks a workspace they can author in and a mode:

- **`mode="new"`** → parse the drafted SKILL.md (reusing `libs/skillspec.SplitFrontmatter` + the YAML→JSON frontmatter conversion the registry importer already does), create the skill via the existing workspace skill-create endpoint, and redirect to its editor — **the exact create-and-redirect pattern S8b import (ADR-0152) uses.** A freshly-created skill is the Partner's own new content; landing them in the editor to review-and-save-more is the normal authoring entry point.

- **`mode="append"`** → **do not auto-save.** Read the target skill's current body, append the drafted snippet, stash the result on the session keyed by skill id, and redirect to that skill's editor with the appended body **pre-loaded into the body textarea, unsaved**. The editor shows an informational banner; the Partner must click Save (the existing full-body PUT) to persist. The stash is one-shot — a plain refresh reverts to the saved body.

**Why append is different from new.** A new skill has no prior state to corrupt — the Partner is creating, and the worst case of a bad draft is deleting a skill they just made. An append *mutates a Partner's existing, possibly graded, possibly attached content*. An LLM-drafted change to something a Partner already authored and trusts must be presented as a reviewable diff they consciously accept, never a silent PUT — the same instinct behind ADR-0152's "no owner to approve → hard automated gate", applied to the inverse case: here there *is* an owner, they are right there, so the decision is theirs to make explicitly. Auto-saving an LLM edit to existing content is the one thing this slice refuses to do.

### 4. Explicitly not in this slice

- **No concierge-service (`services/concierge`) changes** — the transcript comes from the current web session's rendered turns, not a durable cross-session transcript store. No transcript persistence is built.
- **No registry schema/API changes** — skill create/update endpoints already exist and suffice.
- **No append/patch API on the skill body** — append reads the full body, appends web-side, and (on the Partner's Save) PUTs the whole body through the existing endpoint, exactly as a manual edit does.
- **Eval pre-population** (ADR-0133 notes capture "benefits from S3") — firing S3's `evals/suggest` after a `new` capture is a nice-to-have, not required for #346, and is left as a follow-on.

## Consequences

**Positive**
- The retention half of ADR-0133's loop finally exists: know-how surfaced in a conversation can become a durable, gradable skill in two clicks, drafted by a model rather than hand-transcribed.
- The metered-draft path, the create-and-redirect path, and the frontmatter parser are all reused from shipped slices (ADR-0140, ADR-0152, the registry importer) — the genuinely new code is one gateway handler, one web flow, and the session stash.
- Capture spend is attributable per-collective and per-skill from day one via the existing `eval_kind` axis, with no migration.

**Costs / deferred**
- The "new" draft trusts the model to emit a well-formed SKILL.md; a malformed draft surfaces a parse error and costs the Partner a re-draft (a metered call). Tolerated: the prompt is explicit, a stray code fence is stripped defensively, and the failure is legible rather than silent.
- Capture rides the `source="eval"` ledger bucket, so the `llm_usage.source` constraint must allow `eval`. Migration `20260704194703_llm_usage_source_allow_eval.sql` widens it, and E2E 56 (T56.10) guards it.
- Append lands the Partner in the editor with an unsaved change; if they navigate away without saving, the draft is lost (the stash is one-shot and in-session). This is the intended trade — losing an unreviewed draft is strictly safer than persisting one — but it does mean a metered draft can be spent and then discarded.
