# Tutorial 62 — Silver Grade: the eval loop (🥈)

**E2E:** `tests/e2e/62-silver-evals.sh`
**ADR:** [0140](../architecture/adr/0140-silver-grade-on-demand-eval-loop.md), builds on [0156](../architecture/adr/0156-bronze-smoke-run-eval-engine.md), [0138](../architecture/adr/0138-runtime-skill-injection-sovereign-and-native.md), [0133](../architecture/adr/0133-skills-ide-medallion-grades-and-marketplace.md)
**PRD:** FR65

---

## What this covers

The second rung of the Medallion ladder: **🥈 Silver — tested.** Where Bronze
proves a skill *loads and works*, Silver proves it *measurably beats the
no-skill baseline*. A Partner authors an `evals/evals.json` suite, clicks **Run
Silver**, and the platform runs every case **twice** — once with the skill
injected, once as a plain baseline — grades the results, and shows a scorecard
with the pass-rate **delta**.

Silver is earned when **both** hold (ADR-0140 §7):
1. **pass rate (with skill) ≥ the threshold** — the configurable floor; and
2. **no regression vs baseline** — the skill must not make the agent worse.

---

## The eval format

Aligned with [agentskills.io](https://agentskills.io/skill-creation/evaluating-skills),
extended with a `checks` array for deterministic, zero-cost verifications:

```json
{
  "skill_name": "silver-canary",
  "evals": [
    {
      "id": 1,
      "prompt": "A realistic user message the skill should help with.",
      "expected_output": "What a good answer looks like.",
      "assertions": ["The response names the registry port"],
      "checks": [{ "type": "contains", "claim": "7101" }, { "type": "no_error" }]
    }
  ]
}
```

| Grading path | How it grades | Cost |
|---|---|---|
| **`assertions`** (agentskills.io) | One **LLM-judge** call per case, grading both legs at once | one model call / case |
| **`checks`** (platform extension) | Deterministic Go predicates — `exact_match`, `contains`, `json_valid`, `no_error` | free |

**A failed model call is never a pass.** A check grades an answer, so a case
whose model call fails (no usable key, a rate limit, a timeout, a vendor error)
is not graded: it counts as one failure and its `results.dispatch_error` says
which call failed. A failed judge or trigger call counts too. A run with any
failed call finishes `failed`, so it earns no grade and can't prove a routing
target.

A case with a non-empty `files` array is **skipped** in S3 (input-file execution
needs the parked sandbox); the scorecard says so.

`contains` and `exact_match` need a non-blank `claim`, the text they look for.
Saving a suite without one is refused, and a suite stored before this rule ends
its run as `error` until it is saved again. `json_valid` and `no_error` take no
claim.

---

## How a run works

A Silver run spans `2 × n` agent dispatches plus up to `n` judge calls, so it is
a **background job**, not a synchronous request. The platform runs it on
[River](https://riverqueue.com) — a Postgres-native job runner wired into the
gateway on the same connection pool.

```
POST /v1/skills/{id}/evals/runs {"tier":"silver","estimate_code":"…"}   → 202 {"run_id","status":"queued"}
GET  /v1/skills/{id}/evals/runs/{run_id} → poll; benchmark + cases at terminal status
```

| Property | Choice (ADR-0140) |
|---|---|
| **Trigger** | On-demand **Run Silver** button, disabled until evals exist. |
| **Threshold** | Collective floor (default 60%), which a Partner may raise — never lower. The applied value is snapshotted onto the run so the grade is auditable. |
| **Cost** | Billed to whoever starts the run, or shared when the collective pays for eval runs ([who pays](./bronze-smoke-run.md#who-pays)); each model call is a `source=eval` `llm.usage` event. The panel shows the dollar estimate and who pays before the run, and the actual cost after it. A run sends the estimate's code back ([what a run costs](./bronze-smoke-run.md#what-a-run-costs)). A run with no usable key answers `409` and does not start. |
| **Storage** | Cases unencrypted in `skills.evals_json`; the run summary in `skill_evals.benchmark`; per-case scorecards in `skill_eval_cases`. |
| **Grade** | Live-derived from `skill_evals` (the highest passing rung) — Silver outranks Bronze. A grade belongs to the content it examined (ADR-0186): the run grades a frozen version of your edits, and the skill's own grade is its **live** version's. |

The authored suite also materialises into the workspace git bundle as
`skills/<name>/evals/evals.json` (ADR-0062), so a Partner who clones their
workspace can run the same suite with the lap-top runner — the format is the
bridge between the two authoring paths.

---

## Authoring: wizard or JSON

Skill editor, Tests tab with the Silver eval case wizard.

![Skill editor, Tests tab with the Silver eval case wizard](images/silver-evals-silver.png)

The skill editor's **Tests** tab offers two modes that save the same format:

- **Wizard** (default) — step through each case: the prompt, what good looks
  like, and plain-English assertions + deterministic checks as removable chips.
  A **Suggest cases** button drafts a starter suite from the skill body.
- **JSON editor** — the raw `evals/evals.json`, validated on save with per-case
  errors.

> Eval prompts are stored **unencrypted** — don't include real customer data or
> secrets.

---

## Walkthrough

```bash
# Save an eval suite (one deterministic check — it still needs a model to answer)
curl -X PUT "$GATEWAY/v1/skills/<id>/evals" -H "Authorization: Bearer $TOKEN" \
  -d '{"evals":{"evals":[{"id":1,"prompt":"Say hello.","checks":[{"type":"no_error"}]}]}}'

# Run Silver (the editor button POSTs this)
CODE=$(curl -s "$GATEWAY/v1/skills/<id>/evals/estimate?tier=silver" -H "Authorization: Bearer $TOKEN" | jq -r .estimate_code)
RUN=$(curl -sX POST "$GATEWAY/v1/skills/<id>/evals/runs" -d "{\"tier\":\"silver\",\"estimate_code\":\"$CODE\"}" -H "Authorization: Bearer $TOKEN")
# → {"run_id":"…","status":"queued"}

# Poll to completion
curl "$GATEWAY/v1/skills/<id>/evals/runs/<run_id>" -H "Authorization: Bearer $TOKEN"
# → {"status":"passed","applied_threshold":0.6,
#    "benchmark":{"run_summary":{"with_skill":{"pass_rate":1},"without_skill":{"pass_rate":1},"delta":{"pass_rate":0}}},
#    "cases":[{"case_id":1,"results":{"check_results":[{"type":"no_error","passed":true}]}}]}

# If the model calls get no answer the run fails:
# → {"status":"failed", …,
#    "cases":[{"case_id":1,"results":{"dispatch_error":"the model call failed with the skill and without the skill (baseline)", …}}]}
```

Saving evals edits the skill's working copy; agents keep running the live
version. The run freezes your edits into a **draft** version and grades that —
the editor shows *"Unpublished changes — agents still run v1. Your edits are
draft v2: 🥈 Silver"*, and the scorecard shows the delta headline, the applied
threshold, and per-case PASS/FAIL chips with evidence excerpts. The **Eval
history** panel tracks runs across iterations.

When you are happy, **Make live** (the workspace owner's call — it needs
`skill:publish`) switches agents to the draft, and its grade comes with it:

```bash
collective plugin skill make-live -skill <id>
# → {"live_version_id":"…","live_seq":2,"previous_version_id":"…","changed":true}
```

The skill's chip now reads **🥈 Silver**. Every switch is logged on the
**Activity** tab, which also lists versions with a **Roll back to this** on
each earlier one (`make-live -version <version_id>`).

---

## What's next

**[Gold](gold-continuous-regression.md)** (S7) runs the same suite
*continuously* against a set of models a Partner chooses to watch, to catch
model drift over time. The security **🛡 shield** (S6) is computed separately
and shown beside the grade, never folded into it.
