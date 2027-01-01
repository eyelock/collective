# Tutorial 1: First Interaction

End-to-end happy path. Log in as [Kai](./README.md#personas), discover what the collective publishes, broker a call to `tell-me-a-joke`, watch the event flow all the way to the `interactions` table.

The automated twin is [`tests/e2e/01-first-interaction.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/01-first-interaction.sh).

## Setup

The full stack must be running. See the [Tutorials README](./README.md#prerequisites). All commands below assume:

- Keycloak realm `collective` on `:8080` (with users `kai`, `noor`, `sam`)
- Registry on `:7101`, Gateway on `:7100`, Concierge on `:7200`, Meter on `:7300`
- Postgres on `:5432`

## T1.1: Acquire [Kai's](./README.md#personas) token

The CLI does this for you, but knowing the raw flow matters for debugging.

```bash
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
echo "Token length: ${#KAI_TOKEN}"
```

Expected:
```
Token length: 1322    # the exact number varies with the Keycloak build
```

## T1.2: Inspect the token's claims

The platform reads `partner_id` from the JWT, not the `sub` claim.

```bash
echo "$KAI_TOKEN" | python3 -c "
import base64, json, sys
parts = sys.stdin.read().strip().split('.')
payload = parts[1] + '=' * (4 - len(parts[1]) % 4)
print(json.dumps(json.loads(base64.urlsafe_b64decode(payload)), indent=2))" | grep -E '"(partner_id|partner_role|collective_id|iss|aud|preferred_username)"'
```

Expected (order may vary):
```
"iss": "http://localhost:8080/realms/c0",
"aud": "collective-platform",
"preferred_username": "kai",
"partner_id": "00000000-0000-0000-0000-000000000001",
"partner_role": "partner",
"collective_id": "c0",
```

Tests T1.2 / T1.3 / T1.4 assert these three claims individually.

## T1.5: Discover what's published

Discovery returns every agent that you can reach, which is a long list. This command prints only
the entries that Kai owns:

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  http://localhost:7200/v1/concierge/discover | python3 -c '
import json, sys
d = json.load(sys.stdin)
for r in d["results"]:
    if r.get("owner_username") == "kai":
        print(r["name"])
print("caller:", d["caller"])'
```

Expected on a new stack (order may vary):
```
scheduling-agent
tell-me-a-joke
tell-me-a-secret
caller: 00000000-0000-0000-0000-000000000001
```

Each Partner with a workspace has their own copy of the seeded `tell-me-a-joke` and
`tell-me-a-secret` agents. The originals are templates that the collective owns, and discovery does
not list them.

T1.5 asserts that both names are present. T1.6 asserts `caller == Kai's UUID`. The `caller` field is set by the concierge from the validated JWT and proves auth ran.

## T1.7: Filtered discovery

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  'http://localhost:7200/v1/concierge/discover?q=joke' | python3 -c '
import json, sys
for r in json.load(sys.stdin)["results"]:
    print(r["name"], r["owner_username"])'
```

Expected on a new stack — one `tell-me-a-joke` for each Partner with a workspace (order may vary):
```
tell-me-a-joke kai
tell-me-a-joke noor
tell-me-a-joke sam
tell-me-a-joke priya
tell-me-a-joke marcus
tell-me-a-joke jo
```

T1.7 asserts that every result is a `tell-me-a-joke`. T1.7b asserts that none is the template.

## T1.8: Broker a call

Take the `agent_id` of Kai's copy from discovery, then call it:

```bash
JOKE_ID=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  'http://localhost:7200/v1/concierge/discover?q=joke' \
  | python3 -c 'import json,sys; print(next(r["agent_id"] for r in json.load(sys.stdin)["results"] if r["owner_username"]=="kai"))')
curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -d '{"agent_id":"'"$JOKE_ID"'"}' | python3 -m json.tool
```

Expected (the `safeguards` block is shortened here; [Safety Wrapping](./safety-wrapping.md) covers it):
```json
{
  "status": "ok",
  "interaction_id": "<UUID>",
  "engagement_level": "assistant",
  "agent_name": "tell-me-a-joke",
  "owner_partner": "00000000-0000-0000-0000-000000000001",
  "owner_username": "kai",
  "result": {
    "joke": "Why do programmers prefer dark mode? Because light attracts bugs."
  },
  "safeguards": { "…": "…" }
}
```

T1.8 asserts HTTP 200. T1.9 asserts `status == "ok"`. T1.10 asserts the `interaction_id` is UUID-shaped. T1.11 asserts the joke text is non-empty. The automated twin brokers the template's fixed id, which also works.

## T1.12–T1.14: Watch the event reach storage

The gateway emits to `outbox_events` synchronously with its decision. The logger drains the outbox into `interactions` every 500ms. Wait ~1 second, then:

```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT event_type, payload->>'agent_name' AS agent, processed_at IS NOT NULL AS done
  FROM outbox_events ORDER BY created_at DESC LIMIT 1;"
```

Expected (one new processed row):
```
   event_type      |     agent     | done 
--------------------+---------------+------
 interaction.executed | tell-me-a-joke | t
```

```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT
    (SELECT username FROM partners WHERE id = caller_partner) AS caller,
    agent_name, engagement_level, status
  FROM interactions ORDER BY recorded_at DESC LIMIT 1;"
```

Expected:
```
 caller |   agent_name   | engagement_level | status 
--------+----------------+------------------+--------
 kai    | tell-me-a-joke | assistant        | ok
```

T1.12 asserts the outbox grew by exactly 1. T1.13 asserts `interactions` grew by exactly 1. T1.14 asserts the new row reads `kai:ok`.

## What you learned

- A JWT issued by Keycloak carries `partner_id` as a custom claim — that's the identity the platform uses
- The concierge validates the token, queries the registry, forwards the call to the gateway carrying the same Bearer
- The gateway re-validates independently (defence in depth — see Tutorial 2)
- A successful broker emits one `interaction.executed` event into the Postgres outbox transactionally
- The logger drains the outbox into the immutable `interactions` history
- The meter then projects from `interactions` into rolled-up `usage_aggregates` — Tutorial 3 covers that

## Next

[Tutorial 2: Access Control](./access-control.md) — the same loop, but with Sam and an agent he can't reach.
