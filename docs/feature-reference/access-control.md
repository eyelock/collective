# Tutorial 2: Access Control

The "tell me a secret" example. Every access path Phase 1 supports — open access, owner override, partner-specific deny — plus the JWT gates at both concierge and gateway.

The automated twin is [`tests/e2e/02-access-control.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/02-access-control.sh).

Agent Permissions tab showing current ACLs and effective access for each member.

![Agent Permissions tab showing current ACLs and effective access for each member](images/access-control-agent-permissions.png)

Permissions tab: current ACLs, effective access, change history, ACL editor, preview and member access check.

![Permissions tab: current ACLs, effective access, change history, ACL editor, preview and member access check](images/access-control-acl-preview.png)

## Setup

Same stack as Tutorial 1. Two tokens this time:

```bash
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
```

## The ACL Resolution Order (read this first)

The registry resolves access for every interaction. It answers on two routes, with the same decision:

- **`GET /v1/internal/agents/{id}/access`** is what the gateway reads before it runs an agent. It accepts only the gateway's call-token, which names the caller.
- **`GET /v1/agents/{id}/access`** is what a member reads. The caller comes from the member's token, and a `?caller=` parameter is ignored. An Associate who can neither see nor use the agent gets a 404.

The decision applies these rules, most specific first:

1. **Partner-specific ACL** (`subject = 'partner:<caller_uuid>'`) — wins if it exists, even for the agent's owner
2. **Owner override** — caller equals the agent's `owner_partner`, no partner-specific row
3. **Open ACL** (`subject = 'open'`) — applies to anyone authenticated who didn't hit (1) or (2)
4. **Default deny**

The seed data uses (2), (3), and (4) to keep each rule load-bearing:

| Agent | ACL rows | Effective rule |
|---|---|---|
| `tell-me-a-joke` | `open=full` | anyone authenticated, allowed |
| `tell-me-a-secret` | `open=denied` | only the owner ([Kai](./README.md#personas)), via owner override |

## 2A — JWT authentication gates

The concierge enforces, AND the gateway enforces independently. Either layer alone would reject — but having both means an attacker who bypasses the concierge cannot reach the gateway.

### T2.1: No header, concierge 401

```bash
curl -s -o /dev/null -w "%{http_code}\n" -X POST http://localhost:7200/v1/concierge/broker \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001"}'
```

Expected: `401`

### T2.2: Garbage token, concierge 401

```bash
curl -s -o /dev/null -w "%{http_code}\n" -X POST http://localhost:7200/v1/concierge/broker \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer not.a.real.jwt" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001"}'
```

Expected: `401`

### T2.3 / T2.4: Garbage and signature-tampered tokens — gateway rejects directly

These bypass the concierge and hit the gateway. Defence in depth.

```bash
# T2.3: garbage token straight at the gateway
curl -s -o /dev/null -w "%{http_code}\n" -X POST http://localhost:7100/v1/interactions \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer not.a.real.jwt" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001"}'

# T2.4: signature-tampered token
TAMPERED="${KAI_TOKEN%.*}.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
curl -s -o /dev/null -w "%{http_code}\n" -X POST http://localhost:7100/v1/interactions \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer $TAMPERED" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001"}'
```

Expected both: `401`

## 2B — Open access

### T2.5–T2.6: [Sam](./README.md#personas) calls `tell-me-a-joke`

`tell-me-a-joke` has an `open=full` ACL. Anyone authenticated can call it.

```bash
curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001"}' | python3 -m json.tool
```

Expected: HTTP 200, `agent_name == "tell-me-a-joke"`, joke in `result`.

## 2C — Owner override

### T2.7–T2.8: Kai calls `tell-me-a-secret`

`tell-me-a-secret` has only `open=denied`. Kai is allowed via the owner override (he owns the agent and no partner-specific row exists for him).

```bash
curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000002"}' | python3 -m json.tool
```

Expected: HTTP 200 with the secret in `result`.

## 2D — Denied

### T2.9–T2.11: Sam calls `tell-me-a-secret`

Sam is not the owner. The `open=denied` row applies. The gateway returns 403 but **still records the attempt** in the outbox and the `interactions` table — denied interactions are auditable.

```bash
curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000002"}' | python3 -m json.tool
```

Expected:
```json
{
  "status": "denied",
  "reason": "open deny",
  "agent_name": "tell-me-a-secret"
}
```

The audit trail:
```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT status FROM interactions
  WHERE caller_partner = '00000000-0000-0000-0000-000000000003'
    AND agent_id = '10000000-0000-0000-0000-000000000002'
  ORDER BY recorded_at DESC LIMIT 1;"
```

Expected: `denied:open deny`

## 2E — Probe the registry directly

The gateway asks the registry on every interaction. You can ask for the same decision with your own token. These steps use Kai's own copies of the two agents, so look up their ids first:

```bash
kai_agent_id() {
  curl -s -H "Authorization: Bearer $KAI_TOKEN" \
    "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0" \
    | python3 -c "import json,sys; print(next(a['agent_id'] for a in json.load(sys.stdin)['agents'] if a['name']=='$1'))"
}
KAI_JOKE_ID=$(kai_agent_id tell-me-a-joke)
KAI_SECRET_ID=$(kai_agent_id tell-me-a-secret)
```

### T2.12–T2.17: Each path inspected at the registry

```bash
# Kai → secret (owner)
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/agents/$KAI_SECRET_ID/access" \
  | python3 -m json.tool
```

Expected:
```json
{
  "agent": {…},
  "access": { "allowed": true, "level": "owner", "reason": "owner" }
}
```

```bash
# Sam → secret (denied)
curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "http://localhost:7101/v1/agents/$KAI_SECRET_ID/access" \
  | python3 -c "import json,sys; d=json.load(sys.stdin); print(d['access'])"
```

Expected: `{'allowed': False, 'level': 'denied', 'reason': 'open deny'}`

```bash
# Sam → joke (open full)
curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "http://localhost:7101/v1/agents/$KAI_JOKE_ID/access" \
  | python3 -c "import json,sys; d=json.load(sys.stdin); print(d['access'])"
```

Expected: `{'allowed': True, 'level': 'full', 'reason': 'open full'}`

## 2F — Visibility surfaces (C2)

Wave 1 C2 adds four endpoints that let you inspect and demonstrate the ACL model without changing it. These complement the `/access` decision endpoint with audit and what-if querying.

These examples are Kai looking at his own agents: each one sends Kai's token and uses the ids from 2E.

### T2.18: Effective ACL — who can call this agent, and why

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/agents/$KAI_JOKE_ID/acls/effective" | python3 -m json.tool
```

Expected: every Partner appears with their effective `level` and the `reason` (`open full`, `owner`, etc.) that produced their decision. T2.18 asserts Sam's `level == "full"`.

### T2.19–T2.20: Effective ACL on the restricted agent

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/agents/$KAI_SECRET_ID/acls/effective" | python3 -m json.tool
```

Expected: Sam's `level == "denied"` (T2.19), Kai's `reason == "owner"` (T2.20) — the owner override fires because Kai is the agent's owner and there's no `partner:` row for him.

### T2.21: Preview a proposed change

```bash
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"denied"}]}' \
  "http://localhost:7101/v1/agents/$KAI_JOKE_ID/acls/preview" | python3 -m json.tool
```

Expected: a `diff` array. Sam has `changed: true` because the proposed change would flip him from `full` to `denied`. **No data is modified** — this is a what-if query.

### T2.22–T2.23: Explained access decision

```bash
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"caller_username":"sam"}' \
  "http://localhost:7101/v1/agents/$KAI_JOKE_ID/access/test" | python3 -m json.tool
```

Expected: `allowed: true`, plus a `path` array walking the resolution rules — partner-specific (not matched) → owner override (not matched) → open ACL (matched, `level: full`). The decision-path makes the security model **explainable**, not just observed.

Tutorial 12 walks through the full "edit ACL → next call reflects it without restart" round-trip with these surfaces.

## 2G — Who reads an agent's prompt and runtime address

`system_prompt` and `runtime_url` go to members who can edit the agent. The by-id reads give everyone else neither key, and the list gives them to nobody. A published agent's [bundle](./ynh-export.md) follows the same rule for `system_prompt`. Every view carries `hosted`, which says whether the agent runs on its owner's runtime.

This helper prints which of the two keys a response carries. It uses the ids from 2E:

```bash
read_fields() {   # read_fields <token> <path>
  curl -s -H "Authorization: Bearer $1" "http://localhost:7101$2" \
    | python3 -c "import json,sys; d=json.load(sys.stdin); a=d.get('agent',d); print([k for k in ('system_prompt','runtime_url') if k in a])"
}
```

### T2.24: The owner reads both fields

```bash
read_fields "$KAI_TOKEN" "/v1/agents/$KAI_SECRET_ID"
read_fields "$KAI_TOKEN" "/v1/agents/$KAI_SECRET_ID/access"
```

Expected, for each: `['system_prompt', 'runtime_url']`

### T2.25: A refused Partner reads neither

```bash
read_fields "$SAM_TOKEN" "/v1/agents/$KAI_SECRET_ID"
read_fields "$SAM_TOKEN" "/v1/agents/$KAI_SECRET_ID/access"
```

Expected, for each: `[]`

### T2.26: A Partner who may ask, but not edit, reads neither

```bash
read_fields "$SAM_TOKEN" "/v1/agents/$KAI_JOKE_ID"
read_fields "$SAM_TOKEN" "/v1/agents/$KAI_JOKE_ID/access"
```

Expected, for each: `[]`

The bundle of a published agent keeps the prompt in the same way. Publish one as Kai, then read it as each of them:

```bash
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "http://localhost:7101/v1/agents/$KAI_JOKE_ID/publish"
for TOKEN in "$KAI_TOKEN" "$SAM_TOKEN"; do
  curl -s -H "Authorization: Bearer $TOKEN" "http://localhost:7101/v1/agents/$KAI_JOKE_ID/bundle" \
    | python3 -c "import json,sys; print('system_prompt' in json.load(sys.stdin)['collective_agent']['behaviour'])"
done
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "http://localhost:7101/v1/agents/$KAI_JOKE_ID/unpublish"
```

Expected from the loop: `True` for Kai, `False` for Sam.

### T2.27: The list carries neither, even for the owner

```bash
for TOKEN in "$KAI_TOKEN" "$SAM_TOKEN"; do
  curl -s -H "Authorization: Bearer $TOKEN" "http://localhost:7101/v1/agents?limit=200" \
    | python3 -c "import json,sys; d=json.load(sys.stdin); print(len(d)>0 and all('system_prompt' not in a and 'runtime_url' not in a and 'hosted' in a for a in d))"
done
```

Expected: `True`, twice.

### T2.28: The internal read refuses a member

```bash
curl -s -o /dev/null -w "%{http_code}\n" \
  "http://localhost:7101/v1/internal/agents/$KAI_SECRET_ID/access"
curl -s -o /dev/null -w "%{http_code}\n" -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/internal/agents/$KAI_SECRET_ID/access"
```

Expected: `401`, twice: no token, and a member's token.

## What you learned

- The JWT gate is enforced twice — concierge first (so authenticated clients fail fast and you don't get noisy gateway logs), gateway second (so an attacker can't bypass)
- Denied interactions are recorded for audit, with the deny reason in the `status` column
- The registry is the single place that resolves ACLs: the gateway reads it on the internal route, a member on `/access`
- Being allowed to ask an agent does not give you its prompt or runtime address
- Three distinct resolution paths each get exercised by the seed data — no redundant rules

## Next

[Tutorial 3: Observability](./observability.md) — what flows through the event stream and how to query it.
