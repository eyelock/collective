# Database Schema

Single source of truth: the goose migrations under [`tools/migrate/migrations/`](https://github.com/eyelock/collective/tree/main/tools/migrate/migrations) (ADR-0053) — the full schema baseline is `00001_baseline.sql`, with forward-only migrations on top. This document is the human-readable summary. Every table, every column, every foreign key. Update both when you change either.

## Ownership map

Each table has a single **writer** and one or more **readers**. Anyone reading a table outside its writer should treat it as derived data.

| Table | Writer | Readers |
|---|---|---|
| `partners` | (seeded) | gateway, registry, concierge, meter, notifier |
| `agents` | (seeded — Phase 2: registry CRUD) | gateway, registry, concierge |
| `agent_acls` | (seeded — Phase 2: registry CRUD) | registry |
| `outbox_events` | gateway | logger |
| `interactions` | logger | meter, notifier |
| `demand_signals` | logger | (gap reports — FR24/FR25) |
| `usage_aggregates` | meter | gateway (for `/v1/usage`), CLI |
| `meter_checkpoint` | meter | (self) |
| `questions` | gateway | gateway (read endpoints) |
| `notifications` | notifier | gateway (read endpoints) |
| `notifier_checkpoint` | notifier | (self) |

## Dependency diagram

```
   gateway ───────── writes ──────► outbox_events
                                        │
                                        ▼
                                     logger ── writes ──► interactions
                                                              │
                                                  ┌───────────┼───────────┐
                                                  ▼                       ▼
                                               meter                   notifier
                                                  │                       │
                                                  ▼                       ▼
                                          usage_aggregates           notifications

   gateway ───────── writes ──────► questions (transactional with outbox_events)
   gateway ───────── reads  ◄────── usage_aggregates, notifications, questions, agents, agent_acls (via registry)
   registry ──────── reads  ◄────── agents, agent_acls
   concierge ─────── reads  ◄────── agents (via registry HTTP)
   notifier ──────── reads  ◄────── interactions
   meter ─────────── reads  ◄────── interactions
```

## Identity & registry

### `partners`

The platform's users. Phase 1 has three seed rows (kai, noor, sam) matching the Keycloak realm.

| Column | Type | Notes |
|---|---|---|
| `id` | UUID PK | matches Keycloak `partner_id` claim |
| `username` | TEXT UNIQUE NOT NULL | matches Keycloak `preferred_username` |
| `display_name` | TEXT NOT NULL | UI label |
| `created_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | |

### `agents`

Registered capabilities. A Partner owns an agent, or the collective does ([ADR-0094](./adr/0094-collective-owned-agents.md)). The two seed rows (`tell-me-a-joke`, `tell-me-a-secret`) are collective-owned templates, not Kai's: `owner_partner` is NULL and `is_template` is true ([ADR-0095](./adr/0095-seeded-template-agents-copy-on-create.md)). Each Partner with a workspace has their own copy of each, with a new `id`.

| Column | Type | Notes |
|---|---|---|
| `id` | UUID PK | |
| `owner_partner` | UUID FK → partners(id) | the Partner whose expertise the agent represents; NULL for a collective-owned agent |
| `name` | TEXT | |
| `description` | TEXT | human-readable summary; concierge text-searches against this |
| `classification` | TEXT CHECK IN ('assistant','consultant') | governs which engagement levels apply |
| `system_prompt` | TEXT NOT NULL DEFAULT '' | LLM behaviour. Phase 1 unused; set when LLM-driven invocation lands |
| `response_field` | TEXT NOT NULL DEFAULT 'answer' | JSON key the gateway wraps the LLM reply under |
| `created_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | |
| | UNIQUE (owner_partner, name) | |

### `agent_acls`

Per-consumer access rules. Resolution order in `services/registry/access.go::decideAccess`:

1. `subject = 'partner:<caller_uuid>'` — explicit partner ACL (full / bounded / denied)
2. Owner override — caller equals `agents.owner_partner`
3. `subject = 'open'` — open ACL (full / bounded / denied)
4. Default deny

| Column | Type | Notes |
|---|---|---|
| `id` | UUID PK | |
| `agent_id` | UUID FK → agents(id) ON DELETE CASCADE | |
| `subject` | TEXT | `'open'` or `'partner:<uuid>'` |
| `level` | TEXT CHECK IN ('full','bounded','denied') | |
| `created_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | |
| | UNIQUE (agent_id, subject) | |

## Interaction stream

### `outbox_events`

Transactional outbox — the gateway INSERTs here in the same transaction as its decision (writes to `questions`, ACL check, etc.). The logger drains.

| Column | Type | Notes |
|---|---|---|
| `id` | UUID PK | matches `payload.outbox_id` |
| `event_type` | TEXT | `interaction.executed` or `interaction.denied` |
| `payload` | JSONB | see [`protocol/events.md`](../protocol/events.md) for shape |
| `created_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | |
| `processed_at` | TIMESTAMPTZ | set by logger when it drains |
| `consumer` | TEXT | `'logger'` (single-writer outbox) |

Indexes: `idx_outbox_unprocessed` on `(created_at) WHERE processed_at IS NULL`.

### `interactions`

The immutable audit log. The logger writes here from the outbox. Both the meter and the notifier project from this table independently.

| Column | Type | Notes |
|---|---|---|
| `id` | UUID PK | |
| `outbox_id` | UUID NOT NULL | back-reference to the originating outbox row |
| `caller_partner` | UUID NOT NULL | from JWT |
| `agent_id` | UUID NOT NULL | |
| `agent_name` | TEXT NOT NULL | snapshotted at write time (agents.name can change) |
| `owner_partner` | UUID NOT NULL | snapshotted |
| `engagement_level` | TEXT CHECK IN ('probe','assistant','question','consultancy') | |
| `status` | TEXT NOT NULL | `ok`, `answered`, `error`, `cancelled` or `denied:<reason>`; review, consultancy and approval-gated rows have [their own values](../protocol/events.md#interaction-event-sub-flavours) |
| `request_payload` | JSONB NOT NULL | |
| `response_payload` | JSONB | NULL for denials |
| `is_test` | BOOLEAN NOT NULL DEFAULT false | a test of the agent by one of its editors; never counts as live use ([ADR-0177](./adr/0177-agent-behavioural-evals.md) §4) |
| `occurred_at` | TIMESTAMPTZ NOT NULL | from outbox payload — when the gateway decided |
| `recorded_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | when the logger drained |

Indexes:
- `idx_interactions_caller` on `(caller_partner, occurred_at DESC)`
- `idx_interactions_agent` on `(agent_id, occurred_at DESC)`

### `demand_signals`

Unmatched-demand observations the Concierge emits for gap awareness (Phase 3 #7, FR24/FR25). A **sibling** of `interactions`, not a row in it: a capability gap has no agent, so it can't satisfy `interactions`' `agent_id NOT NULL` + engagement-level enum. The logger drains `demand.unmatched` outbox events here. See [ADR-0034](./adr/0034-demand-signals-for-concierge-gap-awareness.md).

| Column | Type | Notes |
|---|---|---|
| `id` | UUID PK | |
| `outbox_id` | UUID NOT NULL | back-reference to the originating outbox row |
| `caller_partner` | UUID NOT NULL | from JWT; no FK (like `interactions`, a logger-written projection) |
| `query_text` | TEXT NOT NULL | the unmatched query; email addresses and long digit runs are masked before storage |
| `signal_type` | TEXT CHECK IN ('probe-all-declined','discover-empty') | strong vs weak signal |
| `candidate_count` | INT NOT NULL DEFAULT 0 | agents probed (0 for `discover-empty`) |
| `occurred_at` | TIMESTAMPTZ NOT NULL | from outbox payload |
| `recorded_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | when the logger drained |

Index: `idx_demand_signals_collective` on `(collective_id, occurred_at DESC)`.

### `usage_aggregates`

The meter's projection. One row per `(caller_partner, agent_id, period_day, status)`; the count grows via INSERT … ON CONFLICT … DO UPDATE.

| Column | Type | Notes |
|---|---|---|
| `caller_partner` | UUID | |
| `agent_id` | UUID | |
| `period_day` | DATE | day-grain rollup |
| `status` | TEXT | the interaction's status |
| `interaction_count` | BIGINT NOT NULL DEFAULT 0 | |
| `last_updated` | TIMESTAMPTZ NOT NULL DEFAULT now() | |
| | PK (caller_partner, agent_id, period_day, status) | |

Indexes: `idx_usage_aggregates_day` on `(period_day DESC)`.

Phase 2 extension: add `engagement_level` to the PK so probe/assistant/question volumes can be broken out without joining back to `interactions`.

### `meter_checkpoint`

| Column | Type | Notes |
|---|---|---|
| `consumer` | TEXT PK | `'meter'` (one row today) |
| `last_recorded_at` | TIMESTAMPTZ NOT NULL DEFAULT epoch | how far the meter has projected |
| `updated_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | |

## Questions (FR27)

### `questions`

Human-to-human asks. The gateway writes here transactionally with `outbox_events` when `engagement_level=question`. Read/answer endpoints are also on the gateway.

| Column | Type | Notes |
|---|---|---|
| `id` | UUID PK | |
| `outbox_id` | UUID NOT NULL | back-ref to the originating event |
| `asker_partner` | UUID FK → partners(id) | |
| `target_partner` | UUID FK → partners(id) | the agent's `owner_partner` |
| `agent_id` | UUID FK → agents(id) | which agent the question was asked of |
| `question` | TEXT NOT NULL | |
| `answer` | TEXT | NULL until answered |
| `status` | TEXT CHECK IN ('open','answered') NOT NULL DEFAULT 'open' | |
| `asked_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | |
| `answered_at` | TIMESTAMPTZ | NULL until answered |

Indexes:
- `idx_questions_target_open` partial on `(target_partner, asked_at DESC) WHERE status='open'` — the inbox query
- `idx_questions_asker` on `(asker_partner, asked_at DESC)` — caller history

## Notifications (FR30 subset)

### `notifications`

The notifier's projection from `interactions`. Idempotent via the unique index — projection can re-run safely.

| Column | Type | Notes |
|---|---|---|
| `id` | UUID PK | |
| `collective_id` | UUID NOT NULL FK → collectives(id) | |
| `recipient_kind` | TEXT NOT NULL DEFAULT 'partner' | `partner` or `collective` |
| `recipient_id` | UUID NOT NULL | the recipient's id; no foreign key, because it depends on `recipient_kind` |
| `notification_type` | TEXT NOT NULL | for example `question_received` or `question_answered` |
| `subject_id` | UUID | the question, review thread or other item the notification is about; nullable |
| `preview` | TEXT | short snippet for UI |
| `created_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | |
| `seen_at` | TIMESTAMPTZ | set when caller marks seen |

Indexes:
- `uniq_notifications` UNIQUE on `(recipient_kind, recipient_id, notification_type, subject_id)` — idempotency
- `idx_notifications_unseen` partial on `(recipient_kind, recipient_id, created_at DESC) WHERE seen_at IS NULL` — default inbox view

### `notifier_checkpoint`

Same shape as `meter_checkpoint`, separate table because the consumers should be independently advanceable.

The booking feed, `schedule_events`, is not read by watermark: the notifier sets `schedule_events.notified_at` (TIMESTAMPTZ, empty until handled) on each row it has handled (ADR-0137).

## Schema evolution

- **Source of truth**: the goose migrations under `tools/migrate/migrations/` (ADR-0053). `make dev-infra` applies pending migrations against the running Postgres; the e2e suite and CI do the same after Postgres is healthy.
- **Live evolution during dev**: `make migrate-create NAME=<name>` scaffolds a new timestamped migration, write the SQL, then `make dev-infra` (or `cd tools/migrate && go run . up`) applies it. No more `docker compose down -v` to pick up schema changes; local data survives.
- **Migration tool**: goose, used as an embedded library in `tools/migrate` (ADR-0053). The single hand-numbered `00001_baseline.sql` is the frozen full-schema snapshot; everything after it is forward-only.
- **Breaking changes**: any column rename, type change, or constraint tighten that an existing service depends on. Requires either a coordinated multi-service deploy or a two-step rollout (add new, migrate readers, remove old).
- **Additive changes are safe**: new columns with defaults, new tables, new indexes. The default-value rule is what makes the LLM `system_prompt` / `response_field` additions land without code changes elsewhere.
