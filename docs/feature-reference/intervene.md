# Tutorial 39: Intervening in an Interaction (the Approval Gate)

By default an `assistant`-level call runs the moment it's authorised — the agent answers and the caller gets the result in one round-trip. **FR31** gives the agent owner a say *before* that happens: mark an agent **requires_approval**, and a qualifying interaction is **parked** instead of run. The owner then **approves** it (the gateway invokes the agent and records the real interaction) or **stops** it (terminal). Nothing the agent does is half-finished — it never starts until the owner decides (ADR-0054).

This is a **pre-invocation gate**, not a mid-execution pause: the request returns `202 Accepted` immediately with a pending `interaction_id`, and the owner acts on it later. It applies only to the auto-invoking paths (`assistant` and Partner-hosted runtimes) — `question`/`review`/`consultancy` already have their own human gates.

The automated twin is [`tests/e2e/39-fr31-intervene.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/39-fr31-intervene.sh).

Agent detail page on the Setup tab, with the description editor and the row of tabs.

![Agent detail page on the Setup tab, with the description editor and the row of tabs](images/intervene-agent-setup.png)

## Roles

| Role | Who | Can |
|---|---|---|
| **owner** | the agent owner | enable/disable the gate, approve / stop parked interactions, see the pending queue |
| **caller** | anyone with access | interact; gets `202 pending_approval` instead of a result until the owner decides |

## Setup

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")

KAI_ID="00000000-0000-0000-0000-000000000001"   # owner of the joke agent
SAM_ID="00000000-0000-0000-0000-000000000003"   # caller
# Kai's own copy of tell-me-a-joke (the collective owns the seeded template)
JOKE_ID=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0" \
  | python3 -c "import json,sys; print(next(a['agent_id'] for a in json.load(sys.stdin)['agents'] if a['name']=='tell-me-a-joke'))")
```

## T39.1: The owner enables the gate

`requires_approval` is owner metadata on the agent (not an ACL). Toggle it with `PATCH /v1/agents/{id}` — gated by `agent:edit` on the agent's workspace.

```bash
curl -s -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"requires_approval":true}' "http://localhost:7101/v1/agents/$JOKE_ID" | python3 -m json.tool
```

Expected: `{"status":"ok","requires_approval":true}`.

## T39.2–T39.5: The caller interacts → parked, owner notified

With the gate on, Sam's interaction is **not** run. The gateway parks it and returns `202`.

```bash
RESP=$(curl -s -w $'\n%{http_code}' -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"message\":\"tell me one\"}}" \
  http://localhost:7100/v1/interactions)
echo "$RESP" | sed '$d' | python3 -m json.tool   # body
echo "$RESP" | tail -n1                          # HTTP code → 202
PID=$(echo "$RESP" | sed '$d' | python3 -c "import json,sys; print(json.load(sys.stdin)['interaction_id'])")
```

Expected: `status: "pending_approval"`, an `interaction_id`, and HTTP `202`. A row lands in `pending_interactions` (status `pending_approval`) and the lifecycle event projects into `interactions`. The notifier projects an `interaction_pending_approval` notification to **Kai**:

```bash
sleep 2
curl -s -H "Authorization: Bearer $KAI_TOKEN" http://localhost:7100/v1/notifications | python3 -m json.tool
```

## T39.6–T39.8: Authority is ownership

Only the **owner** can approve or stop. The caller and unrelated Partners get a silent `404` (the gate never leaks the interaction's existence):

```bash
# Sam (the caller, not the owner) cannot approve → 404
curl -s -o /dev/null -w "%{http_code}\n" -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  "http://localhost:7100/v1/interactions/$PID/approve"

# Kai's pending queue lists what's awaiting his decision
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7100/v1/interactions?status=pending_approval" | python3 -m json.tool
```

Expected: `404`, then a `pending` array containing `$PID` with the caller, agent, and engagement level.

## T39.9–T39.12: The owner approves → the agent runs

Approval re-enters the normal invocation path: the gateway runs the agent **now**, attaches the assistant safeguards, and records the real `interaction.executed` (status `ok`).

```bash
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7100/v1/interactions/$PID/approve" | python3 -m json.tool
```

Expected: `status: "ok"`, the agent's `result` (the joke) plus the `safeguards` block. The `pending_interactions` row is `approved`, and Sam gets an `interaction_approved` notification. Approving again returns `409` — it's no longer pending.

**While the run is under way.** The row is `approved` before the agent starts, so the interaction has left the pending queue. A second approval or a stop, from another tab for example, is refused with `409` `interaction is approved` (or `interaction is no longer pending` when the two arrive together). The second approval starts no run, and the stop does not end the run that has started ([ADR-0197](../architecture/adr/0197-an-approval-is-claimed-before-its-run.md)). When a stop and an approval arrive together, the first one saved wins and the other gets the `409`.

**If the gateway restarts during the run.** The interaction stays `approved` with no result. About five minutes after the approval, the gateway records it with status `cancelled`, and Sam's notification says the run was cancelled. Sam asks again to get an answer. The model calls of the lost run are not metered.

**If the owner leaves.** The approval is used up as soon as the run starts. Close the connection during the run and the run stops, the interaction is still `approved`, its record has status `cancelled` with the usage of the model calls that had finished, and Sam's `interaction_approved` notification says the run was cancelled. Sam asks again to get an answer ([ADR-0196](../architecture/adr/0196-an-approval-or-mention-cut-short-is-recorded.md)).

## T39.13–T39.16: …or the owner stops it

A second interaction, this time stopped. `stop` is terminal — the agent never runs.

```bash
PID2=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"message\":\"and another\"}}" \
  http://localhost:7100/v1/interactions | python3 -c "import json,sys; print(json.load(sys.stdin)['interaction_id'])")

curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "http://localhost:7100/v1/interactions/$PID2/stop" | python3 -m json.tool
```

A stop works only while the interaction is still pending.

Expected: `status: "stopped"`. The row flips to `stopped` and Sam gets an `interaction_stopped` notification.

## T39.17: Disable the gate → synchronous again

```bash
curl -s -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"requires_approval":false}' "http://localhost:7101/v1/agents/$JOKE_ID" >/dev/null

curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"message\":\"now\"}}" \
  http://localhost:7100/v1/interactions | python3 -m json.tool
```

Expected: `status: "ok"` immediately — with the gate off, the interaction runs synchronously as before.

## The same flow via the CLI

```bash
# Owner: enable the gate (or pass -requires-approval at create time)
collective login -user kai -password dev
collective workspace agent update tell-me-a-joke -requires-approval

# Owner: see and act on the queue
collective interactions pending
collective interaction approve <interaction_id>
collective interaction stop    <interaction_id>

# Owner: turn the gate back off
collective workspace agent update tell-me-a-joke -no-requires-approval
```

`collective workspace agent create -name <name> -requires-approval` gates an agent from the start.

## Lifecycle

```
interact (requires_approval) ─▶ pending_approval ──approve (owner)──▶ approved   (then the agent runs, real interaction recorded)
                                                └──stop (owner)─────▶ stopped    (agent never runs)
```

## Why pre-invocation, not mid-execution

The gateway invokes agents synchronously inside the HTTP request. Pausing an agent *mid-run* would mean holding a connection and an in-flight execution open across an unbounded human-decision window — and risk an agent half-run with side effects. Deferring the invocation entirely sidesteps all of that: there's nothing to suspend, the caller isn't blocked (`202`), and approval re-enters the same invocation path cleanly (ADR-0054).

## What you've now seen end-to-end

- An owner can **intervene before their agent acts** — enable `requires_approval`, and interactions park instead of run (FR31)
- The caller gets `202 pending_approval` with an `interaction_id`; the owner is notified
- **Approve** runs the agent + records the real interaction; **stop** ends it without running — both owner-only, authority by ownership (no new RBAC)
- The pending queue (`GET /v1/interactions?status=pending_approval`), CLI verbs, and notifications close the loop
- Disabling the gate restores synchronous behaviour

## What's NOT here yet

- Mid-execution pause (this is a pre-invocation gate by design)
- Per-ACL-level or per-caller approval granularity (the toggle is agent-wide)
- Auto-expiry of long-unanswered pending interactions
- A caller-facing "fetch my approved result" endpoint (the result lands in the `interactions` projection)
