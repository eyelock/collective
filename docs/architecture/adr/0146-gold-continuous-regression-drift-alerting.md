# ADR-0146 — Gold Grade: continuous regression + drift alerting

**Status:** Accepted
**Implementation:** Implemented (PR #408, S7 of epic #341; issue #348)
**Date:** 2026-07-01
**Implements:** ADR-0133 §Grade ladder — Gold tier
**Builds on:** ADR-0133 (medallion grades + security shield), ADR-0140 (Silver — the eval engine, benchmark shape, and River job runner this slice re-schedules), ADR-0142 (trigger-evals — the trigger gate Gold also re-runs), ADR-0138 (runtime skill injection), ADR-0117/0118/0119 (true-cost metering + the per-agent vendor/model pin this slice reuses), ADR-0122 (notification routing — the delivery path for a regression alert), ADR-0125 (HTTP API path conventions)
**Amends:** ADR-0156/0140 (`skill_evals` gains `vendor`/`model` columns — every run, at every tier, must record which model produced it; a pre-existing gap this ADR closes because it becomes load-bearing here, see §4). ADR-0140 §6/§9 (adds an optional single `target_vendor`/`target_model` field to `POST …/evals/runs/silver` — Silver proves against one chosen model per run). ADR-0117/0118 (`llm_usage` gains nullable `skill_id`/`eval_kind` columns so per-skill eval spend, and per-target-model spend, is actually queryable — the cap in §5 cannot be enforced without this).
**Relates:** `river.Config.PeriodicJobs` (the seam wired empty in `main.go` since S3, named for this slice), `plugin_store.go::SkillGrade` (amended in §4 — Gold now requires every enrolled target model to be currently passing, not just one), `registryAgent.Vendor`/`.Model` (the existing per-agent pin, FR66/ADR-0119 §3, currently unused by the eval harness)

---

## Context

ADR-0133 defined Gold as *"continuously proven — re-run on a schedule against the live model, alerting on regression … the model-side twin of OWASP AST07 update-drift."* It deferred the numeric rubric and cadence to this slice, and explicitly named the shape of the gap:

> *"The on-demand and continuous cadences add a metered, schedulable agent-run workload the platform must drive as a first-class job — new infra (scheduling + regression alerting via ADR-0122)."*

Silver (S3/S4, ADR-0140/0142) already built everything Gold *runs*: the two-leg with/without-skill eval loop, the trigger gate, the LLM-judge grading, the `benchmark` JSONB scorecard, and — deliberately — the River job runner with an empty `PeriodicJobs: nil` seam (`services/gateway/main.go:204-211`), commented *"wired now so the scheduler never has to be retrofitted."* `plugin_store.go::SkillGrade` already orders `kind='gold'` above `silver`: the grade ladder has been Gold-ready in the DB query since Bronze landed. Nothing about *running* Gold is new work.

What Gold adds is the shape Silver never needed, because Silver only ever runs on a click:

1. **Who decides a skill runs unattended, and how often?** Silver is triggered by a Partner clicking "Run Silver." Gold triggers itself. Something has to opt a skill in, and something has to decide the cadence — every skill Gold-enrolled by default would silently multiply the platform's metered spend.
2. **Who pays for a run nobody clicked?** Every eval run is metered LLM spend (ADR-0117/0119), normally billed to the clicking Partner. An unattended run has no clicking Partner in the request context.
3. **Does a cadence tick have to mean a spend?** The naive design fires a metered run every `cadence_days` regardless of whether anything could plausibly have changed. If the skill is untouched and the target model is untouched, re-running it re-proves the same answer at the Partner's expense — the exact "wasted money" ADR-0133's cost-honesty principle (§1, "the Partner opts into spend by choosing to climb") is meant to prevent. Cadence should gate *checking*, not *spending*.
4. **What counts as "regressed"?** Silver's pass/fail is a one-shot threshold check. Gold's value proposition is *drift* — a skill that passed last month and quietly stopped passing. That needs a notion of "previously passing" to regress *from*, not just a floor to clear.
5. **What fires the "a model changed" birth event?** ADR-0133 names a model release as a birth event for every Gold skill's regression run, independent of the cadence clock. Nothing in the platform currently watches for that.
6. **Which model — or models — is actually being protected?** The eval harness (`registryAgent{Name: "skill-eval-harness", …}`, ADR-0156/0140) has never set `Vendor`/`Model` — it silently inherits the ADR-0119 default chain (partner → collective → platform). Gold's entire premise is *a named model relationship, watched over time*, which has no fixed point to watch if the default can drift out from under it unnoticed. And Gold's job is structurally different from Silver's here: Silver proves a skill works *right now*, so proving it against one deliberately chosen model per click is enough; Gold protects a skill *over time*, and a skill that ships to a collective running several vendors needs its drift watched **per model it's actually deployed against** — a single pin would let it go stale on every model but the one being watched. So Gold needs a **set** of target models, not one; Silver needs exactly one, chosen per run.
7. **Can the platform even say which model produced a past run?** Neither Bronze nor Silver persists the resolved `vendor`/`model` on `skill_evals` today — `BronzeResult`/the run's `LLMResponse` carry it, but `recordEval`/`InsertSkillEval` drop it before the write. This was invisible as a gap while every run rode the same silent default; it stops being invisible the moment Gold runs the same skill against several models on the same day and the history table has to tell them apart.
8. **Where does the alert land?** ADR-0122 gives the platform one notification model (`delivery_routes` + polymorphic `recipient_kind`/`recipient_id`), but nothing yet emits a `skill.gold.regressed` event into it.

---

## Decision

Gold is Silver's exact run engine (`runSilver`, unchanged), invoked as `kind='gold'` from a **River `PeriodicJob`** instead of an HTTP click, gated by an explicit **per-skill enrollment** that names **one or more target models**, each independently scheduled and hash-gated so a tick only spends when that model's proof is actually stale, capped and billed to the enrolling Partner, graded per target and rolled up so the skill's Gold badge requires *every* enrolled target to be currently passing, and alerted through ADR-0122 on regression — with every run, at every tier, now recording which model produced it.

### 1. Enrollment — Gold is opt-in, and names a set of target models

A skill becomes Gold-eligible only after it has passed Silver at least once (`SkillGrade` already requires a `passed` `silver` row to exist for the ladder to mean anything). Enrollment is a **separate, explicit Partner action** — passing Silver does not auto-enroll a skill in recurring spend.

Enrollment is skill-level (cadence, cap, pause); the models being watched are a **child collection**, since Gold's whole point (§Context 6) is watching a portfolio, not a single pin:

```sql
CREATE TABLE skill_gold_enrollment (
  skill_id           UUID PRIMARY KEY REFERENCES skills(id) ON DELETE CASCADE,
  collective_id      UUID NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  enrolled_by        UUID NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  cadence_days       INTEGER NOT NULL DEFAULT 7 CHECK (cadence_days BETWEEN 1 AND 90),
  spend_cap_cents    INTEGER NOT NULL DEFAULT 500 CHECK (spend_cap_cents >= 0),  -- monthly, shared across all this skill's target models
  enrolled_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  paused             BOOLEAN NOT NULL DEFAULT false
);

-- One row per model this skill's Gold enrollment watches. At least one
-- required for enrollment to mean anything; enforced at the API layer
-- (POST /gold/enroll requires a non-empty targets array), not a DB CHECK
-- (a transient zero-target state mid-edit is legitimate).
CREATE TABLE skill_gold_targets (
  id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  skill_id           UUID NOT NULL REFERENCES skill_gold_enrollment(skill_id) ON DELETE CASCADE,
  vendor             TEXT NOT NULL,
  model              TEXT NOT NULL,
  last_content_hash  TEXT NOT NULL DEFAULT '',   -- sha256(skill body + evals_json) as of this target's last completed run
  next_check_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  added_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (skill_id, vendor, model)
);
```

`spend_cap_cents` is one **monthly** cap **shared across every target model** on the skill (not per-target) — the simpler mental model ("Gold on this skill costs up to $X/month, however many models you're watching") and the one that keeps the enroll UI to one number instead of asking a Partner to budget per model up front. A collective running Gold across three vendors on one skill pays out of the same cap; if that proves too coarse in practice, a per-target cap is a additive column, not a redesign (deferred — no signal yet it's needed).

`paused` stops the whole skill's clock (all targets); pausing one target without the others is a `DELETE` on that target row, not a per-target pause flag — removing a target is non-destructive to history (`skill_evals` rows are keyed by `(skill_id, kind, vendor, model)`, not by a foreign key to `skill_gold_targets`, so deleting a target keeps its past runs visible in history).

### 2. Cadence — River `PeriodicJob` checks per target on schedule; it only *spends* when that target's proof is stale

`main.go`'s `PeriodicJobs: nil` becomes one `river.NewPeriodicJob`, ticking every hour (one sweep for the whole platform, not per-skill or per-target — cheap, idempotent):

```go
PeriodicJobs: []*river.PeriodicJob{
  river.NewPeriodicJob(
    river.PeriodicInterval(1*time.Hour),
    func() (river.JobArgs, *river.InsertOpts) { return GoldSweepArgs{}, nil },
    &river.PeriodicJobOpts{RunOnStart: false},
  ),
},
```

`GoldSweepWorker` runs once an hour over `skill_gold_targets` (joined to `skill_gold_enrollment` for `paused`), and for each **due** target (`next_check_at <= now()`, enrollment not paused) computes the skill's current content hash (`sha256(skill.body || skill.evals_json)`, cheap — one skill body read, no LLM call, shared across all of that skill's targets in one pass) and compares it to *that target's own* `last_content_hash`:

- **Unchanged for this target:** **skip the spend.** Advance that target's `next_check_at += cadence_days` and write a zero-cost `skill_evals` row (`kind='gold'`, `vendor`/`model` = this target's, `status='skipped'`, `detail='unchanged since last run'`). A skill with three enrolled targets and no edits produces three cheap `skipped` rows per cadence, not three spends — the gate is per target because a skill can be stale on one vendor's model and current on another's simultaneously (nothing else about the skill changed, but a target added last week has never run).
- **Changed for this target** (skill/evals edited since *this target's* last run, or the target was just added and has never run): enqueue `GoldEvalArgs{SkillID, Vendor, Model, Reason: "content_change"}`, then advance `next_check_at`.

**Model-drift birth event:** because each target's `(vendor, model)` is an explicit, Partner-chosen pin, it cannot silently drift the way ADR-0119's default chain can — there is no "did the resolved model change under us" case to detect per target. What the sweep still cannot see is a **vendor-side same-id model update** (a vendor retraining/reweighting a model without a new published id — the concrete OWASP AST07 case, and the one thing a content-hash gate is structurally blind to, since neither the skill nor the pin changed). There is no reliable API signal for this today, so S7 does not attempt to detect it directly; `cadence_days` is the deliberate backstop — even a target with zero skill changes eventually re-runs on schedule specifically to catch this, which is why a skipped tick still advances `next_check_at` on the **original** schedule rather than resetting to "only check again once something changes" (see Consequences).

This keeps the scheduler itself nearly free — the sweep is a hash comparison per due target, not a run; every metered LLM call still happens inside `GoldEvalWorker`, gated by the shared skill-level spend cap in §5.

### 3. Model selection — Gold watches a set; Silver proves against one, per run

**Gold: a set, managed independently of any single run.** `POST /v1/skills/{id}/gold/enroll` takes a non-empty `targets: [{vendor, model}, …]` array (each drawn from the collective's configured `llm_models` catalogue, ADR-0119) — there is no "inherit whatever's current" option, for the same reason a single pin would: Gold's premise is *named model relationships, watched over time*, and a target riding a silently-changed default defeats that the moment an admin changes it for unrelated reasons. Targets can be added or removed after enrollment (`POST`/`DELETE /v1/skills/{id}/gold/targets`) without touching cadence or cap — a Partner who starts watching one vendor and later adds a second doesn't re-enroll.

**Silver: one model, chosen per click, unchanged from a one-off proof's needs.** `POST /v1/skills/{id}/evals/runs/silver` gains an *optional* `target_vendor`/`target_model` field (amends ADR-0140). Omitted → unchanged behaviour (inherits the default chain, fine for the common one-click path). Provided → the harness is pinned for that single run, letting a Partner check "does this still work on GPT-5 too" without enrolling anything or committing to recurring spend. Silver never needs a *set*, because a click only ever asks one question at a time; if a Partner wants the same question answered against three models, that's three clicks (or, if it recurs, exactly the case Gold enrollment exists for).

Mechanically both reuse the same existing seam: `registryAgent` already carries a per-agent vendor/model pin (FR66, ADR-0119 §3) that `resolveLLM` honours ahead of every other tier — the eval harness has simply never set it. `GoldEvalWorker` sets `harness.Vendor`/`harness.Model` from the target row being run; the amended Silver handler sets it from the optional request field. Zero change to `llm_resolve.go` either way.

**Web:** the Gold panel (§10) shows an editable **list** of target-model chips ("+ Add model" opens the same catalogue picker collective/partner LLM-default settings already use) rather than a single dropdown. Silver's existing "Run Silver" button gets one optional "test against a specific model" disclosure, collapsed by default so the common path is unchanged.

### 4. Every run records which model produced it — amends ADR-0156/0140, and is what makes multi-target Gold auditable

```sql
ALTER TABLE skill_evals ADD COLUMN vendor TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_evals ADD COLUMN model  TEXT NOT NULL DEFAULT '';
```

`recordEval` (Bronze, ADR-0156) and `runSilver`'s `CompleteRun` (Silver, ADR-0140) both already have the resolved `LLMResponse.Vendor`/`.Model` in scope at the point they write the row — this is a two-field addition to an existing write, not new plumbing. Existing pre-migration rows backfill empty string (historical Bronze/Silver runs before this ADR predate per-row model tracking; the skill's current grade is unaffected since `SkillGrade` reads status, not vendor/model, for Bronze/Silver).

This is *required*, not a nice-to-have, the moment Gold can run one skill against several models on the same day: without it, the eval-history table cannot tell a `gold`/`passed` row for Sonnet apart from a `gold`/`failed` row for GPT-5 run an hour later — exactly the ambiguity that would make a regression alert unreadable ("which one regressed?"). It also directly answers the requirement that eval history show which model backed every run, Bronze and Silver included, not only Gold.

### 5. Regression and grading — per target model, rolled up strictly

**Regression is scoped per `(skill_id, kind='gold', vendor, model)`** — a target's pass rate is compared only against *that same target's* history, never against a different model's numbers:

```
regressed(vendor, model) :=
  previous_pass_rate(vendor, model) - current_pass_rate >= regression_delta   (default 0.15)
  OR (previous_status(vendor, model) == "passed" AND current_status != "passed")
```

`previous_pass_rate(vendor, model)` is the `with_skill.pass_rate` of the most recent **non-skipped** `kind='gold'` row for that exact `(skill_id, vendor, model)` triple, falling back to the skill's last passing `kind='silver'` row (any model) only for a target's *first* real run — after that, every comparison is target-to-its-own-past-self. `regression_delta` stays a platform constant for S7 (unchanged reasoning from the single-target design — not worth a third configurable knob yet).

**The skill's overall 🥇 Gold badge now requires every currently-enrolled target to be passing, not just one.** This amends `plugin_store.go::SkillGrade`'s Gold clause: previously (single-target design) the newest passing `kind='gold'` row was sufficient. With a portfolio, "Gold" has to mean the stronger claim — proven, right now, on *every* model it's enrolled against — or a Partner watching three models could see a green Gold badge while it's silently broken on two of them:

```sql
-- Gold holds only if the skill has ≥1 enrolled target AND none of them has
-- its most recent non-skipped gold run failing.
gold_ok := EXISTS (SELECT 1 FROM skill_gold_targets WHERE skill_id = $1)
       AND NOT EXISTS (
             SELECT 1 FROM skill_gold_targets t
             WHERE t.skill_id = $1
               AND (SELECT status FROM skill_evals
                    WHERE skill_id = $1 AND kind = 'gold' AND vendor = t.vendor AND model = t.model
                      AND status <> 'skipped'
                    ORDER BY created_at DESC LIMIT 1) IS DISTINCT FROM 'passed'
           )
```

A target with no real run yet (only `skipped` rows, or none at all) reads as `NULL IS DISTINCT FROM 'passed'` → true → blocks Gold, which is correct: an added-but-never-proven target must not be silently ignored by the rollup.

A `regressed` run still writes its normal `skill_evals` row — regression is metadata (`detail` gets a machine-parseable prefix, e.g. `"regressed:0.9:passed"`, the pass rate and status the target dropped from), not a new status value, so the rollup query above needs no separate regression-awareness: a regression that drops a target below the pass bar shows up as that target's `status <> 'passed'` and correctly pulls the whole skill's badge down to Silver; a regression that stays above the bar keeps the badge but still fires the alert (§7).

The target's `regressed` flag is read from its latest scored run, and it holds until the target recovers. The marker records the result the target dropped from (`regressed:<pass_rate>:<status>`), and each later run is compared with that until it is no longer a regression by the rule above. The alert is unchanged: it compares a run with the one before it, so a target that stays low is flagged but not alerted again.

### 6. Billing — the enrolling Partner pre-authorizes; the shared cap is the consent boundary

`skill_gold_enrollment.enrolled_by` is the billed Partner for every scheduled run across every one of the skill's targets — enrollment **is** the informed-consent act ADR-0119's key resolution otherwise gets from a live click, and it covers the whole portfolio the Partner chose, not a per-model re-consent. Before `GoldEvalWorker` runs a target (i.e. only on a real, non-skipped tick — §2's skip path never reaches this check because it never enqueues a job), it checks the 30-day trailing Gold spend for the **skill** (now queryable — §4's amendment gives `llm_usage` a `skill_id` column, populated by `emitEvalLLMUsage` from `args.SkillID`, and an `eval_kind` column so the check can filter to `eval_kind='gold'` specifically rather than lumping in Bronze/Silver spend the Partner separately clicked for) against `spend_cap_cents`. Over cap, the job **skips that run**, logs it, and emits `skill.gold.cap_reached` (§7) instead of silently degrading or overspending. Because the cap is shared, a skill with several enrolled targets can have some ticks proceed and others skip in the same sweep, purely on ordering — acceptable (the cap is a monthly ceiling, not a fairness guarantee across targets) but worth surfacing in the panel copy (§10).

*(Amended 2026-12-30, [#326](https://github.com/eyelock/collective/issues/326).)* Scheduled runs are billed as above, whatever the collective's eval payer setting says (ADR-0156 §4). A check a member starts by hand (`POST /v1/skills/{id}/gold/targets/{target_id}/run`) is a run that member starts, so it follows the setting: at `member` it uses the starter's own key, then the collective's, then the platform's, and bills the starter; at `collective` it never uses a member's own key and is shared evenly. With no usable key it does not start (409). The run records the starter as `run_by`. The pass threshold and the alerts (§8) stay with the enrolling member, so the bar does not depend on who clicks, and the run's spend counts towards the skill's shared cap.

*(Amended 2026-12-31.)* The consent is the enrolling member's alone. Only they, while they have write access to the skill, may add a target, raise the cap, shorten the cadence, resume a paused enrollment or enroll the skill again. Other members with write access may only reduce or stop the spend, and the enrolling member may always do so, with or without access. When the enrolling member can no longer write to the skill, the sweep pauses the enrollment and notifies them (`skill.gold.access_lost`). To take the checks over, a member un-enrolls and enrolls, and becomes the member who pays.

### 7. Execution — `GoldEvalWorker` wraps the same `runSilver`, once per due target

`GoldEvalWorker` is a thin River worker, invoked once per `(SkillID, Vendor, Model)` the sweep found due: it sets `harness.Vendor`/`harness.Model` from the job args, resolves `resolveLLM` for `CallerID = enrolled_by`, and calls the existing `s.runSilver(ctx, args)` with `args.Kind = "gold"` (a one-line addition to `SilverEvalArgs`/`runSilver`'s `InsertSkillEval`/`CompleteRun` calls, which already take `Kind` — and now `Vendor`/`Model`, §4 — as row fields). No new eval logic, no new grading logic, no new benchmark shape — Gold is Silver's engine, run once per enrolled target, exactly as ADR-0140 §5 anticipated when it wired the seam. On completion, that target's `last_content_hash` updates to the hash it was actually evaluated against.

### 8. Alerting — one new notification kind on the ADR-0122 rail, named per target

A regressed run emits an outbox event `skill.gold.regressed` carrying `{skill_id, skill_name, vendor, model, previous_pass_rate, current_pass_rate, run_id}` — naming the model is not optional here, since a Partner watching three targets needs to know *which one* broke, not just that "gold regressed." The notifier (ADR-0122) turns this into one `notifications` row (`recipient_kind='partner', recipient_id=enrolled_by`), fanned out through the Partner's existing `delivery_routes` — no new adapter, no new recipient kind. `skill.gold.cap_reached` (§6) reuses the same path. Neither a skipped-as-unchanged tick nor a still-passing-but-regressed tick that's below `regression_delta` on a *different, still-healthy* target generates noise for that other target — alerts are per-target, matching the per-target regression scope in §5.

### 9. Schema summary

```sql
CREATE TABLE skill_gold_enrollment ( … §1 … );
CREATE TABLE skill_gold_targets ( … §1 … );

-- skill_evals: model attribution (§4) + 'skipped' status (§2)
ALTER TABLE skill_evals ADD COLUMN vendor TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_evals ADD COLUMN model  TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_evals DROP CONSTRAINT skill_evals_status_check;
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_status_check
  CHECK (status IN ('queued', 'running', 'passed', 'failed', 'error', 'skipped'));

-- llm_usage: per-skill / per-eval-kind spend, needed for an enforceable cap (§6)
ALTER TABLE llm_usage ADD COLUMN skill_id  UUID REFERENCES skills(id) ON DELETE SET NULL;
ALTER TABLE llm_usage ADD COLUMN eval_kind TEXT;  -- 'bronze'|'silver'|'gold', NULL for non-eval usage
```

No change to `skill_eval_cases` or the `benchmark` JSONB shape.

### 10. Gateway API surface

```
POST   /v1/skills/{id}/gold/enroll        body {targets:[{vendor,model},…] (≥1 required), cadence_days?, spend_cap_cents?} → 201 {enrollment, targets}
PATCH  /v1/skills/{id}/gold/enroll        body {paused?, cadence_days?, spend_cap_cents?} → 200 {enrollment}
DELETE /v1/skills/{id}/gold/enroll        un-enrolls entirely (deletes enrollment + all targets; history stays in skill_evals)
POST   /v1/skills/{id}/gold/targets       body {vendor, model} → 201 {target}          -- add one model to an existing enrollment
DELETE /v1/skills/{id}/gold/targets/{tid} removes one target (history for it stays in skill_evals)
GET    /v1/skills/{id}/gold               → {enrollment?, targets:[{vendor,model,last_check,last_status,regressed}], regression_history:[...]}
```

`GET …/evals/runs` (existing, ADR-0140 §9) already lists all `kind`s newest-first and now (§4) carries `vendor`/`model` on every row, so Bronze/Silver/Gold history — including per-target Gold rows and `status='skipped'` rows — shows in the one existing table with no new list endpoint; `GET /v1/skills/{id}/gold` adds only the enrollment/target-specific rollup (per-target last check + status + regressed flag) the panel needs.

**Amends ADR-0140:** `POST /v1/skills/{id}/evals/runs/silver` gains optional `target_vendor`/`target_model` fields (§3) — a single pin, not a targets array.

### 11. Web surface — a fourth Tests-tab accordion panel, same pattern as Bronze/Silver/Security

S6 (ADR-0145, merged) already landed `#acc-security` alongside `#acc-bronze`/`#acc-silver` and — usefully — already generalized the toggle-group handler to an array form rather than the two-way `if(s)` pattern this ADR originally anticipated having to introduce:

```html
<!-- as merged by S6 (services/web/templates/skill_editor.html:191,212,327) -->
<details id="acc-bronze"   ontoggle="if(this.open){['acc-silver','acc-security'].forEach(...)}">
<details id="acc-silver"   ontoggle="if(this.open){['acc-bronze','acc-security'].forEach(...)}" open>
<details id="acc-security" ontoggle="if(this.open){['acc-bronze','acc-silver'].forEach(...)}">
```

Gold adds the fourth sibling and extends each of the three existing arrays to include `acc-gold`:

```html
<details id="acc-gold" ontoggle="if(this.open){['acc-bronze','acc-silver','acc-security'].forEach(function(id){var e=document.getElementById(id);if(e)e.removeAttribute('open')})}">
  <summary style="padding:0.9rem 1rem;cursor:pointer;list-style:none;display:flex;align-items:center;gap:0.5rem;font-weight:600">
    <span style="font-size:1.1rem">🥇</span> Gold continuous regression
  </summary>
  <!-- body: enroll/pause toggle, target-model chip list (+ Add model),
       cadence picker, shared spend-cap input, per-target last-check +
       status, regression history table — locked (disabled + explanatory
       notice) until the skill has an existing passing Silver row -->
</details>
```

(Bronze/Silver/Security's three existing `ontoggle` arrays each gain `'acc-gold'` — a one-line addition to each, no restructuring; S6's generalized-array pattern means this is now genuinely mechanical rather than the "whoever lands second reworks the toggle logic" coordination this ADR originally flagged before S6 landed.)

Panel contents (HTMX fragments, no new client-side framework):

1. **Locked state** (no passing Silver row yet): *"Earn Silver first, then enroll this skill in Gold."* — no controls.
2. **Unenrolled state**: "Enroll in Gold" button + at least one required target-model picker (chip-add UI, catalogue-sourced) + cadence dropdown (weekly default) + shared spend-cap input, posting `POST …/gold/enroll`.
3. **Enrolled state**: chip list of target models, each removable and each showing its own last-check date + status (`passed`/`failed`/`error`/`skipped — unchanged`/`regressed`); "+ Add model" to grow the set; cadence + cap editable inline (`PATCH`); Pause/Resume; Un-enroll (confirm dialog).
4. **Regression/check history table**: the skill editor already has one shared `#eval-history-slot` (`GET …/eval-history`, `hx-trigger="load, refreshHistory from:body"`) separate from S6's own `#security-history-slot`/`refreshSecurityHistory` — Gold rows join the existing eval-history table, not a new one. That table now needs a **Model column on every row** (Bronze and Silver rows included, per §4) — date, kind, **vendor/model**, status, pass rate (blank for skipped), regressed flag, trigger reason (`content_change` vs `cadence` re-proof). Showing `skipped` rows explicitly is what makes the cost discipline visible — "Gold checked on schedule and spent nothing because nothing changed" is a feature to show, not hide.
5. **🥇 Gold chip / 🛡️ shield chip**: `skill_editor.html`'s title-bar chips are unchanged structurally — the grade chip (`.Skill "grade"`) and the shield chip (`.ShieldStatus`/`.ShieldSeverity`, S6) are already two visually-separate, side-by-side badges per ADR-0133 §2's "never folded together" rule; this ADR only changes what feeds the grade chip's query (`SkillGrade`, §5), not its template. A skill can be Gold *and* Flagged — that combination is explicitly intended, not a bug.

Fully independent of S6 at the data layer: the Gold enrollment/target tables, sweep, and `GoldEvalWorker` share no schema or code path with `skill_security_scans`. The only shared surface is the accordion template region, and S6 having already landed the array-form toggle handler makes this slice's edit there additive and low-risk.

### 12. Scope of S7 vs deferred

**S7 (this slice):**
- `skill_gold_enrollment` + `skill_gold_targets` tables + goose migration
- `skill_evals` gains `vendor`/`model` columns (amends ADR-0156/0140) + `status` gains `'skipped'`
- `llm_usage` gains `skill_id`/`eval_kind` columns (amends ADR-0117/0118), populated by `emitEvalLLMUsage`
- `river.PeriodicJobs` wired (`GoldSweepWorker`, hourly, per-target content-hash gate + skip-if-unchanged + cadence-driven periodic re-proof as the vendor-drift backstop)
- `GoldEvalWorker` (thin wrapper over `runSilver`, `kind='gold'`, one job per due target)
- Per-target regression computation (§5) + the `SkillGrade` rollup amendment (all-targets-passing)
- Shared spend-cap enforcement scoped to `eval_kind='gold'` spend + cap-reached skip/notify (§6)
- `skill.gold.regressed` + `skill.gold.cap_reached` outbox events, named per target → ADR-0122 rail
- Gateway routes: enroll/patch/delete, add/remove target, `GET .../gold`
- **Amendment to ADR-0140:** optional single `target_vendor`/`target_model` on `POST …/evals/runs/silver`
- Web: third Tests-tab accordion panel (`#acc-gold`, chip-list target management) + three-way toggle-group fix + Model column added to the shared eval-history table (all kinds) + optional model dropdown on the existing Silver panel
- E2E chapter: enroll with two target models, one target's cadence-due-but-unchanged tick produces a `skipped` row and zero spend, the other target's changed-skill tick produces a real run, one target regresses and the Gold badge correctly drops to Silver while the other target still shows passing, spend-cap skip, history table shows vendor/model on Bronze/Silver/Gold rows, Silver run with an explicit `target_model` override

**Deferred:**
- Configurable `regression_delta` (platform constant for S7)
- Per-target spend caps (shared skill-level cap for S7; split out if a real collective needs asymmetric budgets per model)
- Direct detection of vendor-side same-id model reweighting (§2) — no reliable API signal exists today; cadence is the coarser mitigation until vendors expose a real version/checksum signal
- Per-run cost estimate shown before enrollment, scaled by target count (`cadence_days` × per-run cost × target count, only on ticks that actually spend)
- Collective-level Gold policy (cap on how many skills/targets a collective may enroll) — no signal yet it's needed before S8's marketplace

---

## Consequences

**Positive**
- No new run engine, no new grading logic, no new scheduler infrastructure — Gold is the seam ADR-0140 explicitly built and named for this slice plus enrollment/target tables and a comparison rule.
- **Cadence checks per target, it doesn't blindly spend** — the content-hash gate means an untouched skill against an untouched target costs nothing between real changes; the history table shows the skipped ticks so the discipline is visible, not hidden.
- **A skill's Gold badge means what it says across every model it's enrolled against**, not just the one that happened to run most recently — the stricter all-targets-passing rollup is a stronger, more honest claim than the single-target design would have made, at the cost of a badge that's easier to lose (any one target regressing pulls it down).
- **Every eval run at every tier now says which model produced it** — closes a real, pre-existing gap (Bronze/Silver already resolved the model but never persisted it) that would have made multi-target Gold history unreadable, and incidentally makes Bronze/Silver history auditable by model for the first time too.
- Silver keeps its one-click, one-model simplicity (an optional override, not a set) — the asymmetry with Gold's set is intentional and matches how the two tiers are actually used (a one-off proof vs. a portfolio watched over time).
- Enrollment-as-consent + a hard, now-accurately-queryable spend cap (via `llm_usage.skill_id`/`eval_kind`) means no Partner is billed for unattended spend they didn't authorize and bound, and the cap can no longer be fooled by conflating Gold spend with Bronze/Silver spend the Partner separately clicked for.
- The alert names the specific model that regressed — a Partner watching several targets knows exactly what broke, not just that something did.

**Costs / constraints**
- Gold spend now scales with the number of enrolled targets, not just cadence — a skill watched against three vendors triples the per-tick spend when all three are simultaneously stale (e.g. right after the skill is edited). The shared cap absorbs this at the skill level, but the enroll UI should say so plainly ("adding a model increases how often this skill's cap gets used") rather than let a Partner discover it via a faster-than-expected cap-reached notice.
- The all-targets-passing rollup means one lagging or newly-added-and-unproven target holds back the whole skill's badge — correct, but worth explicit panel copy ("Gold on 2 of 3 models — GPT-5 hasn't been proven yet") so it doesn't read as an unexplained regression.
- The content-hash gate still cannot see vendor-side drift under an unchanged model id — the one drift class Gold most wants to catch is exactly the one the cheap check is blind to, per target. Cadence remains the deliberate, coarser backstop; panel copy should say a "skipped — unchanged" tick is still doing its job against that risk, not merely a health-check with nothing to report.
- The hourly sweep is the platform's first always-on scheduled workload independent of any request — needs the same operational visibility (logging, a metric, a runbook note) as the outbox drain and notifier projection already have, or a stuck sweep fails silently, the class of failure ADR-0129 addresses.
- A regressed target's owner gets a notification, not a fix — intentional scope (Gold proves drift; it does not repair skills) but should read as a signal in the copy, not an auto-heal promise.
- Un-enrolling (or removing one target) does not delete history — re-adding a target later resumes regression comparison against its old data; worth a UI note rather than a schema change.
- Four-way accordion mutual exclusion via inline `ontoggle` handlers (Bronze/Silver/Security/Gold) is starting to strain the copy-pasted-per-panel array pattern even though S6's generalization keeps each edit mechanical; a shared JS helper (one function, each panel registers its id) is worth doing whenever a fifth panel would otherwise force a fifth hand-written array literal.
