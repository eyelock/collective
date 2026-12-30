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
mechanism the eval-runner identity rides), ADR-0117/0118/0119 (true-cost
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
through the real `/v1/interact` path as a real collective member, so every
run is simultaneously a behavioural judgment AND an end-to-end ACL/reachability
proof.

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

### 4. Dispatch — the real `/v1/interact` path, as a real collective member (the inversion)

This is the one deliberate reversal of ADR-0156's harness stance. Two
implementation options were considered:

- **A — genuine loopback HTTP call** to this gateway's own public `/v1/interact`.
  Correct in principle, but requires a new `GATEWAY_SELF_URL`-style config knob
  and a real TCP hop into the same process for no added correctness.
- **B — in-process handler invocation with a genuinely-verified token** (chosen):
  mint a real collective member session token (ADR-0048,
  `s.signer.MintMemberToken`) for a **designated per-collective eval-member
  Partner**, build a real `*http.Request` carrying it as a Bearer header, and
  drive it through the **exact same wrapped handler chain the real route
  uses** — `authn.Middleware(http.HandlerFunc(srv.handleInteract))`, captured
  once at boot as `srv.interactHandler` and reused by both the live mux route
  and the eval worker.

(B) is not a shortcut: the token is independently verified by the same
`Authenticator` instance the real route uses (real signature check against
this gateway's own published JWKS); `handleInteract` forwards that verified
token to the registry over a real HTTP call
(`registryClient.ResolveAccess` → `tokenFromContext`), so ACL resolution is
the registry's **real, network-crossing** decision — `decideAccess`, the
`collective`/`open`/`partner` rows, the lot. The only thing skipped is a
redundant TCP round-trip into the same process, which carries no semantic
weight. This satisfies #382 gap 3 by construction: a missing
'collective' case in `decideAccess` would fail **every** agent-eval run for every
collective-owned agent, distinguishably (§1's `reachability_error` column),
not silently.

**The eval-member identity.** One Partner row per collective, fixed username
`agent-eval-runner`, seeded by migration (no Keycloak login, no workspace — it
never authenticates any other way and owns nothing). It carries no
`network_membership` row, so the registry's `Standing()` resolves it to
`'partner'` — an ordinary full member, exactly the caller a `collective`/`open`
ACL grant is written for. **To prove a denial distinguishably** (the acceptance
criterion), a test seeds a `partner:<agent-eval-runner-id>` deny row before the
run — the same mechanism a real ACL misconfiguration would trip.

**Per-run model pin** (optional, mirrors Silver §3's `target_vendor`/
`target_model` shape) applies only to the **judge** call (§5) — the real-agent
leg dispatches through `/v1/interact`, which resolves the agent's *own*
configured model chain (ADR-0119) exactly as a real member's call would; there
is deliberately no per-eval-run override of that resolution; overriding it
would make the run test a different model than the agent actually ships with,
defeating the reachability proof's point.

### 5. Grading — reused case loop + judge, one new deterministic check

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

*Amended 2026-12-29: the suite routes, and who may use any of them.*

```
GET  /v1/agents/{id}/evals             the suite, its revision, and the example
PUT  /v1/agents/{id}/evals             save from a revision → 200, or 409
POST /v1/agents/{id}/evals/runs        submit → 202 {"run_id","status":"queued","suite_revision"}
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
starts: a run whose submitter has lost it ends in `error` with nothing sent to the
agent. A run is read through the agent it belongs to: any other agent's URL →
`404`. No stored suite (§3) → `400`. The River job (`AgentEvalArgs`, worker
`AgentEvalWorker`) rides the same `river.Client` Silver/Gold/security-scan jobs
already share (ADR-0140 §5).

### 8. Metering

The real-agent dispatch leg's cost is metered **automatically, unchanged** —
`/v1/interact`'s existing `emitOutbox` → `emitLLMUsage` path fires exactly as
it would for a real member's call (`source='gateway'`, attributed to the agent
normally). Only the **judge** call is new spend, emitted via
`emitAgentEvalLLMUsage` (`source='eval'`, `eval_kind='agent'`,
`agent_id` populated so it attributes to the agent under evaluation — llm_usage
already carries `agent_id`/`owner_partner` generically; ADR-0146's
`skill_id`/`eval_kind` columns are reused as-is, `skill_id` left null for an
agent-kind row).

## Consequences

**Positive**
- Closes #382 gap 3 (ACL reachability) *by construction*, not by a bolted-on
  extra check — any future `decideAccess` regression on a collective-owned
  agent fails every one of that agent's eval runs, distinguishably.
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
