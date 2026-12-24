# Tutorial 21: Demand signals — gap awareness (PRD FR24/FR25)

The Concierge doesn't just discover what exists — it notices what's **missing**. When a Partner asks for something the collective can't serve, that's a *demand signal*: raw evidence of a capability gap. Collect enough of them and a pattern emerges ("three requests for legal advice this month, zero agents covering it") — the seed of a gap report (FR24) and an agent suggestion (FR25).

This tutorial covers the **substrate**: how an unmatched request becomes a durable row in the event stream. The reports and suggestions that read those rows come in later tutorials.

The automated twin is [`tests/e2e/21-demand-signals.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/21-demand-signals.sh).

Discover search with no matches and the Opportunities to fill section.

![Discover search with no matches and the Opportunities to fill section](images/demand-signals-discover-gaps.png)

## The problem this solves

Before this, an unmatched request left **no trace**:

- `GET /v1/concierge/discover` is a pure read-through over the registry — it emitted nothing.
- The gateway only emits **agent-scoped** events (`interaction.executed` / `interaction.denied`) — both name an agent.

So "someone asked, and nothing matched" was invisible. Gap awareness needs that signal first ([ADR-0034](../architecture/adr/0034-demand-signals-for-concierge-gap-awareness.md)).

## How a gap becomes a signal

```
Concierge sees no match ──POST /v1/demand/signals──▶ gateway
                                                      │ emits demand.unmatched
                                                      ▼
                                                  outbox_events
                                                      │ logger drains (500ms)
                                                      ▼
                                                  demand_signals
```

The Concierge holds **no database connection** by design — it's the client surface, not a data owner. So it reports the signal to the gateway, which emits it through the same outbox path every interaction uses. The Concierge never blocks on this: if the signal fails, your discovery/probe still returns normally.

Two flavours of no-match:

- **`probe-all-declined`** — the strong signal. A `/v1/concierge/probe` slate where no candidate says `can_handle: true` (a denied probe counts as a decline).
- **`discover-empty`** — the weak signal. A `/v1/concierge/discover` text search that matched zero agents. A keyword miss isn't always a true gap, so reports weight it lower.

A search made from the Concierge chat that matches nothing is not recorded: the chat passes `record_demand=false`, because other members can read the report.

## Setup

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
```

## T21.1–T21.3: A discovery that matches nothing

[Sam](./README.md#personas) searches for something no seeded agent covers:

```bash
curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "http://localhost:7200/v1/concierge/discover?q=quantum%20cryptography%20tax%20litigation" \
  | python3 -m json.tool
```

The `results` array comes back empty. A moment later (the logger drains every 500ms — give it ~2s), a row appears in `demand_signals`:

```bash
sleep 2
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT signal_type, candidate_count, query_text
  FROM demand_signals
  WHERE caller_partner = '00000000-0000-0000-0000-000000000003'
  ORDER BY occurred_at DESC LIMIT 1;"
```

Expected:

```
   signal_type   | candidate_count |            query_text
-----------------+-----------------+-----------------------------------
 discover-empty  |               0 | quantum cryptography tax litigation
```

The **query text is captured** so a gap report can cluster similar unmatched requests — but obvious PII is masked at the gateway before storage (`redactQueryText`): emails and long digit runs (phone/card-shaped) become `[redacted-email]` / `[redacted-number]`, and the text is length-capped. So a search like `email me at jane@x.com about welding` lands as `email me at [redacted-email] about welding`. (Known limitation: this is pattern masking, not classifier-grade redaction of free-text PII — see ADR-0034.)

## T21.4–T21.5: A probe where everyone declines

Probe a single agent that can't help. `tell-me-a-secret` is ACL-denied to Sam *and* declines non-secret topics — so every candidate declines, the strong signal:

```bash
curl -s -X POST http://localhost:7200/v1/concierge/probe \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"query":"schedule my dentist appointment","agent_ids":["10000000-0000-0000-0000-000000000002"]}' \
  | python3 -m json.tool
```

No candidate reports `can_handle: true`. That emits a `probe-all-declined` signal:

```bash
sleep 2
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT signal_type, candidate_count FROM demand_signals
  WHERE signal_type = 'probe-all-declined'
    AND caller_partner = '00000000-0000-0000-0000-000000000003'
  ORDER BY occurred_at DESC LIMIT 1;"
```

Expected: `probe-all-declined | 1` — one candidate was probed, and it declined.

## T21.6–T21.7: A match emits nothing

The signal only fires on a genuine miss. Discover something that *does* exist:

```bash
curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "http://localhost:7200/v1/concierge/discover?q=joke" | python3 -m json.tool
```

`tell-me-a-joke` matches, so **no** demand signal is recorded. No false positives — a gap report built on this data isn't polluted by satisfied requests.

## T21.8: Blank queries aren't demand

An empty discovery query (`?q=`) is a no-op, not a gap — it emits nothing.

## What you learned

- A capability gap is now a **first-class event** (`demand.unmatched` → `demand_signals`), not something lost in the gaps between agent-scoped events.
- The Concierge stays **Postgres-free**: it reports gaps to the gateway, which owns the write through the outbox — same write-ahead path as interactions.
- Two signal strengths: `probe-all-declined` (no agent can handle it) vs `discover-empty` (no agent name/description matched). Reports treat them differently.
- Identity is taken from the verified token, never the request body — a Partner can only log demand under their own identity, in their own collective.
- Signals are **collective-wide** — there's no operator role yet, so gap data is a collective-level artefact.

## What this builds toward

This is the substrate. The rest of the arc reads these rows:

- **FR24 gap reports** — [Tutorial 23](./gap-reports.md).
- **FR25 suggestions + agent recommendations** — Tutorials [24](./agent-suggestions.md) and [26](./agent-recommendations.md).
- **Retention** — aged signals are swept ([Tutorial 25](./demand-retention.md)).

Known limitations (ADR-0034): there is no **classifier-grade redaction** of free-text PII (only at-write masking of emails/long digit runs) and no **semantic clustering** of near-synonym patterns.

## Next

[Tutorial 23 — Capability gap reports](./gap-reports.md), reading the rows this tutorial produces.
