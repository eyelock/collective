# Tutorial 37 — Data-processing consent (FR75, ADR-0056)

Partners can view what data the platform holds about them and manage their processing preferences. This is a Phase 4 Track C compliance requirement (EU AI Act / GDPR).

---

## What this tutorial covers

- Fetching a partner's full consent status via the registry API
- Reading the data-held inventory (interaction count, profile, usage aggregates)
- Understanding the three processing bases (service_delivery mandatory; analytics + training opt-out-able)
- Updating preferences via the API
- Verifying preferences are persisted correctly
- **Enforcement:** how an analytics opt-out suppresses a partner's agents from the analytics surface while billing keeps counting them
- The web `/consent` page

**ADR:** [ADR-0056](../architecture/adr/0056-consent-management.md)
**E2E twin:** `tests/e2e/37-consent-management.sh`

---

## Prerequisites

Stack running (`make dev`). Keycloak seeded with `kai`, `noor`, `sam` (password `dev`).

---

## T35.1 — Fetch initial consent status

Sam has no stored preferences yet. Her initial status should show defaults (all opted in) and her interaction data inventory.

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | jq -r .access_token)

curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  http://localhost:7101/v1/me/consent
```

**Expected:** HTTP 200. Response includes:

```json
{
  "partner_id": "00000000-0000-0000-0000-000000000003",
  "username": "sam",
  "data_held": {
    "interaction_count": <N>,
    "has_profile": false,
    "has_usage_aggregates": false
  },
  "processing_bases": [
    {"basis": "service_delivery", "mandatory": true,  "granted": true},
    {"basis": "analytics",        "mandatory": false, "granted": true},
    {"basis": "training",         "mandatory": false, "granted": true}
  ]
}
```

`last_updated` is absent if no preferences have been explicitly set.

---

## T35.2 — Caller-scoped: another partner cannot address Sam's consent

The consent surface lives under `/v1/me` — there is no path that names another
Partner's record, so cross-partner reads aren't denied, they're inexpressible.
Kai calling the same endpoint gets **Kai's own** record:

```bash
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | jq -r .access_token)

curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  http://localhost:7101/v1/me/consent | python3 -c "import sys,json; print(json.load(sys.stdin)['username'])"
```

**Expected:** `kai`

---

## T35.3 — Withdraw training consent

```bash
curl -s -X PUT -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences": [{"basis": "training", "granted": false}]}' \
  http://localhost:7101/v1/me/consent
```

**Expected:** `{"status":"ok"}`

---

## T35.4 — Preference is persisted

```bash
curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  http://localhost:7101/v1/me/consent \
  | jq '.processing_bases[] | select(.basis == "training") | .granted'
```

**Expected:** `false`

---

## T35.5 — Restore consent

```bash
curl -s -X PUT -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences": [{"basis": "training", "granted": true}]}' \
  http://localhost:7101/v1/me/consent
```

**Expected:** `{"status":"ok"}`

---

## T35.6 — Cannot opt out of service_delivery (rejected at the API level)

```bash
curl -s -o /dev/null -w "%{http_code}" \
  -X PUT -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences": [{"basis": "service_delivery", "granted": false}]}' \
  http://localhost:7101/v1/me/consent
```

**Expected:** `400`

---

## Enforcement — an analytics opt-out is respected downstream

Recording a preference is only half of FR75; the platform must also *act* on it. The first downstream consumer is the meter's per-agent analytics surface (FR73, `GET /v1/analytics/agents`). When a partner withdraws the `analytics` basis, the agents they own drop out of that surface, for every reader. (The surface itself shows an owner their own agents and collective-owned agents, and an admin every agent.)

The honest scope here: `analytics` is the only opt-out-able basis with a live consumer today (there is no training pipeline yet). And the opt-out touches **only** the analytics read — it must never affect billing, because cost attribution runs under the mandatory `service_delivery` basis. So the meter keeps projecting every interaction into `usage_aggregates`; only the analytics query filters out agents whose owner has opted out.

This walkthrough uses Kai's own copy of the joke agent, which you find by name. The seeded `tell-me-a-joke` template belongs to the collective, so Kai's opt-out does not remove it. These commands find Kai's copy, let Sam call it, and make one call. The `sleep` gives the meter time to project the interaction:

```bash
JOKE_ID=$(curl -s "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  | jq -r '.agents[] | select(.name == "tell-me-a-joke") | .agent_id')
curl -s -X PUT "http://localhost:7101/v1/agents/$JOKE_ID/acls" -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" -d '{"acls":[{"subject":"open","level":"full"}]}'
curl -s -X POST http://localhost:7100/v1/interactions -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"text\":\"tell me a joke\"}}"
sleep 5
```

The agent now appears in the analytics rollup:

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  http://localhost:7300/v1/analytics/agents \
  | jq --arg id "$JOKE_ID" '.agents[] | select(.agent_id == $id) | .agent_name'
```

**Expected:** `"tell-me-a-joke"`

Note the number of interactions that the billing surface counts for the agent:

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7300/v1/usage?group_by=agent" \
  | jq --arg id "$JOKE_ID" '[.results[] | select(.agent_id == $id) | .interaction_count] | add'
```

**Expected:** a non-zero integer.

Kai withdraws analytics consent:

```bash
curl -s -X PUT -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences": [{"basis": "analytics", "granted": false}]}' \
  http://localhost:7101/v1/me/consent
```

**Expected:** `{"status":"ok"}`

Now the same analytics read no longer lists the agent:

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  http://localhost:7300/v1/analytics/agents \
  | jq --arg id "$JOKE_ID" '[.agents[] | select(.agent_id == $id)] | length'
```

**Expected:** `0`

But the billing/cost surface — which runs under `service_delivery`, not `analytics` — still accounts for every interaction. The count is unchanged by the opt-out:

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7300/v1/usage?group_by=agent" \
  | jq --arg id "$JOKE_ID" '[.results[] | select(.agent_id == $id) | .interaction_count] | add'
```

**Expected:** the same count as before the opt-out.

Restore `analytics` consent. The next analytics read includes the agent again, because opted in is the default:

```bash
curl -s -X PUT -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences": [{"basis": "analytics", "granted": true}]}' \
  http://localhost:7101/v1/me/consent
```

**Expected:** `{"status":"ok"}`

> **Why owner, not caller?** A per-agent analytics row answers "how are *my* agents performing", so the data subject for that row is the agent's owner. The opt-out keys on the agent's owner (`agents.owner_partner`). The raw aggregate rows are never deleted or skipped — suppression happens at read time, so a later restore is lossless and billing is untouched.

---

## Web UI

Data and consent page with data held, processing basis and preferences.

![Data and consent page with data held, processing basis and preferences](images/consent-management-consent.png)

Data and Privacy tab: consent preferences, history deletion and data export.

![Data and Privacy tab: consent preferences, history deletion and data export](images/consent-management-datatab.png)

Log in at `http://localhost:7500` as `sam` / `dev`. Navigate to **Data & consent** (or visit `/consent` directly).

The page shows:
- **Data held** — interaction count, earliest interaction timestamp, whether you have a profile and usage aggregates.
- **service_delivery** — read-only expandable panel explaining why this cannot be opted out.
- **Your preferences** — checkboxes for `analytics` and `training`. Submit the form to save.

Changes take effect immediately on the next API call that would honour the preference.

---

## Compliance note

Recording the preference is the compliance-critical action FR75 specifies, and it lands first. The `analytics` basis is now also **enforced**: a withdrawal suppresses the partner's agents from the analytics surface (see *Enforcement* above) without disturbing billing, which runs under the mandatory `service_delivery` basis. The `training` flag is still recorded-only — there is no training pipeline to enforce it against yet; when one is built it must read these flags before ingesting a partner's interactions.

---

## Partner preferences store (ADR-0080)

The same self-only + allowlist machinery that backs consent also backs a small
**partner-level preferences store** — per-Partner UI/session state that should
follow you across devices and sessions, not live in a per-browser cookie.

Two endpoints, modelled exactly on the consent ones:

```
GET /v1/me/preferences   → {"preferences": { … }}
PUT /v1/me/preferences   ← {"preferences": { <key>: <value>, … }}
```

Both are **caller-scoped** under `/v1/me` — another Partner's preferences are
unaddressable by construction. Keys are checked against a **registered allowlist** — an unknown key, or
a known key with the wrong value shape, is a `400`. Adding a new preference is a
one-line registry change; no migration.

The three rung-1 keys:

| Key | Value | What it remembers |
|---|---|---|
| `onboarding.dismissed` | `true` / `false` | Whether you've dismissed the dashboard welcome card |
| `stream.filters` | `{show, medium, depth}` | Your default dashboard stream view |
| `drawer.state` | `{open, size}` | Whether the Concierge drawer is open |

Try it as `sam`:

```bash
REGISTRY_URL=http://localhost:7101

# Empty by default
curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/me/preferences"
# → {"preferences":{}}

# Upsert one or more keys
curl -s -X PUT -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"preferences":{"onboarding.dismissed":true,"stream.filters":{"show":"waiting"}}}' \
  "$REGISTRY_URL/v1/me/preferences"
# → {"status":"ok"}

# An unknown key is rejected
curl -s -X PUT -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"preferences":{"theme.dark":true}}' \
  "$REGISTRY_URL/v1/me/preferences"
# → 400 {"reason":"unknown preference key: theme.dark","status":"error"}
```

### The welcome card, now cross-device

The dashboard's **Get set up** card used to remember its dismissal in a
per-browser cookie — dismiss it on your laptop and it came back on your phone.
It now writes `onboarding.dismissed` to the preferences store, so the decision
follows you everywhere. The **Show it again** control on your profile page
(*Data & consent* tab area) flips it back. A one-time migration honours the old
cookie on your next visit, then retires it.
