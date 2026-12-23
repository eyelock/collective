# ADR-0133 — The Skills IDE: Medallion grades on a cadence, a security shield, and an internal skills marketplace

**Status:** Accepted
**Implementation:** Implemented — S1 authoring shell (#342), S2a Sovereign injection (ADR-0138, #364/#379), S2b Bronze (ADR-0156, #381), S3 Silver (ADR-0140, #399), S4 trigger-evals (ADR-0142, #401), S6 security shield (ADR-0145, #406), S7 Gold (ADR-0146, #408), S8 marketplace (ADR-0147, #409), S8b external import (ADR-0152, #407/#412), S9 lifecycle invalidation (ADR-0148, #410) all merged to develop (epic #341)
**Date:** 2026-06-26
**Builds on:** ADR-0081 (skillspec — the spec in code), ADR-0062 (plugin model / per-workspace skill encryption / workspace git endpoint), ADR-0132 (shared foundations plugin), ADR-0117 + ADR-0118 (true-cost metering — the eval engine's billing rail), ADR-0061 (concierge orchestration — the agent-run path the eval engine reuses), ADR-0085 (store→skill packaging of `references/`/`assets/`)
**Relates:** ENH #318 (partner-skills audit + evals — a subset of this), the deferred script-execution sandbox, ADR-0138 (Native runtime mode — the vendor-hosted alternative to a platform-built sandbox, see §3 below), milestone v0.6

---

## Context

Skills are the platform's unit of portable expertise (ADR-0062/0132), but today *building* one is a developer act. The machinery exists yet is scattered and dev-only: `libs/skillspec` validates against the agentskills.io spec (ADR-0081), `tools/skills-eval/run.sh` runs the canonical with-skill-vs-baseline eval loop by shelling out to the `claude` CLI on a laptop, `tools/skills-check.sh` lints in CI, and `services/web` already ships a tabbed skill editor — but none of it is connected, visible, or usable by a non-technical Partner. There is no way for a Partner to (a) *see* a skill they authored actually helping their agent, (b) know whether it is any good, (c) *trust* a skill someone else made, or (d) import one.

Meanwhile the ecosystem matured fast (the agentskills.io spec + the `skill-creator` eval method; strong OSS for linting/eval/security/import; the OWASP **Agentic Skills Top 10**), and confirmed the genuinely-missing pieces are the same everywhere: a legible quality signal, security auditing of imported instructions *and* scripts, and an on-ramp a non-coder will actually climb. The eval/lint/import engines are largely solved in OSS; the integrated, trustworthy, non-technical *experience* is not.

The strategic risk is scope: "a Skills IDE" can mean everything. This ADR fixes the v0.6 cut and the architecture posture so the slices that follow stay coherent. The experience it serves is a maturity arc — **author → prove → capture-from-use → refine → import → share** — entered through authoring and deepened by capturing the good things a Partner's agent already does.

## Decision

Make the Skills IDE a first-class **web** surface (elevating the existing editor, not greenfield), structured around four decisions.

**1. Medallion grades on a cadence — the user-facing quality ladder.**
Every skill carries a grade that is *earned and visible*, modelled on data-engineering's Medallion tiers and distinguished by rigour **and test cadence**:
- 🥉 **Bronze — valid + works.** Passes `libs/skillspec` (ADR-0081) and one live smoke run shows the agent loading the skill and producing a sensible result. Computed **on save**; cheap.
- 🥈 **Silver — tested.** Has `evals/evals.json` whose assertions pass, a description that reliably *triggers*, and a measured win over the no-skill baseline. Run **on demand** (the Partner clicks "test it"; metered).
- 🥇 **Gold — continuously proven.** The full agentskills.io rigour (multi-run statistical evals, train/validation description tuning) re-run **on a schedule** against the live model, alerting on regression. Its real product is **model-drift protection**: a skill tuned on one model is re-proven as models change underneath it — the model-side twin of OWASP AST07 update-drift. Recurring cadence, recurring cost.

The ladder *is* the retention loop: each rung names the next ("you're Bronze — add one test to reach Silver"), and the cadence makes cost honest — the Partner opts into spend by choosing to climb, only ever paying for the rigour they ask for.

**2. A security shield — a separate safety axis, not a fourth metal.**
Quality and safety are orthogonal: a skill can be Gold *and* malicious. So safety is a distinct 🛡️ **shield** (audited-clean vs unreviewed) shown *beside* the grade, never folded into it (Bronze must never read as "unsafe"). On a Partner's own skills the shield is informational; on an **imported** skill it is a **gate** (no clean shield → no install). The audit applies the OWASP Agentic Skills Top 10 as its finding taxonomy, with rule provenance borrowed from the OSS scanners, and explicitly owns the two blind spots every scanner shares — **AST05 untrusted-external-instruction redirection** and **AST07 update-drift** — as the differentiators. Whether the analyzer ports those rules into Go or shells out to a sandboxed scanner is a slice-level decision with its own ADR.

**3. A Go-native eval engine reusing the metered agent runtime.**
The platform already runs and meters agents (ADR-0061 concierge / ADR-0038 dispatch / ADR-0117-0118 true-cost). An eval is therefore *"run a metered agent twice — with the skill and without — observe which skill loaded, grade the outputs, record the delta"* — something the platform already does, **not** a Node eval framework (Promptfoo) bolted into the serving path. Because the platform owns the runtime it observes skill invocation **directly** (no client-side instrumentation hack). Grading is LLM-judge (a metered model call) for subjective assertions plus deterministic Go checks for mechanical ones; results persist in `benchmark.json`-shaped records. We borrow OSS for exactly one leg — **security analysis** — and build everything else in Go, in-process, fail-closed, **no new build pipeline**.

**4. v1 is the internal collective marketplace; external import + script execution are deferred.**
v1 scope is *Partners importing each other's (and a Collective-blessed catalog's) skills*, riding the existing per-workspace-encrypted git endpoint (ADR-0062) and the ownership/nomination rails. **Trust is computed by the house** — every skill's grade and shield are platform-computed — so v1 sidesteps arbitrary untrusted code entirely. The non-technical import experience is app-store-shaped: *browse → grade + shield + a plain-English permission card ("this skill can: run scripts, access the network") → install*. Deferred to a later tier (named here so the line is explicit): **open external import** (arbitrary git URL / agentskills.io directory / uploaded `.skill`) and the **script-execution sandbox** it requires (the parked d1 work — since resolved in *direction*, not yet in *build*: ADR-0138's Native runtime mode delegates script execution to the agent's own LLM vendor sandbox — Anthropic `container.skills`+`code_execution`, OpenAI `shell`+`environment.skills` — instead of the platform operating one; Proposed, not built). Consequently `scripts/`/`references/`/`assets/` are first-class *authored* artifacts in v1 — **stored, validated, and security-scanned** — but the platform does **not execute scripts remotely** (the deferred sandbox). The execution path that *does* exist is **client-side**: a Partner pulls the agent + skills bundle down the ADR-0062 git endpoint and runs it in their own harness, where scripts execute on *their* machine under *their* trust (the existing `tools/skills-eval` local path is the technical-user form of this). So a script-bearing skill earns its *remote* grade on static conformance + audit, while full execution is available locally once pulled — and the security shield is precisely the **informed-consent gate before pull-and-run**: the import permission card ("this skill can: run scripts, access the network") matters *because those scripts will run on the user's own system.* The platform never executes untrusted scripts; the user does, on their own box, after seeing the house's audit.

## Consequences

**Positive**
- A non-technical Partner gets the whole arc in one place — author → prove → capture-from-use → refine — building on surfaces that already exist (the editor, `libs/skillspec`, the eval loop, metering).
- The grade is a trust signal that *travels with* a skill, filling the provenance gap the ecosystem leaves open; the shield makes v1 import safe-by-construction.
- Drift-protected Gold keeps delivering value after a skill is first proven.
- The architecture stays coherent — Go, in-process, metered, fail-closed — with one external dependency (security analysis), sandboxed.
- ENH #318 (partner-skills evals) becomes a down-payment on this, not separate work.

**Costs / deferred (deliberately, to hold scope)**
- The on-demand and continuous cadences add a metered, schedulable agent-run workload the platform must drive as a first-class job — new infra (scheduling + regression alerting via ADR-0122).
- External import and *remote* script execution (the sandbox) are explicitly out of v0.6; until the sandbox lands, a script-bearing skill earns its *remote* grade on static conformance + audit — full execution is the client-side pull-and-run path (ADR-0062 bundle on the user's own machine), with the shield as the pre-run consent gate.
- The security analyzer's port-vs-shell-out choice, and the exact rubric thresholds (what "beats baseline" means numerically, how many runs Gold requires), are slice-level decisions with their own ADRs.
- Grade and shield are visible, derived state that must be **recomputed on edit and on model change** — stale-grade invalidation is a real lifecycle concern (apply the lifecycle-invariant-sweep discipline: a new model release is a birth event for every Gold skill's regression run).
