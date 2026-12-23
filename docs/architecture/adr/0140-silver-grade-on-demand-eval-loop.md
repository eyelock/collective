# ADR-0140 — Silver Grade: on-demand eval loop with LLM-judge scorecard

**Status:** Accepted
**Implementation:** Built on `feat/skills-ide-s3-silver` (S3 of epic #341; issue #344) — gateway eval engine + River job runner, web wizard/JSON authoring + scorecard, git-bundle materialisation, E2E chapter 62.
**Date:** 2026-06-30
**Implements:** ADR-0133 §Grade ladder — Silver tier
**Builds on:** ADR-0133 (medallion grades + security shield), ADR-0138 (runtime skill injection — Sovereign path), ADR-0156 (Bronze smoke-run engine + `skill_evals` table), ADR-0117/0118/0119 (true-cost metering — the billing rail evals reuse), ADR-0062 (workspace git endpoint — `assembleBundle` serves skill files from DB records), ADR-0064 (async task pattern — Silver runs are jobs, not synchronous requests), ADR-0125 (HTTP API path conventions — all `/evals/*` paths follow its six rules)
**Relates:** ENH #318 (partner-skills audit + evals — the eval loop here is the platform form of that), `tools/skills-eval/run.sh` (the existing lap-top runner this ADR ports in-process), [agentskills.io/skill-creation/evaluating-skills](https://agentskills.io/skill-creation/evaluating-skills) (the canonical eval spec this ADR aligns with)

---

## Context

ADR-0133 defined the Silver tier as *"tested — has `evals/evals.json` whose assertions pass, a description that reliably triggers, and a measured win over the no-skill baseline"*, and explicitly deferred the numeric rubric to this slice ADR:

> *"The exact rubric thresholds (what 'beats baseline' means numerically, how many runs Gold requires) are slice-level decisions with their own ADRs."*

The eval loop itself is not new. `tools/skills-eval/run.sh` already does exactly what Silver needs: runs each `evals/evals.json` case twice through headless `claude -p` (once with the skill body injected as system context, once with all skills disabled as the baseline), then scores the assertions with an LLM-judge call. Partners on the dev team use it on a laptop; Partners on the platform have no equivalent.

Silver is the act of porting that loop into the platform: in-process Go, metered, web-surfaced, operable by a non-technical Partner without a terminal.

Five design questions were open after Bronze landed:

1. **Where do evals live?** The lap-top runner reads from `evals/evals.json` on disk. The platform needs server-side storage — but the workspace is also exposed as a git endpoint (ADR-0062); any storage decision must reconcile with that.
2. **How are evals authored?** A raw JSON textarea is a developer tool, not a Partner UX. Non-technical Partners need a guided path; power users need the raw format.
3. **What format should the eval engine use?** The agentskills.io spec defines a canonical `evals.json` structure. The platform should align with it, not replace it.
4. **What numbers define Silver, and are they fixed?** ADR-0133 said "beats baseline" — but what percentage pass rate constitutes "tested"? Should the threshold be a platform constant or configurable per collective and per Partner?
5. **How does a Silver run execute?** A Silver run spans multiple LLM calls (two legs × n cases, plus judge calls) and can take minutes. A synchronous HTTP request is the wrong shape — it ties up a connection, offers no progress visibility, and fails ungracefully on timeout.

---

## Decision

Port the with-skill / without-skill eval loop into the gateway as a first-class Silver run (`POST /v1/skills/{id}/silver`), storing evals in the DB with git-bundle materialisation, wizard-first authoring with a power-user JSON escape hatch, agentskills.io-aligned format with a `checks` extension for deterministic verifications, a configurable rubric threshold, and an async job runner for execution.

### 1. `evals/evals.json` format — aligned with agentskills.io, extended with `checks`

The [agentskills.io spec](https://agentskills.io/skill-creation/evaluating-skills) defines the canonical format. The platform adopts it without modification and extends it with one optional array, `checks`, for deterministic verifications — the in-platform equivalent of the spec's "verification scripts".

**Canonical `evals.json` (agentskills.io — unchanged):**

```json
{
  "skill_name": "collective-infra",
  "evals": [
    {
      "id": 1,
      "prompt": "A realistic user message the skill is meant to help with.",
      "expected_output": "Human-readable description of what success looks like.",
      "files": [],
      "assertions": [
        "The response names the registry service port",
        "The response does not contradict the architecture overview",
        "The tone is direct and concise"
      ]
    }
  ]
}
```

All three top-level string assertions go to the LLM judge — exactly as the spec describes. `files` is preserved in the schema for future support (S3 does not execute file-bearing cases; the run returns a `skipped` result for any case with a non-empty `files` array).

**Platform extension — `checks` array (optional, per case):**

`checks` are deterministic Go predicates run against the output with no LLM call. They are the platform's form of the spec's "verification scripts" — reusable, reliable, zero token cost. A case may have both `assertions` (LLM-judged) and `checks` (Go-evaluated); they grade independently and contribute to the same pass/fail aggregate.

```json
{
  "id": 2,
  "prompt": "Return a JSON summary of the three gateway ports.",
  "expected_output": "A JSON object with three port entries.",
  "assertions": [
    "The response describes three services"
  ],
  "checks": [
    {"type": "json_valid"},
    {"type": "contains", "claim": "7100"},
    {"type": "no_error"}
  ]
}
```

Supported check types:

| type | passes when |
|---|---|
| `exact_match` | output equals `claim` (trimmed, case-insensitive) |
| `contains` | output contains `claim` (case-insensitive substring) |
| `json_valid` | output parses as valid JSON |
| `no_error` | output contains no `error:`/`Error:`/`panic:` marker |

`checks` is the extension point; `assertions` stays plain strings per the spec. Unrecognised check types are logged and skipped, not failed, so future check types are backward-safe.

**Result shapes (agentskills.io-aligned):**

The per-case result stored in `skill_eval_cases.assertion_results` mirrors the spec's `grading.json` shape:

```json
{
  "assertion_results": [
    {"text": "The response names the registry service port", "passed": true,  "evidence": "Output includes '7101 (registry)'"},
    {"text": "The tone is direct and concise",               "passed": false, "evidence": "Response begins with 'Great question!'"}
  ],
  "check_results": [
    {"type": "json_valid", "passed": true,  "evidence": ""},
    {"type": "contains",   "claim": "7100", "passed": true,  "evidence": ""}
  ],
  "summary": {"passed": 3, "failed": 1, "total": 4, "pass_rate": 0.75}
}
```

The aggregate scorecard stored in `skill_evals` mirrors the spec's `benchmark.json` shape:

```json
{
  "run_summary": {
    "with_skill":    {"pass_rate": 0.83, "time_seconds": 44.0, "tokens": 3900},
    "without_skill": {"pass_rate": 0.33, "time_seconds": 31.0, "tokens": 2100},
    "delta":         {"pass_rate": 0.50, "time_seconds": 13.0, "tokens": 1800}
  }
}
```

This is stored as a `benchmark` JSONB column on `skill_evals` (added alongside the scalar columns from ADR-0156). The scorecard panel renders these numbers directly.

### 2. Storage — DB is the source of truth; git bundle materialises `evals/evals.json`

Skills are stored in the DB (bodies encrypted per workspace key, ADR-0062). The workspace git endpoint (`githttp.go::assembleBundle`) builds the bundle in memory from DB records — there is no on-disk skill store. `evals/evals.json` follows the same pattern.

**DB storage:** a new JSONB column `evals_json` on the `skills` table (unencrypted — test prompts are not business-sensitive; unencrypted JSONB is queryable for the scorecard and suggest-evals). A `NULL` value means the skill has no evals yet (Silver not unlocked).

**Git bundle materialisation:** `assembleBundle` is extended to include `evals/evals.json` as a virtual file (populated from `evals_json`) in every bundle that carries the skill. A `NULL` `evals_json` produces no file (consistent with how a skill with no scripts produces no `scripts/` directory). This means a Partner who clones their workspace via the ADR-0062 git endpoint gets `evals/evals.json` in the bundle and can run `tools/skills-eval/run.sh` against it locally — the two authoring flows (web wizard and local file edit) share the same underlying format.

There is no two-way sync between the bundle and the DB. The DB is authoritative; local edits to a cloned `evals/evals.json` do not push back to the DB unless the Partner manually updates them in the web editor (or a future write endpoint is added — deferred).

### 3. Eval authoring — wizard-first, JSON editor for power users

The `evals/evals.json` tab in the skill editor presents **two modes** with a mode toggle:

**Wizard mode (default):** A step-through UI that walks the Partner through creating one eval case at a time.

1. **"What should this skill help with?"** — free-text prompt field, with a tip: *"Describe a realistic message a real user would send."* Placeholder text shows a concrete example drawn from the skill's description.
2. **"What does good look like?"** — free-text `expected_output` field: *"Describe the ideal response in a sentence."*
3. **"How will we check it?"** — assertion builder. The Partner types plain-English assertions one at a time (e.g. *"mentions the registry service"*). The platform optionally suggests deterministic `checks` based on the `expected_output` text (e.g. if the expected output mentions JSON, it surfaces a `json_valid` check suggestion). Each assertion/check is shown as a removable chip.
4. **Add another case / Finish** — navigation.

A "Suggest cases" button at the top runs `POST /v1/skills/{id}/suggest-evals` (see §4), populating the wizard with LLM-drafted cases the Partner can edit before saving. The LLM output is pre-loaded into the wizard form, not auto-saved.

**JSON editor mode (power user):** A full-width textarea containing the raw `evals/evals.json`, validated on save. Switching from wizard mode to JSON mode serialises the current wizard state to JSON; switching back parses it. The JSON editor accepts any valid agentskills.io `evals.json`, including the `checks` extension. A syntax error banner blocks save until the JSON is valid.

Both modes write to the same `evals_json` DB column on save. A validation error notice appears if any case is missing an `id`, or has no assertions and no checks.

### 4. Suggest-evals — `POST /v1/skills/{id}/suggest-evals`

The gateway calls the LLM with the skill body and description, asking it to draft 3–5 realistic eval cases in the canonical `evals.json` format (plain `assertions`, no `checks` — those require human intent to be meaningful). The response is `{"cases": [...]}`. The web handler pre-populates the wizard form; the Partner edits and saves explicitly.

The call is metered (Partner-billed via ADR-0119). Cost: one LLM call, no eval execution.

### 5. Async job runner — River (Postgres-native)

A Silver run spans `2 × n_cases` LLM agent dispatches plus up to `n_cases` LLM judge calls. A single 3-case run with subjective assertions is 9 model round-trips; a 10-case run is 30. This is not a request — it is a job.

**River** ([github.com/riverqueue/river](https://github.com/riverqueue/river)) is adopted as the platform job runner:

- **Postgres-native** — jobs are rows in a `river_jobs` table (managed by River's migration); no Redis, no new infrastructure, rides the existing `pgxpool`.
- **Go-idiomatic** — workers are typed structs implementing `river.Worker[T]`; job args are any JSON-serialisable Go type.
- **Retries and dead-letters** — built-in, configurable per job type; consistent with the ADR-0129 bounded-retry discipline the outbox already uses.
- **Scheduled jobs** — River's `PeriodicJob` handles Gold's recurring cadence (S8/S9) with no additional scheduler infrastructure.
- **Observable** — River provides a job state API (`pending`, `running`, `completed`, `failed`, `cancelled`) the web polling loop can query directly.

River runs **inside the gateway process** (an additional `river.Client` and worker pool started alongside the HTTP server in `main.go`). It uses the same `pgxpool`. This keeps the eval engine in the one service that already owns LLM dispatch, skill loading, and billing.

### 6. Silver run — `POST /v1/skills/{id}/silver`

`POST /v1/skills/{id}/silver` is a **job submission endpoint**, not an execution endpoint. It:

1. Loads and validates the skill + `evals_json` (same `evalSkillLoader` seam from ADR-0156). Returns `400` if `evals_json` is null or contains no runnable cases.
2. Inserts one `skill_evals` row with `kind='silver'`, `status='queued'`.
3. Enqueues a `SilverEvalJob{EvalID: …}` via River.
4. Returns `202 Accepted` with `{"eval_run_id": "…", "status": "queued"}`.

The **River worker** (`SilverEvalWorker`) drives execution:

1. For each runnable case (non-empty `files` → `skipped`):
   - **With-skill leg**: `composeSkillsContext` (ADR-0138 sovereign injection) → concierge eval-harness dispatch → capture output + `skill_loaded`.
   - **Without-skill leg**: same prompt, skill list cleared.
   - **Grade**: deterministic `checks` in Go; `assertions` batched into one LLM-judge call per case.
   - Writes one `skill_eval_cases` row.
2. Aggregates the benchmark; updates the parent `skill_evals` row to `passed`/`failed`/`error` with `benchmark` JSONB populated.
3. Emits `llm.usage` outbox events for every model call (billing rail — same as Bronze).

**Status polling:** the web handler polls `GET /v1/skills/{id}/eval-runs/{run_id}` (returns the `skill_evals` row's current `status` + `benchmark` once complete). The HTMX UI uses `hx-trigger="load delay:3s"` on the result panel, swapping in the scorecard when `status` reaches a terminal state. A job that River dead-letters after retries writes `error` to `skill_evals.status` so the UI surfaces a recoverable failure rather than spinning forever.

### 7. Silver rubric — configurable threshold, "beats baseline"

**Silver grade condition (both must hold):**

1. **Pass rate (with skill) ≥ threshold** — `with_passes / with_total ≥ silver_pass_threshold`
2. **No regression vs baseline** — `with_passes / with_total ≥ without_passes / without_total`

Condition 1 is the floor. Condition 2 is "beats baseline" — the skill must not make the agent worse than its general knowledge.

**Configurable threshold — collective-level and Partner-level:**

The pass-rate threshold is not a hard-coded constant. It is stored at two levels:

- **Collective level** (default 60%) — the floor for the collective. A collective admin sets this under admin settings. It represents "what Silver means in this collective"; a professional-services collective might require 70%, a learning environment 50%. Partners in that collective cannot earn Silver below the collective threshold.
- **Partner level** (default = collective threshold) — a Partner can raise their own threshold above the collective floor (stricter personal bar), but not lower it below the collective floor. Stored in partner settings. This means Silver on a Partner's skill always meets *at least* the collective bar but may reflect their own higher standard.

Both values are surfaced on the "Run Silver" button as: *"Your Silver threshold: 65% (collective minimum: 60%)"*. The rubric applied to a run is resolved at run time from these settings and stored in `skill_evals` alongside the result so the grade decision is auditable even if settings later change.

**Minimum case count — collective-level:**

A collective admin may also configure a minimum number of eval cases required for a Silver run to be eligible (default 0 = no minimum). This prevents a Partner from gaining Silver with a single trivially-passing case. Stored alongside the threshold in collective settings. Enforced at submission time (`POST /v1/skills/{id}/silver` returns `400` if the case count is below the minimum), not at grade derivation time.

**Silver status** in `skill_evals.status`: `passed` (both conditions met), `failed`, or `error`.

**Silver grade derivation:** same live-query pattern as Bronze — `SELECT status FROM skill_evals WHERE skill_id = $1 AND kind = 'silver' ORDER BY created_at DESC LIMIT 1`. No denormalized grade column.

### 8. `skill_eval_cases` — per-case scorecard storage

```sql
CREATE TABLE skill_eval_cases (
  id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  eval_id           UUID        NOT NULL REFERENCES skill_evals(id) ON DELETE CASCADE,
  case_id           INTEGER     NOT NULL,   -- matches evals.json case id
  prompt            TEXT        NOT NULL DEFAULT '',
  with_output       TEXT        NOT NULL DEFAULT '',
  without_output    TEXT        NOT NULL DEFAULT '',
  -- agentskills.io-aligned: {assertion_results, check_results, summary}
  results           JSONB       NOT NULL DEFAULT '{}',
  with_passes       INTEGER     NOT NULL DEFAULT 0,
  without_passes    INTEGER     NOT NULL DEFAULT 0,
  total             INTEGER     NOT NULL DEFAULT 0,
  skipped           BOOLEAN     NOT NULL DEFAULT false,
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_skill_eval_cases_eval ON skill_eval_cases (eval_id);
```

The `skill_evals` table (from ADR-0156) gains one column:
```sql
ALTER TABLE skill_evals ADD COLUMN benchmark JSONB NOT NULL DEFAULT '{}';
```

### 9. Gateway API surface

All endpoints follow ADR-0125's six path-convention rules. Everything eval-related is grouped under the `/evals` sub-resource of a skill:

```
# Evals authoring (the cases themselves)
GET    /v1/skills/{id}/evals              fetch current evals_json (editor load)
PUT    /v1/skills/{id}/evals              save evals_json; validates format, returns 400 with per-case errors on bad JSON
POST   /v1/skills/{id}/evals/suggest      LLM-draft 3–5 cases from skill body → {"cases":[...]}; Partner edits then saves via PUT

# Eval run submission and history
POST   /v1/skills/{id}/evals/runs/bronze  submit Bronze run → 202 {"run_id","status":"queued"}
POST   /v1/skills/{id}/evals/runs/silver  submit Silver run → 202 {"run_id","status":"queued"}
GET    /v1/skills/{id}/evals/runs         list all runs (Bronze+Silver), newest first → [{run_id,kind,status,created_at,benchmark?}]
GET    /v1/skills/{id}/evals/runs/{id}    poll one run → {run_id,kind,status,benchmark?,cases?}; benchmark+cases present only at terminal status
```

**Bronze endpoint rename (amends ADR-0156):** ADR-0156 shipped `POST /v1/skills/{id}/bronze`. S3 moves this to `POST /v1/skills/{id}/evals/runs/bronze` for consistency with the `/evals` tree. The old path was never released, so this is a non-breaking rename. ADR-0156's implementation note is updated to reference this ADR for the rename.

`PUT /v1/skills/{id}/evals` is a new gateway route, separate from the existing skill-body update path — `evals_json` is unencrypted JSONB, updated independently of the encrypted body.

### 10. Web surface for S3

1. **`evals/evals.json` tab** in the skill editor — wizard mode (default) + JSON editor mode toggle. "Suggest cases" button. Save calls `PUT /v1/skills/{id}/evals`; validation error banner on malformed JSON.
2. **"Run Silver" button** on the skill detail page (alongside "Run Bronze"). Disabled when `evals_json` is null. Shows estimated cost notice (fixed estimate: ~`2 × case_count + case_count` LLM calls).
3. **Silver scorecard panel** — HTMX fragment, polled via `GET …/eval-runs/{run_id}` with `hx-trigger="load delay:3s"` until terminal status. Renders: benchmark `delta` headline, applied threshold, per-case assertion/check PASS/FAIL chips with evidence excerpts.
4. **Eval history panel** — `GET …/eval-runs` drives a table of past runs (date, kind, status, pass rate, delta). Partners track improvement across iterations.
5. **🥈 Silver chip** in the grade display — live-derived, same query pattern as the Bronze chip.

### 10. Scope of S3 vs deferred

**S3 (this slice):**
- `evals_json` column on `skills` + goose migration
- `benchmark` column on `skill_evals` + goose migration
- `skill_eval_cases` table + goose migration
- River dependency + `river_jobs` migration; River worker pool wired in gateway `main.go`
- `assembleBundle` materialises `evals/evals.json` in the git bundle
- Wizard + JSON editor in the skill editor
- Suggest-evals endpoint (`POST /v1/skills/{id}/suggest-evals`)
- Bronze endpoint rename: `POST …/bronze` → `POST …/evals/runs/bronze` (amends ADR-0156)
- Silver run endpoint (`POST /v1/skills/{id}/evals/runs/silver`) — job submission
- Evals save (`PUT /v1/skills/{id}/evals`) + fetch (`GET /v1/skills/{id}/evals`)
- Suggest endpoint (`POST /v1/skills/{id}/evals/suggest`)
- List runs (`GET /v1/skills/{id}/evals/runs`) + poll one (`GET …/evals/runs/{id}`)
- Deterministic Go checkers + LLM-judge grading (River worker)
- Silver rubric + grade derivation
- Configurable pass-rate threshold (collective-level + Partner-level settings)
- Minimum case count configuration (collective-level settings)
- Scorecard panel (HTMX fragment with polling)
- Gold's job infrastructure (River `PeriodicJob` skeleton — wired but empty; S8/S9 fills it in so the runner is never retrofitted)
- E2E chapter + tutorial

**Deferred:**
- `files` field execution (input files per case — requires the parked script-execution sandbox)
- Eval regression alerting on model update (S8/S9 — depends on Gold's cadence)
- Push-back from local `evals/evals.json` edit to the DB (write endpoint for the git bundle — deferred; DB is authoritative for now)
- Structured form editing within the wizard (richer UI than textarea per assertion — S4 polish)

---

## Consequences

**Positive**
- Non-technical Partners can prove a skill adds measurable value without a terminal — the "climb the ladder" loop ADR-0133 describes becomes real.
- The wizard lowers the floor; the JSON editor keeps the ceiling; both produce the same format.
- The agentskills.io-aligned format means evals authored on the platform are directly usable with the lap-top runner after a git clone, and vice versa (the format is the bridge between the two authoring paths).
- Deterministic `checks` are cheap, reliable, and reusable across iterations — the LLM judge is reserved for genuinely subjective claims.
- The scorecard delta (`+50% pass rate vs baseline`) is a concrete, shareable signal of skill value.
- River gives the platform a durable, Postgres-native job runner that Gold's scheduled cadence (S8/S9) and any future async workload can reuse without retrofitting. Wiring it in S3 when we first need it prevents the "painful to add later" trap.
- Configurable thresholds let collectives set quality standards appropriate for their context; Partners can hold themselves to a higher bar. Silver remains meaningful as a shared signal because the collective floor is always honoured.

**Costs / constraints**
- River adds a new dependency and its own set of Postgres migrations. The River schema is entirely managed by River's own migration runner; it must be integrated with the goose-based migration flow (`make migrate-create` + sequenced apply) rather than added ad-hoc.
- A Silver run costs more than Bronze: `2 × n_cases` agent runs + up to `n_cases` judge calls. The UI cost estimate notice is important so Partners are not surprised.
- `evals_json` is unencrypted. The editor tab must display: *"Eval prompts are stored unencrypted — do not include real customer data or secrets."*
- Cases with `files` are skipped in S3. The UI must surface a notice when any skipped case exists so the Partner knows their full suite did not run.
- Every Silver run scorecard must name the applied threshold explicitly ("4/5 checks passed — 80%, above your 65% Silver threshold") so Partners understand what they cleared and know the bar can be adjusted.
