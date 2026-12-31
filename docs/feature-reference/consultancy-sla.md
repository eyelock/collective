# Tutorial 34: Consultancy SLA Enforcement

[Tutorial 30](./consultancy-level.md) shipped consultancy with an `sla_note` that was *displayed, not enforced*. This chapter turns it into an **enforced per-turn response clock** with breach detection (ADR-0052).

The model is a chess clock. Once an engagement is `accepted`, the clock always runs on **whoever owes the next turn** — the party who *isn't* the author of the last activity, measured from it. The very first turn is owed by the **provider**, clocked from acceptance. If the owing party doesn't respond within the agreed window, the notifier's sweep records a **breach** and notifies **both** parties. It's non-terminal: a late reply recovers the clock (it flips to the other party), who can then breach in turn.

The automated twin is [`tests/e2e/34-consultancy-sla.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/34-consultancy-sla.sh).

> The window is **opt-in**: an engagement proposed without `sla_response_window` behaves exactly as Tutorial 30 (nothing breaches). Enforcement is still advisory in spirit — a breach informs; it doesn't change the engagement or the compensation.

Propose a consultancy form with provider agent, client, topic, scope and compensation.

![Propose a consultancy form with provider agent, client, topic, scope and compensation](images/consultancy-sla-start-cons.png)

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

KAI_ID="00000000-0000-0000-0000-000000000001"   # provider
SAM_ID="00000000-0000-0000-0000-000000000003"   # client
# Kai's own copy of tell-me-a-joke (the collective owns the seeded template)
JOKE_ID=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0" \
  | python3 -c "import json,sys; print(next(a['agent_id'] for a in json.load(sys.stdin)['agents'] if a['name']=='tell-me-a-joke'))")
```

> The notifier sweeps on an interval (default 60s; CI/dev set `EXPIRY_TICK_INTERVAL=2s`). With a real 48-hour window you'd never watch a breach live — the short window + tick below are for the demo/E2E.

## T34.1–T34.3: Propose with an enforced window, then accept

The provider adds `sla_response_window` (a duration string) to the proposal:

```bash
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{
        \"client_partner\":\"$SAM_ID\",
        \"topic\":\"Fast-turnaround advisory\",
        \"scope\":\"replies within one business day\",
        \"sla_response_window\":\"4s\"}}" \
  http://localhost:7100/v1/interactions)
EID=$(echo "$RESP" | python3 -c "import json,sys; print(json.load(sys.stdin)['engagement_id'])")

# Sam accepts — now Kai (the provider) owes the first turn, clocked from acceptance.
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7100/v1/consultancies/$EID/accept" | python3 -m json.tool
```

Expected: the engagement is `accepted` and stores a non-null `sla_response_window`.

## T34.4–T34.7: The first breach + both notifications

Kai doesn't reply within the window. On the next sweep the notifier records a breach and notifies both parties.

```bash
sleep 7
docker compose exec -T postgres psql -U collective -d collective -c "
SELECT owing_partner, waiting_partner, due_at
FROM consultancy_sla_breaches WHERE engagement_id = '$EID';"

# Both parties were notified (subject_id is the breach id, not the engagement id):
curl -s -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7100/v1/notifications | python3 -m json.tool  # consultancy_sla_breached
curl -s -H "Authorization: Bearer $KAI_TOKEN" http://localhost:7100/v1/notifications | python3 -m json.tool  # consultancy_sla_overdue
```

Expected — one breach row with **`owing_partner` = Kai** (he owed the first turn) and `waiting_partner` = Sam. Sam gets a `consultancy_sla_breached` accountability notification; Kai gets a `consultancy_sla_overdue` nudge.

## T34.8: One breach per overdue period (idempotent)

The sweep runs every couple of seconds, but `due_at` (= `last_activity_at + window`) is fixed while nobody acts, and the breach row is `UNIQUE (engagement_id, due_at)`. So repeated sweeps over the same overdue period add nothing — you won't get nagged once per tick.

## T34.9–T34.10: Recover, then the clock flips

Kai finally replies. That advances `last_activity_at` → a fresh clock, now owed by **Sam**. If Sam goes quiet, the next breach has Sam as the owing party.

```bash
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"engagement_id\":\"$EID\",\"text\":\"sorry for the delay — here's my advice\"}}" \
  http://localhost:7100/v1/interactions

sleep 7
docker compose exec -T postgres psql -U collective -d collective -c "
SELECT owing_partner FROM consultancy_sla_breaches WHERE engagement_id = '$EID' ORDER BY detected_at DESC LIMIT 1;"
```

Expected — a second breach, this time with **`owing_partner` = Sam**.

## T34.11–T34.12: Breach history + stopping the clock

`GET /v1/consultancies/{id}` now carries a `breaches` array (also rendered on the web detail page). Resolving the engagement takes it out of `accepted`, so the sweep ignores it and no further breaches accrue.

```bash
curl -s -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7100/v1/consultancies/$EID" | python3 -c "import json,sys; print(len(json.load(sys.stdin)['breaches']), 'breaches')"
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7100/v1/consultancies/$EID/resolve" > /dev/null
```

## Via the CLI

```bash
collective consultancy propose -agent "$JOKE_ID" \
  -client 00000000-0000-0000-0000-000000000003 \
  -topic "Fast-turnaround advisory" -scope "replies within one business day" \
  -sla-window 48h
```

The web propose form gains an **SLA response window** field, and the engagement detail page shows the window plus any breach history.

## What you've now seen end-to-end

- An **opt-in, enforced per-turn response clock** on consultancy engagements — the provider owes the first turn from acceptance, then it alternates
- Breaches are **recorded events** (`consultancy_sla_breaches`), one per overdue period, idempotent, surfaced via the detail endpoint
- **Both parties** are notified — the owing party nudged, the waiting party informed
- **Recover-then-rebreach**: a late turn flips the clock rather than ending the engagement; resolving stops it
- The notifier detects breaches on its existing expiry sweep (now `EXPIRY_TICK_INTERVAL`-configurable)

## What's NOT here yet

- Teeth beyond notification — auto-escalation or compensation adjustment on breach (still advisory)
- Business-hours / calendar-aware windows (wall-clock only)
- Deep-linking the breach notification straight to the engagement (its `subject_id` is the breach id; the preview carries the topic)
