# Tutorial 64 — Gold Grade: continuous regression (🥇)

**E2E:** `tests/e2e/64-gold-regression.sh`
**ADR:** [0146](../architecture/adr/0146-gold-continuous-regression-drift-alerting.md), builds on [0140](../architecture/adr/0140-silver-grade-on-demand-eval-loop.md), [0156](../architecture/adr/0156-bronze-smoke-run-eval-engine.md), [0133](../architecture/adr/0133-skills-ide-medallion-grades-and-marketplace.md)
**PRD:** FR65

---

## What this covers

The top rung of the Medallion ladder: **🥇 Gold — continuously proven.** Where
Silver proves a skill beats the baseline *once*, Gold re-proves it *on a
schedule*, against a **set of models a Partner explicitly chooses to watch**,
and alerts if a watched model regresses. It's the model-side twin of OWASP
AST07 (update-drift): a skill tuned against one model release can quietly stop
working as the underlying model changes.

Gold reuses Silver's exact run engine — the same `evals/evals.json`, the same
with/without-skill comparison, the same River job. What Gold adds is *when* it
runs and *what it costs to find out*.

---

## Watching a set of models, not one

Enrollment names **one or more target models** (e.g. `anthropic/claude-sonnet-5`
*and* `openai/gpt-5`), each scheduled and hash-gated independently. The skill's
🥇 Gold badge requires **every** watched model to be currently passing — a
skill enrolled against three models that's silently broken on one shows 🥈
Silver, not a falsely-green Gold badge, until the failing target is fixed or
removed.

This is deliberately asymmetric with Silver, which pins **at most one** model
per run (an optional override on the silver-tier `POST …/evals/runs`) — a one-off proof
only ever asks about one model at a time; watching several over time is
exactly the case enrollment exists for.

---

## Spend only when something changed

A cadence tick is a **free check**, not an automatic re-purchase of the same
answer. An hourly sweep compares each watched target's current content hash
(`sha256(skill body + evals_json)`) against the hash from its last completed
run:

| Sweep finds | Result |
|---|---|
| **Unchanged** | Writes a zero-cost `skill_evals` row (`kind=gold`, `status=skipped`) and advances the schedule. No model call. |
| **Changed** (a new version made live, or a target's first-ever check) | Enqueues a real run — Silver's engine, pinned to that target's model. Gold watches the **live** version (ADR-0186): edits in the editor are a draft until made live, so they never trigger Gold. |
| **Changed, but the skill's monthly Gold cap is exhausted** | Skips the run and notifies the enrolling Partner (`skill.gold.cap_reached`) instead of silently overspending. |

The eval-history table shows `skipped` rows explicitly — "checked on schedule,
spent nothing" is a visible feature of the cost discipline, not a hidden
implementation detail.

One known gap: a vendor can reweight a "stable" model release without a new
published id — the content-hash gate can't see that, since nothing on the
platform side changed. The enrolled cadence is the deliberate, coarser backstop
for this case (ADR-0146 §2).

---

## Who pays

Scheduled runs run as the Partner who enrolled the skill, on their own key if they
have one, and that Partner is billed for them: the usage record of each model
call names them as its owner, so under the Usage proportional and Agent owner
[distribution methods](./true-cost-distribution.md) the cost is theirs.
They need no estimate code. A check a
member starts by hand (**Run now**) is that member's run: it follows the
collective's eval payer setting ([who pays](./bronze-smoke-run.md#who-pays)),
with the estimate shown under the model and its code sent back ([what a run costs](./bronze-smoke-run.md#what-a-run-costs)),
so it is billed to them with their key, or shared evenly when the collective
pays. It does not start without a usable key. The regression alert still goes to
the Partner who enrolled the skill, and the pass threshold is theirs.

---

## Who may change the spend

Enrolling is the consent to the spend, so it stays with the member who
enrolled.

| Change | Who may make it |
|---|---|
| Add a model, raise the cap, shorten the cadence, resume paused checks, enroll again | The enrolling member, while they have write access to the skill |
| Pause, lower the cap, lengthen the cadence, remove a model, un-enroll | Any member with write access to the skill, and the enrolling member even without it |

Another member who tries a change in the first row gets **403**, and nothing
changes. A request that mixes a reduction with a raise is refused whole. An
enrolling member who can no longer read the skill can still pause or lower, and
the answer is then `{"status":"updated"}`, without the enrollment. To take
a skill's checks over, un-enroll it and enroll it yourself: the runs are then
yours.

If the enrolling member can no longer edit the skill, the next sweep that finds
a check due pauses the enrollment and notifies them
(`skill.gold.access_lost`). Resuming is theirs, once they have access again. A
run another member starts that gets no answer does not bring the next scheduled
check forward.

---

## Regression

Scored per target, against that target's *own* history:

```
regressed := previous_pass_rate - current_pass_rate >= 0.15
           OR (previous_status == "passed" AND current_status != "passed")
```

A regressed run still earns/keeps its grade if it clears the pass floor —
regression is a distinct alert (`skill.gold.regressed`, landing in the
Partner's inbox via the existing ADR-0122 notification rail), not a new status
value.

Each target also has a `regressed` flag in `GET /v1/skills/{id}/gold`. It holds
until the target recovers: later runs are compared with the result from before
the drop, so a second run at the same low rate does not clear it. The alert is
different. It compares a run with the one just before it, so a target that
stays low is flagged but not alerted again.

### A run with no answer

If any model call in a Gold run gets no answer, the run is recorded as `error`,
not as a result. It sends no regression alert, leaves the grade as it was, and
is left out of later comparisons. The target's content hash is not updated, and
the sweep checks it again a day later.

---

## API surface

```
POST   /v1/skills/{id}/gold/enroll                  {targets:[{vendor,model},…], cadence_days?, spend_cap_cents?}
PATCH  /v1/skills/{id}/gold/enroll                  {paused?, cadence_days?, spend_cap_cents?}
DELETE /v1/skills/{id}/gold/enroll
POST   /v1/skills/{id}/gold/targets                 {vendor, model}   — add one model to a live enrollment
DELETE /v1/skills/{id}/gold/targets/{target_id}
POST   /v1/skills/{id}/gold/targets/{target_id}/run   {estimate_code} — check one model now
GET    /v1/skills/{id}/gold                         → {enrollment, targets:[{vendor,model,next_check_at,last_status,last_pass_rate,regressed}], can_raise}
```

Enrollment requires a passing Silver run on the skill's **live version** —
Gold monitors what agents run, so a draft's pass, or an earlier version's,
doesn't count (ADR-0186 §5); after a rollback to an unproven version, earn
Silver on it again before enrolling. Every eval run at every tier (Bronze/Silver/Gold) now records which
`vendor`/`model` produced it, so the shared eval-history table can tell runs
against different models apart.

---

## Walkthrough

Gold continuous regression panel, locked until Silver is earned.

![Gold continuous regression panel, locked until Silver is earned](images/gold-continuous-regression-gold.png)

```bash
# Enroll a proven skill against two target models
curl -sX POST "$GATEWAY/v1/skills/<id>/gold/enroll" -H "Authorization: Bearer $TOKEN" \
  -d '{"targets":[{"vendor":"anthropic","model":"claude-sonnet-5"},{"vendor":"openai","model":"gpt-5"}],
       "cadence_days":7,"spend_cap_cents":500}'

# Check status — each target's own schedule + last result
curl "$GATEWAY/v1/skills/<id>/gold" -H "Authorization: Bearer $TOKEN"
# → {"enrollment":{"cadence_days":7,"spend_cap_cents":500,"paused":false},
#    "targets":[{"vendor":"anthropic","model":"claude-sonnet-5","next_check_at":"…","last_status":"passed","last_pass_rate":0.9,"regressed":false}, …]}
```

The Skill editor's **Tests** tab gains a fourth accordion panel (🥇, alongside
🥉 Bronze / 🥈 Silver / 🛡 Security) with the same shape: pick target models,
set cadence + a shared monthly cap, watch per-target status, un-enroll without
losing history.

---

## What's next

Configurable regression thresholds and per-target spend caps are deferred
(ADR-0146 §12) — no signal yet a real collective needs either. **S8** builds
the internal collective marketplace on top of the grade + 🛡 shield this
Medallion ladder now fully computes.
