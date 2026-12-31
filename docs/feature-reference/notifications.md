# Tutorial 8: Notifications (PRD FR30, question-lifecycle subset)

The notifier projects from the interactions log into a `notifications` table so each Partner has a tidy "what changed" feed without polling for new questions or answered ones by hand. Phase 1 covers two notification types — `question_received` and `question_answered`. The fuller FR30 (notify on every assistant interaction) layers on the same pattern later.

The automated twin is [`tests/e2e/08-notifications.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/08-notifications.sh).

## Setup

```bash
acq() { curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
    -H "Content-Type: application/x-www-form-urlencoded" \
    -d "grant_type=password&client_id=collective-platform&username=$1&password=dev" \
    | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])"; }
SAM_TOKEN=$(acq sam); KAI_TOKEN=$(acq kai); NOOR_TOKEN=$(acq noor)
# Kai's own copy of tell-me-a-joke (the collective owns the seeded template)
JOKE_ID=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0" \
  | python3 -c "import json,sys; print(next(a['agent_id'] for a in json.load(sys.stdin)['agents'] if a['name']=='tell-me-a-joke'))")
```

## Architecture

Notifications list with unseen entries and links to each item.

![Notifications list with unseen entries and links to each item](images/notifications-notif-top.png)

A new service, [`services/notifier`](https://github.com/eyelock/collective/tree/main/services/notifier/), polls `interactions` (the same projection source the meter uses) and writes notifications. It is the second projection consumer of the interaction log — meter remains the first; logger writes to interactions from the outbox.

```
outbox_events
   │
   ▼
logger ──▶ interactions ────────────────▶ meter      ──▶ usage_aggregates
                          ────────────▶ notifier   ──▶ notifications
                                                       (recipient_kind, recipient_id,
                                                        type, subject_id,
                                                        preview, …)
```

`subject_id` is the question_id or review_thread_id depending on the notification type — one column, two engagement levels, same idempotency invariant. (Renamed from `question_id` in Wave 1 C3 so reviews can share the same table.)

Idempotency: the table has `UNIQUE (recipient_kind, recipient_id, notification_type, subject_id)` and inserts use `ON CONFLICT DO NOTHING`. Re-running the notifier from scratch is safe.

Read + mark-seen endpoints live on the **gateway** (since the gateway already has the authenticated DB connection and the rest of the read surface). Concierge proxies. The notifier itself is a write-only daemon plus `/health`.

## T8.1: Notifier health

```bash
curl -s http://localhost:7400/health
```

Expected:
```json
{"service":"notifier","status":"ok"}
```

## T8.2–T8.7: A question produces a `question_received` for the target

```bash
ASK=$(curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"'"$JOKE_ID"'","engagement_level":"question","payload":{"question":"Quick favour?"}}')
QID=$(echo "$ASK" | python3 -c "import json,sys; print(json.load(sys.stdin)['question_id'])")
sleep 2  # let the notifier poll
curl -s -H "Authorization: Bearer $KAI_TOKEN" http://localhost:7200/v1/notifications | python3 -m json.tool
```

Expected — [Kai](./README.md#personas)'s most-recent unseen entry:

```json
{
  "id": "<UUID>",
  "recipient_partner": "00000000-…0001",
  "notification_type": "question_received",
  "subject_id": "<QID>",
  "preview": "Quick favour?",
  "created_at": "..."
}
```

The notifier is keyed by `(recipient, type, subject_id)` so the asker ([Sam](./README.md#personas)) does NOT get a `question_received` for her own submission. T8.7 confirms.

## T8.8–T8.11: The answer produces a `question_answered` for the asker

```bash
curl -s -X POST "http://localhost:7200/v1/questions/$QID/answers" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"answer":"On it."}'
sleep 2
curl -s -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7200/v1/notifications | python3 -m json.tool
```

Expected: Sam's newest unseen entry is `question_answered` with the same `subject_id`.

## T8.12–T8.14: Marking a single notification seen

Three cases: the recipient marks her own (200), marking the same one again (404, already seen), and [Noor](./README.md#personas) — a different partner — trying to mark someone else's notification (404, silent denial).

```bash
# Sam marks the most recent one seen → 200
NID=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7200/v1/notifications \
  | python3 -c "import json,sys; print(json.load(sys.stdin)[0]['id'])")
curl -s -X POST "http://localhost:7200/v1/notifications/$NID/seen" \
  -H "Authorization: Bearer $SAM_TOKEN"
# → {"status":"ok","id":"..."}

# Marking the same one twice → 404 (already seen)
curl -s -o /dev/null -w "%{http_code}\n" -X POST "http://localhost:7200/v1/notifications/$NID/seen" \
  -H "Authorization: Bearer $SAM_TOKEN"
# → 404

# Noor (someone else) marking Sam's notification → 404 (silent denial)
curl -s -o /dev/null -w "%{http_code}\n" -X POST "http://localhost:7200/v1/notifications/$NID/seen" \
  -H "Authorization: Bearer $NOOR_TOKEN"
# → 404
```

Two flavours of 404 here — "you've already done that" and "this isn't yours". Both look identical from the outside (NFR10 silent-denial principle).

## T8.15–T8.17: Bulk mark-seen

```bash
# Mark every unseen at once
curl -s -X PUT http://localhost:7200/v1/notifications/seen \
  -H "Authorization: Bearer $SAM_TOKEN" | python3 -m json.tool
# → {"status":"ok","marked_seen":<N>}

# Default listing is now empty
curl -s -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7200/v1/notifications

# History still accessible
curl -s -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7200/v1/notifications?include_seen=true"
```

## T8.18: Idempotency

The `(recipient_kind, recipient_id, notification_type, subject_id)` unique index means re-running the notifier — or replaying interactions — cannot duplicate. T8.18 verifies by submitting a new question and asserting exactly 1 `question_received` row for the recipient.

## The same flow via CLI and MCP

CLI:

> Build it once: `make build-cli && export PATH="$(pwd)/bin:$PATH"`. Commands below operate on the persona whose token is cached at `~/.collective/token` — run `collective login -user <name> -password dev` first.

```bash
collective notifications              # unseen only
collective notifications -include-seen
collective mark-seen <notification_id>
collective mark-seen -all
```

MCP adapter — two new tools (advertised in `tools/list`):

| Tool | Args | Purpose |
|---|---|---|
| `notifications` | `include_seen?: bool` | List notifications |
| `mark_seen` | `notification_id?: string` | Mark one (or all, when omitted) |

A pseudo-session through Claude Code stdio:

```
agent: I'll see if any of my Partners need me.
       [tool_use: notifications]
agent: There are 2 question_received notifications and 1 question_answered for me. Let me read each.
       [tool_use: read_question { question_id: ... }]
agent: I'll answer the first one.
       [tool_use: answer { question_id: ..., answer: "..." }]
agent: And mark these as seen so they don't show up again.
       [tool_use: mark_seen]
```

## What you learned

- Notifications are a *projection* from interactions, not a transactional write. The notifier follows the same shape as the meter — same checkpoint mechanism, same recovery story.
- The unique index makes the notifier idempotent end-to-end. Restarting from scratch can't double-emit.
- Silent denial on mark-seen (404 not 403) holds the NFR10 line — neither "not yours" nor "already seen" leaks information about who else's notifications exist.
- Phase 1 has no push channel; clients poll `/v1/notifications`. An MCP-aware client (TermQ, Claude Code stdio) can wrap this in a sensor that fires when the unseen count changes.

## What's NOT here yet

- **Push delivery** — email, MCP server-sent notifications during sessions, TermQ card alerts. The polling shape today is the foundation; push channels are independent adapters.
- **`interaction_handled` notifications** — the bigger FR30 surface ("Partners can receive notifications when their agents handle requests"). The pattern is identical — `deriveNotifications` learns one more case — but it's noisier and deserves its own opt-in.
- **Per-Partner mute / filter rules** (e.g., "don't tell me about every Marcus probe"). Schema can grow a `notifier_preferences` table when needed.

## Engagement-spectrum + notification status

| Engagement level | Implemented | Notifications |
|---|---|---|
| probe | Tutorial 6 | none |
| assistant | Tutorial 1 | (FR30 deferred) |
| question | Tutorial 7 | **this tutorial** (received + answered) |
| consultancy | post-MVP | (when it lands) |
