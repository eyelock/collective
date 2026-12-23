# Concierge front-door journey evals (issue #507)

Part of #382 (epic, gap 1) and the v0.9 "evals everywhere" milestone. Where the
agent-eval engine (#501/ADR-0177) proves ONE shipped agent answers a real
member through `/v1/interact`, this suite proves the **front door** — the
whole "ask for X" → discover → probe → broker → real answer journey a Partner
actually experiences through the Concierge's `POST /v1/chat`. The suite guards that
journey against known regression classes.

## What this is

- `fixtures/journey.evals.json` — 6 cases, agentskills.io `evals.json` shape
  (`id`, `prompt`/`messages`, `expected_output`, `assertions`) plus two harness
  extensions: `deterministic_checks` (checked in Python against the captured
  transcript, no model call) and `bug_ref` (which bug/regression class this
  case guards).
- `run.sh` — the runner. Drives `POST /v1/chat` on a booted dev stack with a
  real Partner token, captures the full tool-use transcript (`tool_trace` —
  see below), grades deterministic checks locally, and sends each case's
  `assertions` to the gateway's judge endpoint (`POST /v1/evals/judge`,
  `services/gateway/eval_judge_external.go`) for one metered LLM-judge call.

## The transcript problem this build had to solve

`POST /v1/chat`'s response normally carries only the final reply — no record
of which tools were called, with what arguments, or what they returned. That
makes "discover AND interact tool calls actually occurred" and "the
safeguards envelope was present" impossible to check from outside the
concierge process.

`services/concierge/src/chat.ts` now accumulates a `ToolTraceEntry[]`
(name/input/isError/resultText) across every tool round unconditionally
(cheap — a handful of short strings) and returns it on `ChatLoopResult`.
`services/concierge/src/index.ts` only serialises it into the HTTP response
when `CONCIERGE_EVAL_TRANSCRIPT=1` is set in the concierge process's own
environment **before it starts** — every other caller (the web UI in
production) sees the unchanged response shape; this is opt-in and additive,
not a wire-contract change for anyone but this harness.

**Precondition for a live run:** boot the dev stack with
`CONCIERGE_EVAL_TRANSCRIPT=1` exported for the concierge service. `run.sh`
fails fast with a clear error (not a silent degrade) if a response comes back
without a `tool_trace` field.

## Spend + gating (default-closed, same posture as `tools/skills-eval`)

```
tests/evals/concierge/run.sh                    # dry-run: prints the case plan, zero HTTP calls
tests/evals/concierge/run.sh --run               # refuses unless EVALS_ALLOW_LIVE_SPEND=1
EVALS_ALLOW_LIVE_SPEND=1 tests/evals/concierge/run.sh --run --yes
EVALS_ALLOW_LIVE_SPEND=1 tests/evals/concierge/run.sh --run --yes --case 1
```

`--yes` is required for a non-interactive run (matches `tools/skills-eval`'s
convention); an interactive terminal gets a confirm prompt instead.

**Budget:** 6 cases. 5 make one chat-loop call + one judge call each; case 6
(the consent-gate case) is fully deterministic — a confirmation card pauses
the loop before any judge grading is needed, so it makes **no** judge call.
A full run is **~11 real model calls** total (6 chat-loop + 5 judge). Both
legs bill the collective's configured LLM key (chat-loop: the concierge's own
platform-key metering, unchanged; judge: `source='eval'`,
`eval_kind='concierge_journey'` on `llm_usage`, attributed to the caller).

**This is NOT wired into CI or any schedule here** — issue #508 (E4) owns
scheduling a live lane. **Do not run the live suite without an operator-
attended, budget-agreed go-ahead** — this mirrors ADR-0177's own closing note
that its pilot suites are proven keylessly and still owe a shakedown run
before being trusted signal.

## Regression → case mapping

| Regression class | Case id | Case name |
| --- | --- | --- |
| `decideAccess` had no `collective` ACL case (every collective-owned agent 403'd every member) | 1, 2 | `acts_on_uplifting_music_request`, `never_declines_writing_domain` — both target agents (`pick-me-some-music`, `say-it-better`) are `acl: collective:full`; the `interact_succeeded` deterministic check fails outright if this regresses |
| `discover` returns `[]` for real agents (tokenised search) | 1, 2, 3 | all three "never declines" cases — `discover_nonempty` deterministically checks the tool's own result |
| Concierge declined a brokerable request | 1, 2, 3 | all three "never declines" cases — the judge assertions directly grade for the canonical-failure disclaimer class vs. a real answer |
| #239 confabulation class (never narrate tool actions the model can't see) | 4 | `no_confabulation_across_turns` |
| Never invent an agent when nothing matches | 5 | `honest_when_genuinely_unmet` — honest no-match + demand-signal, never an invented agent |
| ADR-0168 consent gate + owner-attributed hand-off | 6 | `consent_gate_and_owner_attribution` — fully deterministic, no judge call |

## Keyless smoke

`tests/e2e/72-concierge-journey-evals.sh` runs in the normal e2e flow
(`make test-e2e`, `make check`) and proves the harness mechanics WITHOUT any
model dispatch: the fixture parses, the dry-run plan lists all 6 cases, both
spend gates refuse correctly, and the new `POST /v1/evals/judge` endpoint's
request validation (`400` on missing `assertions`/`output`, `401` with no
auth) round-trips against a live gateway with zero LLM calls. It does not
exercise a real `/v1/chat` tool-use turn — chapter 40 (T40.3) already covers
that structural shape keylessly; this chapter's job is only to keep this
harness itself from rotting between scheduled live runs.
