# Tutorial 61 — Bronze Smoke Run (🥉)

**E2E:** `tests/e2e/61-bronze-smoke-run.sh`
**ADR:** [0156](../architecture/adr/0156-bronze-smoke-run-eval-engine.md), builds on [0133](../architecture/adr/0133-skills-ide-medallion-grades-and-marketplace.md), [0138](../architecture/adr/0138-runtime-skill-injection-sovereign-and-native.md)
**PRD:** FR65

---

## What this covers

The first rung of the Medallion ladder: **🥉 Bronze — valid + works.** A Partner
clicks **Run Bronze** on a skill and the platform runs it once — on a neutral
harness, with *only that skill* loaded (the [S2a](./runtime-skill-injection.md)
injection) — then shows *"it loaded, here's what it did."* This is the first
magic moment: a non-coder sees their skill *actually used* and graded.

Bronze is earned when **both** hold:
1. the skill passes `libs/skillspec` (ADR-0081) — *valid*; and
2. one live smoke run loads the skill and returns a sensible result — *works*.

---

## How it runs

| Property | Choice (ADR-0156) |
|---|---|
| **Trigger** | **On-demand** — a "Run Bronze" button, not auto-on-save. The Partner opts into spend at the click. |
| **Harness** | A synthetic, in-process eval persona — *not* a seeded agent. Only the graded skill is injected, so the grade reflects the skill, not a persona. |
| **Prompt** | A generic exercise derived from the skill's `description` (fallback: "Demonstrate this skill on a representative task."). |
| **Cost** | Billed to whoever starts the run (their own key → collective → platform), unless the collective pays for eval runs: see [Who pays](#who-pays). Metered as a `source=eval` `llm.usage` event. |
| **Grade storage** | Live-derived from `skill_evals` (the latest passing rung) — no denormalised column that can rot. |

The engine lives in the gateway (`POST /v1/skills/{id}/evals/runs` with `{"tier":"bronze"}`) because it already
owns the metered runtime, the workspace-key decryption, and the skill injection —
a Bronze run is those composed, not a new execution path.

---

## Who pays

One collective setting decides who pays for a Bronze or Silver run, a Gold check,
or an [agent's eval run](../architecture/adr/0177-agent-behavioural-evals.md#8-metering),
that a member starts (ADR-0156 §4). Any member can read it; changing it needs
`billing:configure`.

In the web UI, a collective admin changes it in **Collective admin → Governance → Cost policy**,
under **Who pays for eval runs**. It is separate from the Method. Other members see the
current setting, read-only, on the **Costs** page's **Collective** tab.

With the collective paying, every member who can edit an agent, or its skills, can spend the
collective's money by running evals. No spending cap exists yet.

```bash
curl "$GATEWAY/v1/evals/settings" -H "Authorization: Bearer $TOKEN"
# → {"eval_payer":"member"}

curl -X PUT "$GATEWAY/v1/evals/settings" -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"eval_payer":"collective"}'
```

| `eval_payer` | Keys, in order | In the cost split |
|---|---|---|
| `member` (default) | the runner's own, the collective's, the platform's | the runner's |
| `collective` | the collective's, the platform's; never the runner's own | shared evenly |

The run keeps the payer it started with, so changing the setting does not
change past runs. A run with no usable key does not start, and the `409` answer
says why.

---

## What a run costs

Ask before the run (`tier` is `bronze`, `silver` or `gold`):

```bash
curl "$GATEWAY/v1/skills/<skill_id>/evals/estimate?tier=bronze" -H "Authorization: Bearer $TOKEN"
# → {"amount_usd":0.0052,"price_status":"estimated","answer_model":{…},"payer":"member",
#    "key_source":"partner","basis":"length","estimate_code":"…",…}
```

The amount covers the answers and the grading. It is an estimate, not a spending
limit. A model with no price shows `no_price_set` and no amount.

A run you start must send the `estimate_code` back (one exception follows). Without one it does not start
(`428`). If the suite, the model or who pays has changed, it does not start either,
and the `409` answer carries the new estimate.

With no usable key, Bronze does not check the code, because there is no estimate to
take one from. It calls no model: you get the reason the key can't be used (`409`)
or, for a skill that fails the spec, `status: failed`, and that result is recorded.

On the skill's **Tests** tab, the Bronze, Silver and Gold panels show the estimate and
who pays before you run, and send the code for you. A collective whose Cost policy is
Even is told that the spend is still shared between members.

After the run, `GET /v1/skills/<skill_id>/evals/runs/<run_id>` shows the actual
cost as `cost`. It reads `pending` until the usage ledger has every call. The Bronze
result, the Silver scorecard and the **Eval history** table show it too.

---

## Walkthrough

Bronze smoke run panel with the Run Bronze button.

![Bronze smoke run panel with the Run Bronze button](images/bronze-smoke-run-bronze.png)

```bash
# Create a spec-valid skill
collective plugin create -name bronze-advisor
collective plugin skill create -plugin <id> -name bronze-canary \
  -body-file body.md -frontmatter '{"description":"…"}'

# Run Bronze (the editor button POSTs this; ADR-0140 moved it under /evals/runs)
CODE=$(curl -s "$GATEWAY/v1/skills/<skill_id>/evals/estimate?tier=bronze" -H "Authorization: Bearer $TOKEN" | jq -r .estimate_code)
curl -X POST "$GATEWAY/v1/skills/<skill_id>/evals/runs" -d "{\"tier\":\"bronze\",\"estimate_code\":\"$CODE\"}" -H "Authorization: Bearer $TOKEN"
# → {"status":"passed","skill_loaded":true,"output":"…","model":"…","total_tokens":N,"key_source":"…"}
```

On a pass, the skill's **"Ungraded"** chip becomes **🥉 Bronze** (the derived grade
from `GET /v1/skills/{id}`), and the editor shows the smoke prompt + the model's
reply + the cost line.

> **Note:** a pass needs a real model, so the pass assertions run only with
> `ANTHROPIC_API_KEY` (`ANTHROPIC_API_KEY=… make test-e2e-61`). Without a key the
> run can't complete and the engine says so honestly — the skillspec gate and the
> endpoint wiring still work.

---

## What's next

Bronze is the floor the rest of the ladder builds on: **Silver** (S3) runs the
same harness *twice — with and without the skill —* and grades the skill on
beating its own baseline; **Gold** (S7) runs that continuously to catch model
drift. The security **🛡 shield** (S6) is computed separately and shown beside the
grade, never folded into it.
