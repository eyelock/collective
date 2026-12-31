# Tutorial 38: Agent Withdrawal (FR74)

For EU AI Act compliance, Partners can withdraw their agents
and have associated interaction data marked historical. This chapter covers the withdrawal flow
introduced in Phase 4 Track C (ADR-0055).

The automated twin is [`tests/e2e/38-agent-withdrawal.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/38-agent-withdrawal.sh).

## What withdrawal does

Withdrawing an agent atomically:

1. Sets `agents.withdrawn_at = now()` — the agent is locked out of the gateway immediately.
2. Marks every row in `interactions WHERE agent_id = X` as `is_historical = true`.
3. Removes the agent from the YNH marketplace (`agent_publications`).
4. Writes an `agent_withdrawn` outbox audit event.
5. Notifies every partner who previously interacted with the agent via an `agent_withdrawn`
   notification.

The agent also leaves its plugin's bundle. A new `git clone` and a new ZIP from the plugin's install
address contain neither the agent nor the skills only it used. A skill stays if another agent in the
bundle uses it, or if it is attached to the plugin itself. Copies already installed do not change.

Withdrawal is **terminal** — there is no reactivation endpoint. The owner creates a new agent if
they wish to resume service.

## Setup

```bash
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"
# Kai's own copy of tell-me-a-joke (the collective owns the seeded template)
JOKE_ID=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0" \
  | python3 -c "import json,sys; print(next(a['agent_id'] for a in json.load(sys.stdin)['agents'] if a['name']=='tell-me-a-joke'))")
```

## T35.1–T35.2: Sam interacts, then Kai withdraws

```bash
# Sam interacts with the joke agent before withdrawal.
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"agent_id":"'"$JOKE_ID"'","engagement_level":"assistant","payload":{"question":"tell me a joke"}}' \
  http://localhost:7100/v1/interactions | python3 -m json.tool

# Kai withdraws the joke agent.
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/agents/$JOKE_ID/withdraw?collective_id=c0&caller=$KAI_ID" \
  | python3 -m json.tool
```

Expected response:
```json
{"agent_id": "<the ID of Kai's joke agent>", "status": "ok", "withdrawn_at": "2026-05-26T12:00:00Z"}
```

## T35.3–T35.5: Database state

```bash
# withdrawn_at is set.
docker compose exec -T postgres psql -U collective -d collective -c \
  "SELECT name, withdrawn_at FROM agents WHERE id = '$JOKE_ID';"

# Interactions are historical.
docker compose exec -T postgres psql -U collective -d collective -c \
  "SELECT COUNT(*) AS historical FROM interactions WHERE agent_id = '$JOKE_ID' AND is_historical = true;"

# Active agent list excludes the withdrawn agent.
curl -s -H "Authorization: Bearer $KAI_TOKEN" "http://localhost:7101/v1/agents?collective_id=c0" | python3 -c \
  "import json,sys; d=json.load(sys.stdin); print([a['agent_id'] for a in d])"
```

The ID of Kai's joke agent is not in the list.

## T35.6–T35.7: Gateway lockout

```bash
# Marketplace bundle returns 404.
curl -s -o /dev/null -w "%{http_code}" -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/agents/$JOKE_ID/bundle"
# → 404

# Gateway rejects new interactions.
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"agent_id":"'"$JOKE_ID"'","engagement_level":"assistant","payload":{"question":"still there?"}}' \
  http://localhost:7100/v1/interactions | python3 -m json.tool
# → {"status": "denied", "reason": "agent not found"}
```

## T35.8: Notification

```bash
docker compose exec -T postgres psql -U collective -d collective -c \
  "SELECT notification_type, preview FROM notifications
   WHERE recipient_id = '$SAM_ID'
     AND notification_type = 'agent_withdrawn'
     AND subject_id = '$JOKE_ID'::uuid;"
```

Sam receives one `agent_withdrawn` notification. If multiple partners had interacted they would
each receive one. The unique index `(recipient_kind, recipient_id, notification_type, subject_id)` prevents
duplicates on retries.

## T35.9: Owner's workspace view

The owner can still see the agent in their workspace list — it is shown with `withdrawn_at`
populated and a `WITHDRAWN` badge in the web UI. The ACL history and interaction record are
preserved for reference.

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0&caller=$KAI_ID" \
  | python3 -c "import json,sys; d=json.load(sys.stdin); [print(a['agent_id'], a.get('withdrawn_at','active')) for a in d.get('agents',[])]"
```

## T35.10–T35.11: Edge cases

A second withdrawal attempt on an already-withdrawn agent returns **409 Conflict** — the handler
queries `withdrawn_at IS NULL` so the check is idempotent.

A withdrawal by a non-owner returns **403 Forbidden** — the registry enforces `agent:delete`
permission on the agent's workspace, which only the workspace owner holds by default.

## Web UI

Withdraw this agent panel with its warning and Withdraw agent button.

![Withdraw this agent panel with its warning and Withdraw agent button](images/agent-withdrawal-withdraw.png)

Kai's agent detail page at `/workspaces/kai/agents/<agent-id>` shows a **Withdraw agent** section
in a danger zone at the bottom of the page. Clicking it opens a confirmation dialog before
submitting. After withdrawal the page reloads and shows the `WITHDRAWN` badge in the heading; the
ACL editor and engagement buttons are disabled for a withdrawn agent.

## Cleanup

Withdrawal is permanent in production. On a dev stack, run this to restore Kai's joke agent for the
chapters that follow. The E2E script does the same.

```bash
docker compose exec -T postgres psql -U collective -d collective -c \
  "DELETE FROM notifications WHERE notification_type='agent_withdrawn' AND subject_id='$JOKE_ID'::uuid;
   UPDATE interactions SET is_historical = false WHERE agent_id='$JOKE_ID';
   UPDATE agents SET withdrawn_at = NULL WHERE id='$JOKE_ID';"
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/agents/$JOKE_ID/publish?collective_id=c0" > /dev/null
```
