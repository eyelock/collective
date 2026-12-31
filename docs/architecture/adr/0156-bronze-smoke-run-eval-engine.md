# ADR-0156 — Bronze smoke run: the in-platform eval engine MVP (🥉 grade)

**Status:** Accepted
**Implementation:** Implemented (PR #381, S2b). Stacked on S2a (ADR-0138 runtime injection). **Amended by ADR-0140 (S3):** the Bronze run endpoint `POST /v1/skills/{id}/bronze` moved to `POST /v1/skills/{id}/evals/runs/bronze` (a path rename) when all eval surfaces were grouped under `/evals`.
**Date:** 2026-06-27
**Formerly numbered:** ADR-0139 — renumbered 2026-07-04 (ADR-cleanup #434) to resolve a collision with ADR-0139 (list-pagination Link-header standard), the pervasively-referenced pagination convention that keeps the number.
**Builds on:** ADR-0133 (Skills IDE — the Medallion ladder; this is the S2 grade leg), ADR-0138 (runtime skill injection — Bronze observes the skill load it provides), ADR-0081 (skill-spec conformance — the "valid" half of Bronze), ADR-0061 (agent runtime — the run path), ADR-0117/0118/0119 (true-cost metering + key-source resolution — who pays the run)
**Relates:** #343 (S2b), #341 (Skills IDE epic), #364 (S2a)

---

## Context

ADR-0133 defines 🥉 **Bronze** as the first rung of the Medallion ladder: a skill that is **valid + works** — passes `libs/skillspec` (ADR-0081) AND one live smoke run shows the agent **loading the skill and producing a sensible result**. The S1 editor already renders a placeholder **"Ungraded"** chip waiting for this. S2a (ADR-0138) just made a skill *observably load* into a metered run — the hook Bronze needs. What's missing: an engine that performs the smoke run, judges it, stores a grade, and surfaces it.

ADR-0133 sketched Bronze as "computed **on save**; cheap" and the engine as "reuse the metered agent runtime — an eval = run a metered agent twice, with/without the skill." Two slice-level refinements are decided here.

## Decision

**1. Cadence — on-demand, not on-save (refines ADR-0133).** Bronze is earned by an explicit **"Run Bronze"** button in the skill editor, not automatically on every save. Rationale: a smoke run spends real tokens; auto-on-save bills the Partner on every keystroke-save and couples authoring latency to a model round-trip. On-demand keeps the ADR-0133 principle that *the Partner opts into spend by choosing to climb* — and makes the cost honest at the moment of the click. (Silver/Gold remain on-demand/continuous per ADR-0133; this keeps the whole ladder Partner-initiated.)

**2. Substrate — one metered run with the skill loaded.** Bronze = `skillspec` passes **and** one smoke run via the **metered agent runtime** (ADR-0061), with the graded skill injected exactly as a real run would (ADR-0138 Sovereign composition), succeeds — i.e. the skill loaded and the model returned a non-empty, non-error result. Bronze is the **single-run** floor; the *twice, with/without, baseline-beat* comparison is **Silver (S3)**, not here. The platform owns the runtime, so it observes the skill load **directly** (no client-side instrumentation): the eval records whether `composeSkillsContext` actually injected the skill body for that run.

**3. The smoke harness.** The skill being graded may be attached to zero agents, so Bronze does not require an attached agent. The run uses a **synthetic, in-process eval-harness persona** (a transient harness with a minimal neutral system prompt — *not* a seeded DB agent, so nothing to provision per collective) into which the engine injects *only the graded skill*, prompted with a generic exercise derived from the skill (its `frontmatter.description`, falling back to "Demonstrate this skill on a representative task."). It runs the same dispatch path as a real invocation (resolve LLM → inject → meter) but bypasses ACL resolution (there is no real target agent), so the grade reflects the skill itself, not whatever persona it happens to ride. The model resolves for the triggering Partner (the harness carries the Partner as its owner for ADR-0119 resolution); who pays, and so whose key is used, is §4.

**4. Cost — billed to the runner, or paid by the collective.** *(Amended 2026-12-29, [#326](https://github.com/eyelock/collective/issues/326).)* The smoke run meters exactly like any agent run (ADR-0117/0118). One collective setting, `collective_eval_settings.eval_payer`, says who pays for a skill eval run a member starts: `member` (the default) or `collective`. Any member reads it with `GET /v1/evals/settings`; changing it (`PUT`) needs `billing:configure`, as the cost-distribution policy does (ADR-0033 §2).

| | `member` | `collective` |
|---|---|---|
| Key, in order (ADR-0119) | the runner's own, the collective's, the platform's | the collective's, the platform's. The runner's own key is never used |
| Usage record | `owner_partner` is the runner; `payer` is `member` | no `owner_partner`; `payer` is `collective` |
| Cost split (ADR-0118) | the runner's under `usage_proportional` and `agent_owner` | shared evenly under every method |

- The payer is decided when the run starts. It is stored on the run (`skill_evals.payer`, and on a queued job) and on each usage record (`llm_usage.payer`), so a later change of the setting changes no past or queued run.
- A run with no usable key does not start: the answer is **409** with the reason, and nothing is recorded. This holds for both payers.
- The setting covers Bronze and Silver runs (with their trigger evals) and Gold checks that a member starts by hand (ADR-0146 §6).
- It does not cover scheduled Gold runs, routing sweeps, skill-drafting calls (suggest, improve, capture).
- *(Amended 2026-12-31, [#38](https://github.com/eyelock/collective/issues/38).)* It covers agent eval runs too (ADR-0177 §8). They store their payer on `agent_evals.payer`, and take no estimate code.
- The model is chosen as before, so the runner's default model still applies when the collective pays. If neither the collective nor the platform has a working key for that vendor, the run does not start.

*(Amended 2026-12-30, [#326](https://github.com/eyelock/collective/issues/326).)* **The cost before and after a run.** `GET /v1/skills/{id}/evals/estimate` gives one dollar amount for the answers and the grading, the model names, who is billed and whose key pays. The amount comes from the last run's tokens per case on the same model; without one, from the length of what is sent and the full answer allowance. A model with no price gives `no_price_set`, never \$0. The estimate carries a short code for the suite, the model, the payer and the key. A skill run a member starts must send the code: without one it is refused (428), and with one that no longer matches it is refused with the new estimate (409). Bronze with no usable key is the exception: there is no estimate to take a code from, so the code is not checked. No model is called; the start is refused for the key or, for a skill that fails the spec, recorded as failed. Scheduled Gold runs and routing sweeps have no member, and need none. The estimate is not a spending limit. After the run, the cost is the sum of the run's usage records (`llm_usage.eval_run_id`), stated only when every call the run made is in the ledger.

The per-run token cost + \$ is shown on the result ("Bronze · ~N tokens · \$X").

**5. Storage — live grade, never stale.** A `skill_evals` row records each Bronze attempt (skill_id, kind=`bronze`, outcome, the run's output excerpt, skill-loaded flag, token/cost snapshot, who ran it, when). The skill's **current grade** is derived from its latest passing Bronze eval (no denormalised "grade" column that can rot); a skill edited after earning Bronze shows Bronze **as of** that run, with a "re-run to re-confirm" affordance (the drift story Gold/S7 formalises).

**6. Surface.** The editor's placeholder **"Ungraded"** chip becomes **🥉 Bronze** once earned, with the "here's what it did" panel: skill-loaded ✓, the smoke prompt, the model's reply excerpt, and the cost line. A failed run explains why (skillspec errors, or the run errored / the skill didn't load) and stays Ungraded.

## Consequences

**Positive**
- The first magic moment lands: a non-coder clicks one button and *sees their skill actually used* + graded — the retention hook ADR-0133 is built around.
- Reuses the S2a metered runtime + ADR-0119 metering wholesale; the engine is an orchestrator, not a new execution path.
- Single-run Bronze is genuinely cheap and the floor S3/S4/S7 build on (the same harness, more runs + judging).
- Live-derived grade avoids stale-state sweeps (consistent with the ADR-0138 live-resolution stance).

**Costs / deferred**
- A smoke run is real spend; mitigated by on-demand, a named payer (§4) and a visible cost line.
- The harness is a synthetic in-process persona (no seeded fixture, no per-collective provisioning) — it bypasses ACL resolution, so the eval path is deliberately distinct from `/v1/interact` and must stay tenant-scoped on its own (the skill load is gated to the caller's collective).
- Deviating from ADR-0133's "on save" is deliberate and recorded here; if product wants auto-grade later, it's an additive trigger on top of this engine.
- Silver/Gold (baseline-beat, continuous regression, drift) are explicitly **out of scope** — S3/S4/S7.
