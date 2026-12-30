<!-- audience: contributor -->
# Event Stream Reference

Outbox events carried from producers (gateway + registry) through the logger (drainer) into projection tables, where the meter and notifier independently project.

For the durable schema of `outbox_events` and `interactions`, see [`schema.md`](../architecture/schema.md). This document describes the **payload contract** — the shape of `outbox_events.payload` per `event_type` — and the consumer vocabulary derived from it.

## Universal payload envelope (interaction events)

Every `interaction.*` event carries this base shape:

```json
{
  "outbox_id":        "<uuid>",            // matches outbox_events.id
  "collective_id":    "<uuid>",
  "caller_partner":   "<uuid>",            // who triggered the event
  "agent_id":         "<uuid>",
  "agent_name":       "tell-me-a-joke",
  "owner_partner":    "<uuid>",            // the agent's owner_partner snapshot
  "engagement_level": "probe" | "assistant" | "question" | "review" | "consultancy" | "discussion",
  "status":           "<see per-level vocabulary below>",
  "request_payload":  { … },               // what the caller sent
  "response_payload": { … },               // what the platform returned (nullable for denials)
  "occurred_at":      "ISO-8601"           // when the gateway decided
}
```

The logger inserts these fields directly into `interactions`. Downstream consumers (meter, notifier) read `interactions` rather than the raw outbox.

**The routing contract:** projection consumers route on `engagement_level` + `status` + **fields inside `response_payload`** (the handler's result body — `question_id`, `thread_id`, `engagement_id`, `pending_id`, `answered_for`, `client_partner`, `other_party`, …). Anything a consumer needs that isn't a projected `interactions` column **must ride inside `response_payload`** — ad-hoc top-level payload fields are dropped at projection time.

## Producers

| `event_type` | Producer | Trigger | Projected by logger into |
|---|---|---|---|
| `interaction.executed` | gateway | every non-denied interaction (all engagement levels, incl. forum agent runs at `discussion` level) | `interactions` |
| `interaction.denied` | gateway | ACL deny at the gateway | `interactions` |
| `demand.unmatched` | gateway | `POST /v1/demand/signals` (Concierge gap awareness) | `demand_signals` |
| `discussion.message` | gateway | forum message posted (human or agent) | `discussion_message_events` |
| `ticket.created` / `ticket.updated` / `ticket.promoted` / `ticket.closed` / `ticket.comment.added` | gateway | ticket spine writes (ADR-0072) | **not projected** (skipped) |
| `acl.changed` | registry | `PUT /v1/agents/{id}/acls` + cascade revocations | **not projected** (skipped) |
| `associate.removed` | registry | network edge removal (ADR-0077) | **not projected** (skipped) |
| `membership.nominated` / `membership.approved` / `membership.declined` / `membership.invite_accepted` | registry | nomination + invitation lifecycle | **not projected** (skipped) |

The unprojected types are deliberate: they exist as a durable audit trail in `outbox_events` (and as cache/UI invalidation signals where polled directly), but no read-model consumes them yet. The logger marks them processed and moves on — see the consumer contract below.

## Interaction event sub-flavours

The downstream projection is driven primarily by `engagement_level` and `status` — `event_type` is a coarser audit-time category.

### `interaction.executed`

A test of an agent by one of its editors carries `"test": true` (ADR-0177 §4). The logger stores it as `interactions.is_test`, and it never counts as live use. Its `llm.usage` has `source` `eval` and `eval_kind` `agent`.

#### assistant — `status="ok"`

An agent invocation succeeded (local LLM, canned fallback, or Partner runtime).

```json
"response_payload": { "joke": "…" },
"safeguards": {
  "ai_declaration": "…", "guidance_disclaimer": "…",
  "source_attribution": { "agent": "…", "owner_partner": "…", "owner_username": "…" },
  "escalation_path": { "method": "consultancy", "agent_id": "…", "description": "…" }
}
```

For an agent the collective owns, `source_attribution.owner_partner` and `owner_username` are empty, `source_attribution.owner_scope` is `"collective"` (the field is omitted otherwise) and `escalation_path.method` is `"none"`.

`response_payload` is whatever the invocation returned (LLM result wrapped under `agents.response_field`; Partner runtimes add `model`, `tokens`, `cost_usd`, `duration_ms`, `runtime_safeguards`). The `safeguards` block is a peer of `response_payload`, present **only** for `engagement_level=assistant, status=ok` (PRD FR35/36/37). A multi-turn ask carries `conversation_id` inside `request_payload` (ADR-0078).

Approval-gated flows (FR31) put a `pending_id` inside `response_payload`; the status vocabulary there is `pending_approval` → `ok`/`error` (approved + executed), `cancelled` (approved, and the owner left during the run or a gateway restart lost it) or `stopped`.

#### discussion — a run with no reply

A forum agent run that fails or runs out of time is recorded with the run's own status, such as `error` or `timeout`, and one that answers with no text is recorded with status `ok`. No reply is posted. Each model call that finished is metered as `llm.usage`. A mention that runs nothing, because it waits for the owner's approval or is refused, adds no `discussion` record.

#### assistant — `status="cancelled"`

The caller left while the agent was running ([ADR-0195](../architecture/adr/0195-a-cancelled-interaction-is-recorded.md)). The same status records an approved run whose owner left, or that a gateway restart lost (no usage, [ADR-0197](../architecture/adr/0197-an-approval-is-claimed-before-its-run.md)), with `pending_id` in the payload, and, at `discussion` level, a forum agent run whose poster left ([ADR-0196](../architecture/adr/0196-an-approval-or-mention-cut-short-is-recorded.md)).

```json
"response_payload": { "error": "cancelled before the agent answered", "model": "…", "tokens": { "input_tokens": 900, "cache_write_tokens": 0, "cache_read_tokens": 0, "output_tokens": 100, "total_tokens": 1000 }, "calls": [ { "model": "…", "tokens": { "input_tokens": 900, "cache_write_tokens": 0, "cache_read_tokens": 0, "output_tokens": 100, "total_tokens": 1000 }, "tools": ["…"] } ] }
```

`model`, `tokens` and `calls` are present only when a tool loop had finished model calls; otherwise the payload is `error` alone. There is no `safeguards` block.

#### probe — `status="ok"`

```json
"response_payload": { "can_handle": true, "confidence": 0.9, "reason": "…" }
```

#### question — `status="ok"` / `status="answered"`

Submission records a `questions` row in the same transaction (the agent is **not** invoked):

```json
"response_payload": { "question_id": "<uuid>", "message": "question recorded; the partner will be notified" }
```

The answer event (emitted by `POST /v1/questions/{id}/answers`) has `caller_partner` = the answerer; the asker rides in the response payload:

```json
"response_payload": { "question_id": "<uuid>", "answered_for": "<asker-uuid>" }
```

`agent_name` is `""` for answer events — the answer is human-to-human; the original agent is referenced via `agent_id`.

#### review — `status="opened" | "turn" | "resolved"`

`response_payload` carries `thread_id` (+ `turn_id` on turns). Topic/text ride in `request_payload`.

#### consultancy — `status="proposed" | "accepted" | "declined" | "turn" | "resolved"`

`response_payload` carries `engagement_id`, plus `client_partner` + `topic` on proposals and `other_party` on turns/resolutions — the notifier routes entirely on these.

### `interaction.denied`

Emitted when the gateway refused — an ACL deny. Durably recorded so denials are auditable (FR40/FR41).

```json
{
  …envelope…,
  "status":           "denied:open deny",   // status carries the reason
  "response_payload": null                   // no agent invocation happened
}
```

The status prefix is always `denied:`; the suffix is the resolution reason from `decideAccess` (`open deny`, `partner-specific deny`, `no policy match`, …).

### `demand.unmatched`

Emitted when the Concierge observes an unmatched request (FR24/FR25, ADR-0034). Unlike `interaction.*`, it names **no agent**. Projected into `demand_signals`, not `interactions`.

```json
{
  "outbox_id":       "<uuid>",
  "collective_id":   "<uuid>",
  "caller_partner":  "<uuid>",              // from the verified JWT, never the body
  "query_text":      "legal advice on a contract dispute",
  "signal_type":     "probe-all-declined",  // or "discover-empty"
  "candidate_count": 3,
  "occurred_at":     "ISO-8601"
}
```

### `discussion.message`

Emitted on every forum message (ADR-0051). Projected into `discussion_message_events`, from which the notifier fans out per-recipient notifications.

```json
{
  "outbox_id":     "<uuid>",
  "collective_id": "<uuid>",
  "discussion_id": "<uuid>",
  "message_id":    "<uuid>",
  "preview":       "truncated body…",
  "recipients":    [ { "partner_id": "<uuid>", "type": "message" | "mention" } ],
  "occurred_at":   "ISO-8601"
}
```

## Consumer contract

| Consumer | Reads | Behaviour on unknown event_type | Behaviour on malformed payload |
|---|---|---|---|
| **logger** | `outbox_events.payload` | **skips and marks processed** (idempotent — unknown types don't error the loop and don't replay) | dead-letter to logs; row stays unprocessed |
| **meter** | `interactions` | n/a (sees only logger output) | logged + skipped |
| **notifier** | `interactions`, `discussion_message_events`, + its own expiry/SLA clocks | n/a | logged + skipped |

- **Logger** polls every 500ms (`LIMIT 100`, oldest first), validates the envelope (NFR33), inserts, marks processed.
- **Meter** projects `interactions` → `usage_aggregates`, keyed `(collective_id, caller_partner, agent_id, engagement_level, period_day, status)`, batched 500 rows per tick behind a checkpoint.
- **Notifier** polls every 500ms (`NOTIFIER_POLL_INTERVAL`) and derives notifications + channel deliveries (email/Slack/web adapters). It also runs the expiry daemon: review threads expire (default 30d, `REVIEW_EXPIRY`), consultancy proposals expire (default 14d, `CONSULTANCY_PROPOSAL_EXPIRY`), and SLA clocks tick every 60s (`EXPIRY_TICK_INTERVAL`).

## Notifier

The complete `notification_type` vocabulary, with recipient + subject routing. Source: `services/notifier/projection.go::deriveNotifications` (plus `discussions.go`, `expiry.go`).

| `notification_type` | Trigger | Recipient | `subject_id` |
|---|---|---|---|
| `interaction_pending_approval` | any level, `pending_id` present, status `pending_approval` | agent owner | pending_id |
| `interaction_approved` | pending interaction approved (status `ok`/`error`/`cancelled`; the preview says when the run was cancelled) | original caller | pending_id |
| `interaction_stopped` | pending interaction stopped by the owner, or because the owner was deactivated (`reason: owner_deactivated` in the `response_payload`; the preview says which) | original caller | pending_id |
| `ask_answered` | assistant `ok`, unstamped ask (not self-ask, front-door agents suppressed) | agent owner | outbox_id (→ `/collab/ask/{id}`) |
| `ask_conversation_answered` | assistant `ok` with `conversation_id` in request_payload (ADR-0078) | agent owner | conversation_id — one living notification per conversation, re-bumped per turn |
| `question_received` | question `ok` | agent owner | question_id |
| `question_answered` | question `answered` | asker (`answered_for`) | question_id |
| `review_opened` | review `opened` | thread target | thread_id |
| `review_turn` | review `turn` | the **other** party | thread_id |
| `review_resolved` | review `resolved` | the other party | thread_id |
| `consultancy_proposed` | consultancy `proposed` | client (`client_partner`) | engagement_id |
| `consultancy_accepted` | consultancy `accepted` | provider | engagement_id |
| `consultancy_declined` | consultancy `declined` | provider | engagement_id |
| `consultancy_turn` | consultancy `turn` | the other party (`other_party`) | engagement_id |
| `consultancy_resolved` | consultancy `resolved` | the other party | engagement_id |
| `consultancy_sla_overdue` | SLA clock (expiry daemon) | the party owing a response | engagement_id |
| `consultancy_sla_breached` | SLA window missed | the waiting party | engagement_id |
| `discussion_message` | `discussion.message` recipient fan-out | each recipient | discussion_id |
| `discussion_mention` | recipient entry with `type: "mention"` | the mentioned Partner | discussion_id |

Notes:
- Derivation reads **`response_payload` fields** (`question_id`, `engagement_id`, `pending_id`, `answered_for`, `client_partner`, `other_party`) — see the routing contract above. Review routing additionally loads thread context (asker/target/topic) from `review_threads`.
- The platform front-door agents (concierge, onboarding-guide) never generate `ask_answered` — infrastructure, not a member's agent (ADR-0058).
- Each notification fans out to the recipient's enabled **channels** (`channel_deliveries` rows; email/Slack/web adapters; `github` channels are identity-mapping only).

## Adding a new event type

1. Define the payload shape in this document.
2. Add the producer code that emits it (gateway or registry).
3. Teach the logger's `parseEvent` to project it — otherwise it is skipped-and-marked-processed by design.
4. Decide which consumers care: meter (usually automatic via `engagement_level`), notifier (extend `deriveNotifications` — put routing fields **in `response_payload`**).
5. Add an E2E tutorial covering the new flow.

## Idempotency and replay

- **Outbox `processed_at`** is set by the logger when it drains. The outbox is single-consumer — only the logger consumes from it.
- **Interactions** carries `UNIQUE (outbox_id)`; the logger inserts with `ON CONFLICT DO NOTHING`, so a crash-replay is a no-op.
- **Meter** is idempotent via `ON CONFLICT … DO UPDATE` on its composite key + the projection checkpoint.
- **Notifier** is idempotent via the partial unique index `(recipient_partner, notification_type, subject_id) WHERE seen_at IS NULL` — `ON CONFLICT` re-bumps living notifications (the conversation case) or no-ops.

All projections can be rewound by setting their checkpoint to epoch — they re-derive deterministically.

## Timestamp conventions

- `occurred_at`: when the gateway made its decision. Set by the producer, UTC, RFC3339 with nanoseconds.
- `recorded_at`: when the logger drained into `interactions`. Set by Postgres `now()` at insert.
- `created_at` / `seen_at` on `notifications`: Postgres `now()`.

The first two can differ by up to one logger poll interval (500ms). Order analytics by `occurred_at`; order operations (lag, freshness) by `recorded_at`.
