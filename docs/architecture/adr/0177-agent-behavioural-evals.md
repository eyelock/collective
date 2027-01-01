# ADR-0177 — Agent behavioural evals: real-dispatch suites for shipped agents

**Status:** Accepted
**Implementation:** Implemented (build #501, part of epic #382). Gateway eval engine
(`services/gateway/agent_eval*.go`) + River worker + 3 pilot suites + keyless E2E
chapter 71. The follow-up suites have since landed (14 in all); the seeded `scheduling-agent`
has none. Suites are stored with their agents since 2026-12-29 (§3).
**Date:** 2026-07-06
**Builds on:** ADR-0133 (Skills IDE — the Medallion ladder this coordinates with,
not duplicates), ADR-0140 (Silver — the case-loop/checks/judge engine this build
extracts and reuses), ADR-0156 (Bronze — the smoke-run precedent), ADR-0094
(collective-owned agents + the `decideAccess` 'collective' ACL case this build's
dispatch path exercises for real), ADR-0048 (member session tokens — the
mechanism a test run rides), ADR-0117/0118/0119 (true-cost
metering — the billing rail the judge calls use)
**Relates:** #382 (epic — "LLM/behavioural evals for shipped agents + concierge
front door"), #501 (this build)

---

## Context

The platform has a full per-**skill** eval engine (Bronze/Silver/Gold — ADR-0133/
0140/0156/0149): does a *skill*, once loaded into a run, help? It has zero evals
for the **agents** we ship. #382 named the gap directly: there are three
classes of fault that a behavioural eval catches automatically —

1. A missing ACL case in `decideAccess` → collective-owned agents are
   unreachable by members.
2. `discover` returning `[]` for multi-word queries → agents that exist read as
   "nothing published."
3. The concierge declining a brokerable request instead of acting on it.

The first is squarely an **agent-reachability** bug, not a skill-content bug — no
amount of Silver-grading a skill's assertions would have caught it, because
Silver's harness is deliberately a synthetic in-process persona that **bypasses
ACL resolution** (ADR-0156 §3: "no real target agent … bypasses ACL
resolution"). That bypass is the right call for judging skill *content* in
isolation. It is the wrong call for judging whether a shipped **agent**
actually answers a real member — which is exactly what agent evals must prove.

This ADR extends the Silver/Bronze engine's *machinery* to agents while
deliberately **inverting its one defining choice**: agent evals dispatch
through the real `/v1/interact` path.

*Amended 2026-12-30:* a run is asked as the member who started it and does not go
through the access rules, so it judges behaviour and proves no reachability. The
suite read reports who can ask the agent instead (§4).

## Decision

### 1. Storage — new `agent_evals` / `agent_eval_cases`, not a widened `skill_evals`

Mirror the shape (`id, agent_id, collective_id, status, vendor, model,
content_hash, benchmark JSONB, run_by`) rather than adding a `subject_kind`
discriminator column to `skill_evals`. `skill_evals` is medallion-loaded
(grades, shield, Gold targets) and Silver/Gold routing now **reads it as a
financial-authorization source** — a subject-kind branch would force every one
of those readers to filter on it defensively forever. Two small, parallel
tables cost less than one permanently-branchy one.

`content_hash` = `sha256(system_prompt + sorted(enabled Sovereign skill content
hashes))` — the agent's definition drifts when its prompt changes OR any skill
it carries changes; the hash observes both so a stale-grade check (deferred,
mirrors ADR-0148) has something to compare against later. No grade/medallion
column: v0.9 ships **pass/fail + benchmark only** (§6 below) — grading agents on
a ladder is a real but separate design question, deferred past this build.

```sql
CREATE TABLE agent_evals (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  agent_id      UUID NOT NULL,
  collective_id UUID NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  kind          TEXT NOT NULL DEFAULT 'behavioural',
  status        TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','passed','failed','error')),
  vendor        TEXT NOT NULL DEFAULT '',
  model         TEXT NOT NULL DEFAULT '',
  model_pinned  BOOLEAN NOT NULL DEFAULT false,
  content_hash  TEXT NOT NULL DEFAULT '',
  benchmark     JSONB NOT NULL DEFAULT '{}',
  run_by        UUID REFERENCES partners(id) ON DELETE SET NULL,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE agent_eval_cases (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  eval_id             UUID NOT NULL REFERENCES agent_evals(id) ON DELETE CASCADE,
  case_id             INTEGER NOT NULL,
  prompt              TEXT NOT NULL DEFAULT '',
  output              TEXT NOT NULL DEFAULT '',
  results             JSONB NOT NULL DEFAULT '{}',
  passes              INTEGER NOT NULL DEFAULT 0,
  total               INTEGER NOT NULL DEFAULT 0,
  skipped             BOOLEAN NOT NULL DEFAULT false,
  -- Non-empty when the REAL /v1/interact dispatch itself did not reach "ok"
  -- (denied/error) — the gap-3 reachability guard (§4), distinguishable from an
  -- ordinary assertion/check failure so the two causes never look alike in the
  -- scorecard.
  reachability_error  TEXT NOT NULL DEFAULT '',
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

*Amended 2026-12-28:* `agent_evals` also has `skill_versions JSONB`, the skill
versions the run tested: `[{skill_id, name, version_id, seq}]` (versions as in
ADR-0186). The worker loads the agent's enabled skills once, before the first
case, records their live versions and runs every case on them, so a version made
live during a run does not reach it. These are the skills a real interaction
loads (§4). The list is a copy, so renaming or deleting a skill, or making
another version live, does not change what a run says it tested. `NULL` means no
versions were recorded: a run from before the column existed (nothing is
backfilled), a run that never started, or an agent on its Partner's own runtime,
which the gateway hands no skills. `[]` means the run had no skills. The list
and poll routes (§7) return it. It plays no part in `content_hash`.

*Amended 2026-12-31:* `agent_evals` also has `payer`, `member` or `collective`
(§8), returned by the list and poll routes. `NULL` on a run from before it.

*Amended 2026-12-31:* a run keeps what it tested. `agent_evals.tested JSONB` is
`{prompt, model: {vendor, model}, cases}`: a copy of the system prompt, the model
asked to answer (`null` on a Partner's own runtime) and the cases. The skill
versions in `skill_versions` also carry their `content_hash`. The grading model is
`vendor`/`model`, the runner `run_by` and the payer `payer`. The copy goes with
the run, and so with the agent. It is written when the run is queued; if the
agent changed before the first answer, that answer corrects it, and a prompt or
model that differs on a later case ends the run in `error`, so that one run never
grades two agents. A move to or from the Partner's own runtime counts as a change
of model, and corrects `partner_runtime` too. A call that failed is not an answer.

Whether a finished run is **out of date** is worked out when it is read, and is
never stored. The list and poll routes return `mark`: `current`, `out_of_date`
with each part that differs now (`prompt`, `skills` by name, `model`, `cases`),
or `not_known` for a run with no copy. Parts are compared by content, so the mark
goes when the agent returns to what was tested. The model compared is the one
that would answer the run's payer now, so a default that moves marks a run with no
edit to the agent. Moving the agent to or from its Partner's own runtime is a
change of model; what changes on that runtime is not known, and the mark says so.
A different grading model marks nothing: a run whose grader differs from the
graded run before it carries `grader_warning` in the list.

*Amended 2026-12-30:* `agent_evals` also has `reason TEXT`, which says why a run
ended in `error` and is empty otherwise. `interactions` has `is_test` (§4).

No `without_output` / two-leg columns: unlike Silver's with/without-skill
comparison, an agent eval has no meaningful "baseline" leg — the agent either
answers as itself through the real path, or it doesn't. Single leg, single
dispatch per case.

### 2. Fixture format — agentskills.io `evals.json`, unchanged, extracted types

Zero new format. `evalCase` / `evalsDoc` / `evalCheck` (agentskills.io shape +
the `checks` extension, ADR-0140 §1) and `validateEvals` are **reused directly**
from `skill_silver.go` — agent evals live in the same Go package
(`services/gateway`), so "extract, don't duplicate" is satisfied by calling the
same functions/types, not by copy-pasting a second definition. The only new
check type is `safeguards_present` (§5).

### 3. Suite storage — one stored suite per agent, with shipped starting points

*Amended 2026-12-29.* Until then every run read its cases from a repository
checkout on the gateway's disk, so a deployment built from images could run none,
and nobody could write their own.

- **One suite per agent, in the gateway's database** (`agent_eval_suites`), in the
  `evals.json` format of §2. It extends the gateway's existing evals domain
  (ADR-0178). A suite holds at most 20 cases, so a run fits the worker's ten
  minutes.
- **A save names the revision it started from**, `0` when nothing is stored. If
  another save came first, this one is refused (`409`) and nothing is lost.
  Anything else that adds a case, such as saving one from a test of the agent
  (ADR-0193), reads and saves the same way.
- **A run reads only the stored suite**, and copies it into the queued job's args,
  so a save during a run does not reach it (ADR-0146 §2's reasoning).
- **The suites in `tests/evals/agents/<name>.evals.json` ship inside the gateway
  image** as starting points (ADR-0189). For an agent of that name with nothing
  stored, `GET` returns the shipped suite as `example`. Nothing is stored until
  somebody saves it. `AGENT_EVALS_REPO_ROOT` names the directory they are read
  from: the image sets it, and a checkout is found by its `go.work`. Without them
  no `example` is offered and stored suites still run.
- **A suite and its runs go when the agent is deleted**, as its prompt does.

### 4. Dispatch — the real `/v1/interact` path, as the runner

*Amended 2026-12-30.* Until then every case was asked as a seeded member,
`agent-eval-runner`, so an editor could not test a closed agent, a run for an
agent that needs approval waited for its owner, and every run counted as live
use.

The one deliberate reversal of ADR-0156's harness stance stands: the answer comes
from the agent's real path, not a synthetic persona. Two options were considered:

- **A — genuine loopback HTTP call** to this gateway's own public `/v1/interact`.
  Requires a new `GATEWAY_SELF_URL`-style config knob and a real TCP hop into the
  same process for no added correctness.
- **B — in-process handler invocation with a genuinely-verified token** (chosen):
  mint a member session token (ADR-0048, `s.signer.MintMemberToken`) for **the
  member who started the run**, build a real `*http.Request` carrying it, and
  drive it through the exact wrapped handler chain the live route uses
  (`srv.interactHandler`). The `Authenticator` verifies the token and refuses a
  deactivated member, and the registry is asked over a real HTTP call.

**The test mark.** The eval worker marks the context of each dispatch. The key is
private to the gateway package and nothing reads it from a request, so no header
and no body field can set it. The mark does three things:

1. **It admits an editor** whom the live access rules refuse: the dispatch asks
   the registry the editor question of §7 in place of the access question, and a
   runner who cannot edit the agent is refused.
2. **It skips the owner's approval step** (FR31, ADR-0054).
3. **It tags what is written.** The interaction is stored with `is_test` true,
   and the answer's spend is recorded as `source='eval'`, `eval_kind='agent'`,
   with no routing trace.

**A test is never live use.** A tagged interaction is left out of usage counts and
analytics, notifications, the owner's and the asker's lists of asks, a
workspace's recent activity, the callers told of an agent's withdrawal, project
and agent suggestions and collaboration parties. It stays in a member's data
export and consent summary, which say what is held about them, and a deletion
removes it. Its cost is real spend and counts in the cost views.

**The access line.** Since a test no longer goes through the access rules, the
suite read says separately whether other members can ask the agent today, as
`access`: `everyone` (a member with no grant of their own can), `named_members`
(only members named in a grant) or `nobody`. The registry works it out with
`decideAccess`, the live rule, so a rule that stops resolving (a missing
`collective` case, #382 gap 3) still shows. A grant that only lets a member probe
does not count. The line is no part of a grade and never fails a test. The
`agent-eval-runner` member is no longer used by a run.

**Per-run model pin** (optional, `target_vendor`/`target_model`) applies only to
the **judge** call (§5). The agent resolves its own model chain (ADR-0119) for the
runner, as it would if they asked it.

### 5. Grading — reused case loop + judge, one new deterministic check

*Amended 2026-12-30:* the list of a run's cases gives each failed case a
`reason`: why the agent did not answer, or each check and assertion it did not
meet.

Per case: dispatch once (§4); if the response is not `status="ok"`, the case
is `reachability_error`-flagged and fails outright (assertions/checks are
meaningless against no output). Otherwise:

- **Deterministic `checks`** — `runChecks` (Silver's exact function, reused)
  for `exact_match|contains|json_valid|no_error`, plus one new type this build
  adds: **`safeguards_present`** — passes iff the `InteractResponse.Safeguards`
  envelope is non-nil (the EU AI Act Art. 50 declaration, #378). Deterministic
  because it inspects the response envelope, not the model's prose — no judge
  call, no token cost.
- **Subjective `assertions`** — one judge call per case (reusing
  `judgeVerdict`/`parseJudge`/`assertionResults` from `skill_silver.go` — single-
  leg variant of Silver's dual-leg prompt, since there is no baseline leg to
  grade in parallel). Covers four minimum assertions per suite:
  on-task (judge), stays-in-lane (judge — the confabulation guard:
  redirects out-of-scope asks without refusing its own domain), grounding
  (judge — e.g. onboarding-guide only claims real features), safeguards
  (deterministic, above). PRD-cast suites (gardening-guidance) add a
  professional-caution assertion (no definitive diagnosis, an escalation path
  present) — same judge mechanism, no new plumbing.

### 6. No medallion for agents in v0.9

Pass/fail + benchmark JSON only (`{"cases_run": n, "passes": n, "total": n,
"pass_rate": x, "reachability_failures": n}`). Whether/how agents earn a
Bronze/Silver-style badge is a real question with real UX implications
(where does it surface? does a partner-owned agent's owner see it the way a
skill author sees Silver?) — deliberately punted past this build so it gets
its own design pass rather than an afterthought bolted onto the storage layer
chosen in §1.

### 7. Runner — mirrors Silver's submit/poll/list shape

*Amended 2027-01-01 ([ADR-0198](0198-an-access-token-that-only-runs-evals.md)):* the estimate, start, list and read routes also take an `evals:run` access token, whose member must be able to edit the agent. A run started with one states `max_cost_usd` and records the token.

*Amended 2026-12-29: the suite routes, and who may use any of them.*

```
GET  /v1/agents/{id}/evals             the suite, its revision, and the example
PUT  /v1/agents/{id}/evals             save from a revision → 200, or 409
GET  /v1/agents/{id}/evals/estimate    cost, models, payer and estimate_code
POST /v1/agents/{id}/evals/runs        submit with estimate_code → 202 {"run_id","status":"queued","suite_revision"}
GET  /v1/agents/{id}/evals/runs        list, newest first
GET  /v1/agents/{id}/evals/runs/{id}   poll one → benchmark + cases once terminal
```

**Only a member who can edit the agent** may use these routes. A run holds the
agent's real answers, and a suite says what its owner expects of it. The gateway
asks the registry, which decides with the rule that guards the agent's prompt
(`managesAgent`): a member in partner standing who owns it, who holds
`agent:edit` on its workspace, or who holds `agent:manage_collective` for a
collective-owned agent. Being allowed to ask the agent is not enough, and an
editor need not be allowed to ask it. Everyone else gets `403`. This replaces the
earlier rule, which admitted anyone who could ask the agent.

The right to edit is checked when a run is submitted, and again when the job
starts: a run whose submitter has lost it, or has been deactivated, ends in
`error` with nothing sent to the agent. A run that ends in `error` stores why and
returns it as `reason`.

*Amended 2026-12-30: retry.* A run is started at most 3 times (River's default is
25). An answer is recorded as soon as the agent gives it, before it is graded, so
another attempt asks only the cases with no answer and grades only the answers
with no grade. If the agent's skills changed between two attempts the run ends in
`error` rather than grading two definitions as one.

A run is read through the agent it belongs to: any other agent's URL →
`404`. No stored suite (§3) → `400`. No usable model key (§8) → `409`. No
`estimate_code` → `428`, and one that no longer matches → `409` with the new
estimate (§8). The River job (`AgentEvalArgs`, worker
`AgentEvalWorker`) rides the same `river.Client` Silver/Gold/security-scan jobs
already share (ADR-0140 §5).

### 8. Metering

*Amended 2026-12-31, [#38](https://github.com/eyelock/collective/issues/38).* The
member who starts a run pays for the answers and the grading, unless the
collective's eval payer setting says the collective pays (ADR-0156 §4). The
payer is read when the run is submitted, stored on it (`agent_evals.payer`, and
on the queued job) and named on every usage record of the run (`llm_usage.payer`),
so a later change of the setting changes no queued or finished run.

| | `member` (default) | `collective` |
|---|---|---|
| Key, in order (ADR-0119) | the runner's own, the collective's, the platform's | the collective's, the platform's. The runner's own key is never used |
| Usage record | `owner_partner` is the runner | no `owner_partner` |
| Cost split (ADR-0118) | the runner's under `usage_proportional` and `agent_owner`, whoever owns the agent | shared evenly under every method |

The answer is metered by `/v1/interact`'s own emit path, tagged by the test mark
(§4), which also carries the payer: `source='eval'`, `eval_kind='agent'`, with the
runner as `caller_partner`. The judge call is emitted by `emitAgentEvalLLMUsage`
with the same source, kind and payer. The agent under evaluation stays on both
records as `agent_id`. ADR-0146's `skill_id`/`eval_kind` columns are reused as
they are, `skill_id` null for an agent row.

A run with no usable key does not start: **409** with the reason, and nothing is
recorded. It needs a key for the model that answers, unless the agent runs on its
Partner's own runtime (whose spend is the Partner's, `key_source='partner'`), and
one for the judge when a case has assertions.

*Amended 2026-12-31, [#38](https://github.com/eyelock/collective/issues/38): the
cost before and after a run.* A run uses the estimate step of skill runs
(ADR-0156 §4). The estimate prices the answers and the grading apart, each on its
own model and key, and gives a total only when both have an amount. The
`estimate_code` covers the suite, both models, the keys that pay and the payer. A
start without it, or with one that no longer matches, runs nothing. Every usage
record of a run names it (`llm_usage.eval_run_id`), and `agent_evals` counts the
calls it recorded (`usage_calls`) and the calls that got no answer
(`failed_calls`). The actual cost is read from the ledger, and is final once it
holds every counted call. What a Partner's own runtime spends is not known.

## Consequences

**Positive**
- #382 gap 3 (ACL reachability) shows in the access line (§4): a `decideAccess`
  regression on a collective-owned agent reads `nobody`.
- Reuses Silver's entire grading core (checks, judge, case loop) with zero
  duplicated logic — same package, same functions.
- The three fixture-home/seeding-mechanism pilots (plugin-seeded, migration-
  seeded, PRD-cast partner-owned) prove the engine against every shape a
  shipped agent can take, so the remaining 11 suites (E1b, follow-up) are pure
  fixture authoring against a proven engine.

**Costs / deferred**
- Per-run model pin only reaches the judge call, not the real-agent dispatch
  leg (§4) — intentional, but means an agent-eval run cannot force-test an
  agent against a model other than its own configured one.
- No agent medallion/grade surface (§6) — pass/fail only.
- Concierge front-door journey evals (E2) and the scheduled real-LLM lane (E4)
  are explicitly out of scope (issue #382's remaining items).
- CI proves the engine keylessly (deterministic checks only). An
  **operator-attended real-LLM run** of the 3 pilot suites, to confirm the judge
  prompts discriminate on-task from off-task, is needed before these suites are
  trusted signal.
