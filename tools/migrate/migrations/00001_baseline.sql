-- +goose Up
-- Baseline schema snapshot (migration 00001).
--
-- This is the full Collective schema as of the goose migration cut-over,
-- lifted verbatim from the former infra/docker/postgres-init.sql. Every
-- object uses CREATE ... IF NOT EXISTS / INSERT ... ON CONFLICT DO NOTHING,
-- so applying 00001 against an already-provisioned database is a no-op that
-- simply records the version in goose_db_version (existing DBs converge).
--
-- Statements whose body contains a semicolon inside a string literal or an
-- inline comment are wrapped in goose StatementBegin/StatementEnd so goose's
-- semicolon splitter treats them as one statement. Plain CREATE TABLE/INDEX/
-- TYPE and simple INSERTs are left unwrapped for goose to split normally.

-- Database baseline.
-- Phase 1 walking-skeleton + Wave 0 (multi-collective tenant isolation + RBAC).
-- Each service will own its own tables long-term; for now they share one database.

CREATE EXTENSION IF NOT EXISTS pgcrypto;

------------------------------------------------------------------------------
-- Wave 0: Collectives
--   Every tenant-scoped row carries a collective_id. Phase 2 deploys one
--   collective (c0). Phase 3 multi-collective is identified by deployment
--   hostname; JWT's collective_id claim resolves to the matching row.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS collectives (
  id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  slug        TEXT UNIQUE NOT NULL,                 -- "c0", "community"
  name        TEXT NOT NULL,                        -- "Collective Zero"
  hostname    TEXT UNIQUE,                          -- "collective0.example" (NULL in dev)
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Seed the Phase 1 collective. Fixed UUID so tests can reference it directly.
INSERT INTO collectives (id, slug, name) VALUES
  ('0c000000-0000-0000-0000-000000000000', 'c0', 'Collective Zero')
ON CONFLICT DO NOTHING;

------------------------------------------------------------------------------
-- Identity (placeholder until Keycloak realm + JWT validation is wired)
--   Partners are collective-local: the same human in two collectives is two
--   distinct Partner rows with separate identity/audit/billing contexts.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS partners (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID NOT NULL REFERENCES collectives(id),
  username       TEXT NOT NULL,
  display_name   TEXT NOT NULL,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (collective_id, username)
);

CREATE INDEX IF NOT EXISTS idx_partners_collective ON partners (collective_id);

------------------------------------------------------------------------------
-- Wave 1 C1: Workspaces
--   Every Partner owns at least one workspace. Workspaces hold agents and
--   are the scope for per-workspace role assignments (workspace.owner /
--   workspace.co_admin from Wave 0 RBAC). Phase 2 enforces 1 workspace per
--   Partner; the table is the place where multi-workspace lives later.
--
--   No owner_partner column — ownership is a role_assignment
--   (workspace.owner). No default_acl column — fail-closed; new agent ACLs
--   start empty (effectively denied except via owner override).
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS workspaces (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID NOT NULL REFERENCES collectives(id),
  slug            TEXT NOT NULL,
  display_name    TEXT NOT NULL,
  description     TEXT,
  public          BOOLEAN NOT NULL DEFAULT false,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (collective_id, slug)
);

CREATE INDEX IF NOT EXISTS idx_workspaces_collective ON workspaces (collective_id);

------------------------------------------------------------------------------
-- Registry domain (will move into the registry service in Week 3)
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS agents (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID NOT NULL REFERENCES collectives(id),
  workspace_id    UUID NOT NULL REFERENCES workspaces(id),
  owner_partner   UUID NOT NULL REFERENCES partners(id),
  name            TEXT NOT NULL,
  description     TEXT,
  classification  TEXT NOT NULL CHECK (classification IN ('assistant','consultant')),
  -- LLM behaviour. system_prompt is what the model is told; response_field
  -- is the JSON key the gateway wraps the model's reply under, so existing
  -- clients can keep reading {result: {joke: ...}} without caring whether
  -- the agent is canned (Phase 1) or LLM-backed (Phase 2).
  system_prompt   TEXT NOT NULL DEFAULT '',
  response_field  TEXT NOT NULL DEFAULT 'answer',
  -- Partner-hosted runtime (ADR-0026/0038). Empty → the agent runs on the
  -- local/concierge path (canned or LLM). Set → the gateway dispatches the
  -- interaction to the Partner's own runtime at this URL, minting a call-token
  -- the runtime verifies against the collective JWKS. Owner metadata, not an ACL.
  runtime_url     TEXT NOT NULL DEFAULT '',
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  -- Compliance / FR74 (ADR-0055). NULL = active. Set via POST /v1/agents/{id}/withdraw.
  withdrawn_at    TIMESTAMPTZ,
  UNIQUE (collective_id, owner_partner, name)
);

CREATE INDEX IF NOT EXISTS idx_agents_collective ON agents (collective_id);
CREATE INDEX IF NOT EXISTS idx_agents_workspace ON agents (workspace_id);

-- Per-consumer access policy.
--   subject = 'open'                         → anyone authenticated (in this collective)
--   subject = 'partner:<uuid>'               → that specific partner
--   subject = 'collective'                   → reserved for future collective-wide access
--   level   = 'full' | 'bounded' | 'denied'
-- collective_id is denormalised from the agent for fast tenant-scoped queries.
CREATE TABLE IF NOT EXISTS agent_acls (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID NOT NULL REFERENCES collectives(id),
  agent_id       UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  subject        TEXT NOT NULL,
  level          TEXT NOT NULL CHECK (level IN ('full','bounded','denied')),
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (agent_id, subject)
);

CREATE INDEX IF NOT EXISTS idx_agent_acls_collective ON agent_acls (collective_id);

------------------------------------------------------------------------------
-- Wave 1 C2: ACL audit trail
--   Every PUT /v1/agents/{id}/acls writes one row here in the same
--   transaction as the wipe/insert + acl.changed outbox event. Snapshots
--   are stored rather than diffs — diffs are derivable from snapshots, but
--   not the reverse. Cheap (~100 bytes per agent typically); cascades when
--   the agent is deleted.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS acl_changes (
  id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID         NOT NULL REFERENCES collectives(id),
  agent_id        UUID         NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  changed_by      UUID         NOT NULL REFERENCES partners(id),
  before_snapshot JSONB        NOT NULL,    -- [{"subject":"open","level":"full"}, ...]
  after_snapshot  JSONB        NOT NULL,
  reason          TEXT,
  changed_at      TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_acl_changes_agent
  ON acl_changes (agent_id, changed_at DESC);
CREATE INDEX IF NOT EXISTS idx_acl_changes_collective
  ON acl_changes (collective_id, changed_at DESC);

------------------------------------------------------------------------------
-- Wave 0: RBAC
--   roles            — named bundle of permissions
--   permissions      — granular platform-wide constants (never user-defined)
--   role_permissions — which permissions each role grants
--   role_assignments — Partner X has role R at scope (workspace|collective, id)
--
-- Phase 2 ships two seeded system roles (workspace.owner, workspace.co_admin)
-- but no code anywhere checks role slugs — always permission slugs. Custom
-- roles per-collective are schema-ready for Phase 3.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS roles (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  slug           TEXT NOT NULL,
  name           TEXT NOT NULL,
  description    TEXT,
  collective_id  UUID REFERENCES collectives(id),    -- NULL = system role (every collective)
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (collective_id, slug)
);

-- Partial unique index for system roles (collective_id IS NULL).
-- UNIQUE (collective_id, slug) above does not enforce uniqueness when
-- collective_id is NULL because NULLs compare as distinct in standard SQL.
CREATE UNIQUE INDEX IF NOT EXISTS uniq_roles_system_slug
  ON roles (slug) WHERE collective_id IS NULL;

CREATE TABLE IF NOT EXISTS permissions (
  id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  slug         TEXT UNIQUE NOT NULL,                 -- "workspace:transfer"
  description  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS role_permissions (
  role_id        UUID NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
  permission_id  UUID NOT NULL REFERENCES permissions(id) ON DELETE CASCADE,
  PRIMARY KEY (role_id, permission_id)
);

CREATE TABLE IF NOT EXISTS role_assignments (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  partner_id     UUID NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  role_id        UUID NOT NULL REFERENCES roles(id),
  scope_type     TEXT NOT NULL CHECK (scope_type IN ('workspace','collective','engagement','project')),
  scope_id       UUID NOT NULL,                             -- workspace.id / collective.id / project_engagements.id / projects.id
  collective_id  UUID NOT NULL REFERENCES collectives(id),  -- denormalised for tenant scoping
  granted_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  granted_by     UUID REFERENCES partners(id),
  UNIQUE (partner_id, role_id, scope_type, scope_id)
);

CREATE INDEX IF NOT EXISTS idx_role_assignments_partner_scope
  ON role_assignments (partner_id, scope_type, scope_id);
CREATE INDEX IF NOT EXISTS idx_role_assignments_scope
  ON role_assignments (scope_type, scope_id);
CREATE INDEX IF NOT EXISTS idx_role_assignments_collective
  ON role_assignments (collective_id);

------------------------------------------------------------------------------
-- Outbox (PRD NFR3 — async event production)
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS outbox_events (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID NOT NULL REFERENCES collectives(id),
  event_type     TEXT        NOT NULL,
  payload        JSONB       NOT NULL,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  processed_at   TIMESTAMPTZ,
  consumer       TEXT
);

CREATE INDEX IF NOT EXISTS idx_outbox_unprocessed
  ON outbox_events (created_at)
  WHERE processed_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_outbox_collective ON outbox_events (collective_id);

------------------------------------------------------------------------------
-- Interaction history (logger writes here from outbox)
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS interactions (
  id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id     UUID NOT NULL REFERENCES collectives(id),
  outbox_id         UUID NOT NULL,
  caller_partner    UUID NOT NULL,
  agent_id          UUID NOT NULL,
  agent_name        TEXT NOT NULL,
  owner_partner     UUID NOT NULL,
  engagement_level  TEXT NOT NULL CHECK (engagement_level IN ('probe','assistant','question','review','consultancy','discussion')),
  status            TEXT NOT NULL,
  request_payload   JSONB NOT NULL,
  response_payload  JSONB,
  occurred_at       TIMESTAMPTZ NOT NULL,
  recorded_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  -- Compliance / FR74 (ADR-0055). Flagged true when the owning agent is withdrawn.
  is_historical     BOOLEAN NOT NULL DEFAULT false
);

CREATE INDEX IF NOT EXISTS idx_interactions_caller ON interactions (caller_partner, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_interactions_agent  ON interactions (agent_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_interactions_collective ON interactions (collective_id);

------------------------------------------------------------------------------
-- Demand signals (Phase 3 #7 — Concierge gap awareness, FR24/FR25)
--
--   Unmatched-demand observations the Concierge emits when a discovery or
--   probe finds no agent that can serve the caller's request. The logger
--   drains demand.unmatched outbox events into this table (ADR-0034), the
--   same write-ahead path interactions uses — so the Concierge never touches
--   Postgres. This is a sibling of interactions, NOT a row in it: interactions
--   requires agent_id NOT NULL and an engagement_level enum, and a gap by
--   definition has no agent. FR24 reports + FR25 suggestions read from here.
--
--   query_text is stored raw for dev observability; redaction is a follow-up
--   (see ADR-0034 consequences). No FK on caller_partner — like interactions,
--   this is a projection the logger writes and must not fail on.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS demand_signals (
  id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID        NOT NULL REFERENCES collectives(id),
  outbox_id       UUID        NOT NULL,
  caller_partner  UUID        NOT NULL,
  query_text      TEXT        NOT NULL,
  signal_type     TEXT        NOT NULL
                  CHECK (signal_type IN ('probe-all-declined','discover-empty')),
  candidate_count INT         NOT NULL DEFAULT 0,
  occurred_at     TIMESTAMPTZ NOT NULL,
  recorded_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_demand_signals_collective
  ON demand_signals (collective_id, occurred_at DESC);

------------------------------------------------------------------------------
-- Usage aggregates (meter projection from interactions)
--   Day-grain rollup of (caller, agent, engagement_level, status). engagement_level
--   joins the key so escalation can be read off the projection (review/consultancy
--   vs assistant) without re-querying interactions (FR73 analytics, ADR-0040).
--   owner_partner is denormalised from the agent (functionally determined by
--   agent_id, never updated on conflict) for owner-side rollups: FR52 recognition
--   ("interactions your agents served") and the future FR46 agent_owner cost split.
--
--   This is a DERIVED projection — interactions is the source of truth. Changing
--   its key shape requires a fresh DB (this init script) or, on a live DB,
--   TRUNCATE usage_aggregates + reset meter_checkpoint so the meter rebuilds it.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS usage_aggregates (
  collective_id     UUID        NOT NULL REFERENCES collectives(id),
  caller_partner    UUID        NOT NULL,
  agent_id          UUID        NOT NULL,
  owner_partner     UUID        NOT NULL,
  engagement_level  TEXT        NOT NULL,
  period_day        DATE        NOT NULL,
  status            TEXT        NOT NULL,
  interaction_count BIGINT      NOT NULL DEFAULT 0,
  last_updated      TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (collective_id, caller_partner, agent_id, engagement_level, period_day, status)
);

CREATE INDEX IF NOT EXISTS idx_usage_aggregates_day
  ON usage_aggregates (period_day DESC);

CREATE INDEX IF NOT EXISTS idx_usage_aggregates_owner
  ON usage_aggregates (collective_id, owner_partner);

-- Operational state — not tenant data
CREATE TABLE IF NOT EXISTS meter_checkpoint (
  consumer          TEXT        PRIMARY KEY,
  last_recorded_at  TIMESTAMPTZ NOT NULL DEFAULT '1970-01-01 00:00:00+00',
  updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

------------------------------------------------------------------------------
-- Phase 3 — Billing intelligence: cost-distribution policy (PRD FR46)
--
-- One policy row per collective configures *how* the collective's cost is
-- distributed across its Partners. Cost itself is a live proxy — interaction
-- count × unit_cost — recomputed on read from usage_aggregates, never stored
-- (see ADR-0033). The Admin (collective.admin role) owns this config via the
-- registry; the meter's distribute() reads it. method decides the split:
--   even               — collective total / number of participating Partners
--   usage_proportional — pro-rata by each Partner's interaction_count
--   agent_owner        — attribute each interaction's cost to the agent's owner
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS cost_distribution_policy (
  collective_id  UUID        PRIMARY KEY REFERENCES collectives(id),
  method         TEXT        NOT NULL DEFAULT 'usage_proportional'
                   CHECK (method IN ('even','usage_proportional','agent_owner')),
  unit_cost      NUMERIC(12,4) NOT NULL DEFAULT 0,   -- cost per interaction (proxy multiplier)
  currency       TEXT        NOT NULL DEFAULT 'USD',
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_by     UUID        REFERENCES partners(id)
);

------------------------------------------------------------------------------
-- Questions (PRD FR27 — brief, uncompensated, goodwill human-to-human asks)
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS questions (
  id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID        NOT NULL REFERENCES collectives(id),
  outbox_id       UUID        NOT NULL,
  asker_partner   UUID        NOT NULL REFERENCES partners(id),
  target_partner  UUID        NOT NULL REFERENCES partners(id),
  agent_id        UUID        NOT NULL REFERENCES agents(id),
  question        TEXT        NOT NULL,
  answer          TEXT,
  status          TEXT        NOT NULL DEFAULT 'open'
                  CHECK (status IN ('open', 'answered')),
  asked_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  answered_at     TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_questions_target_open
  ON questions (target_partner, asked_at DESC)
  WHERE status = 'open';
CREATE INDEX IF NOT EXISTS idx_questions_asker
  ON questions (asker_partner, asked_at DESC);
CREATE INDEX IF NOT EXISTS idx_questions_collective ON questions (collective_id);

------------------------------------------------------------------------------
-- Wave 1 C3: Reviews — multi-turn engagement_level=review
--   review_threads is a topical conversation between asker and target.
--   review_turns are the individual posts; both parties can author.
--   Each turn emits an interaction.executed event so the meter counts turns.
--   Status transitions: open → resolved (by either party) | open → expired
--   (silent, after N days of inactivity — set by notifier's expiry tick).
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS review_threads (
  id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id     UUID         NOT NULL REFERENCES collectives(id),
  asker_partner     UUID         NOT NULL REFERENCES partners(id),
  target_partner    UUID         NOT NULL REFERENCES partners(id),
  agent_id          UUID         NOT NULL REFERENCES agents(id),
  topic             TEXT         NOT NULL,                       -- short summary ≤ 200 chars
  status            TEXT         NOT NULL DEFAULT 'open'
                    CHECK (status IN ('open','resolved','expired')),
  opened_at         TIMESTAMPTZ  NOT NULL DEFAULT now(),
  last_activity_at  TIMESTAMPTZ  NOT NULL DEFAULT now(),
  resolved_at       TIMESTAMPTZ,
  resolved_by       UUID         REFERENCES partners(id),
  outbox_id         UUID         NOT NULL                        -- the opening turn's outbox event
);

CREATE INDEX IF NOT EXISTS idx_review_threads_target_open
  ON review_threads (target_partner, last_activity_at DESC)
  WHERE status = 'open';
CREATE INDEX IF NOT EXISTS idx_review_threads_asker
  ON review_threads (asker_partner, last_activity_at DESC);
CREATE INDEX IF NOT EXISTS idx_review_threads_collective_open
  ON review_threads (collective_id, last_activity_at DESC)
  WHERE status = 'open';

CREATE TABLE IF NOT EXISTS review_turns (
  id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID         NOT NULL REFERENCES collectives(id),
  thread_id       UUID         NOT NULL REFERENCES review_threads(id) ON DELETE CASCADE,
  author_partner  UUID         NOT NULL REFERENCES partners(id),
  body            TEXT         NOT NULL,
  outbox_id       UUID         NOT NULL,                          -- each turn = one interaction
  posted_at       TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_review_turns_thread
  ON review_turns (thread_id, posted_at);

------------------------------------------------------------------------------
-- Wave 1 C3: Consultancy intent
--   Captures "I would have liked consultancy here" from the UI — no agent
--   invocation, no billing event, just product feedback data to inform
--   Phase 3 consultancy scope.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS consultancy_intent (
  id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID         NOT NULL REFERENCES collectives(id),
  asker_partner   UUID         NOT NULL REFERENCES partners(id),
  agent_id        UUID         REFERENCES agents(id),             -- nullable
  use_case        TEXT         NOT NULL,
  expected_value  TEXT,
  captured_at     TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_consultancy_intent_collective
  ON consultancy_intent (collective_id, captured_at DESC);

------------------------------------------------------------------------------
-- Phase 3 #2: Consultancy engagement level (FR26 4th level + FR28, ADR-0044)
--   A consultancy_engagement is the formal, compensated counterpart to a
--   review thread. The provider (agent owner) proposes terms; the client
--   accepts or declines; once accepted, both parties post consultancy_turns
--   (identical shape to review_turns) until either resolves it.
--   Status: proposed → accepted | declined | expired ; accepted → resolved.
--   Compensation is ADVISORY (ADR-0033) — a recorded agreed figure, not money.
--   Each lifecycle event emits an interaction.executed (engagement_level=
--   'consultancy') so the meter counts it; the notifier projects per status.
--   Proposal-stage expiry is the notifier's job (mirrors review expiry);
--   accepted engagements do NOT auto-expire — they end by explicit resolve.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS consultancy_engagements (
  id                    UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id         UUID         NOT NULL REFERENCES collectives(id),
  provider_partner      UUID         NOT NULL REFERENCES partners(id),   -- proposer / agent owner
  client_partner        UUID         NOT NULL REFERENCES partners(id),   -- accepts / declines
  agent_id              UUID         NOT NULL REFERENCES agents(id),
  intent_id             UUID         REFERENCES consultancy_intent(id),  -- nullable: originating demand
  topic                 TEXT         NOT NULL,                           -- short summary ≤ 200 chars
  scope                 TEXT         NOT NULL,                           -- the proposal / terms body
  compensation_amount   NUMERIC(12,2) NOT NULL DEFAULT 0,                -- advisory; see ADR-0044 §3
  compensation_currency TEXT         NOT NULL DEFAULT 'USD',
  compensation_note     TEXT,                                           -- "per hour" / "fixed" / milestones
  sla_note              TEXT,                                           -- declarative SLA description (human)
  sla_response_window   INTERVAL,                                       -- ENFORCED per-turn clock (ADR-0046); NULL = off
  status                TEXT         NOT NULL DEFAULT 'proposed'
                        CHECK (status IN ('proposed','accepted','declined','resolved','expired')),
  outbox_id             UUID         NOT NULL,                           -- the propose event
  proposed_at           TIMESTAMPTZ  NOT NULL DEFAULT now(),
  last_activity_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
  responded_at          TIMESTAMPTZ,                                    -- accept/decline time
  resolved_at           TIMESTAMPTZ,
  resolved_by           UUID         REFERENCES partners(id)
);

CREATE INDEX IF NOT EXISTS idx_consultancy_client_open
  ON consultancy_engagements (client_partner, last_activity_at DESC)
  WHERE status = 'proposed';
CREATE INDEX IF NOT EXISTS idx_consultancy_provider
  ON consultancy_engagements (provider_partner, last_activity_at DESC);
CREATE INDEX IF NOT EXISTS idx_consultancy_collective_open
  ON consultancy_engagements (collective_id, last_activity_at DESC)
  WHERE status IN ('proposed','accepted');

CREATE TABLE IF NOT EXISTS consultancy_turns (
  id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID         NOT NULL REFERENCES collectives(id),
  engagement_id   UUID         NOT NULL REFERENCES consultancy_engagements(id) ON DELETE CASCADE,
  author_partner  UUID         NOT NULL REFERENCES partners(id),
  body            TEXT         NOT NULL,
  outbox_id       UUID         NOT NULL,                                -- each turn = one interaction
  posted_at       TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_consultancy_turns_engagement
  ON consultancy_turns (engagement_id, posted_at);

-- Additive for already-provisioned DBs (the column is in the CREATE above for
-- fresh inits; this keeps running stacks current without a migration tool).
ALTER TABLE consultancy_engagements ADD COLUMN IF NOT EXISTS sla_response_window INTERVAL;

------------------------------------------------------------------------------
-- Phase 3 #2 follow-up: Consultancy SLA breach events (ADR-0046)
--   One row per lapsed per-turn response deadline on an accepted engagement.
--   owing_partner was late responding to waiting_partner; due_at is the missed
--   deadline (last_activity_at + sla_response_window). The notifier's sweep
--   inserts these (idempotent on (engagement_id, due_at)) and notifies BOTH
--   parties. Non-terminal: the engagement stays 'accepted' and can recover
--   (a late turn advances last_activity_at → a fresh clock) then re-breach.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS consultancy_sla_breaches (
  id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID         NOT NULL REFERENCES collectives(id),
  engagement_id   UUID         NOT NULL REFERENCES consultancy_engagements(id) ON DELETE CASCADE,
  owing_partner   UUID         NOT NULL REFERENCES partners(id),   -- who was late
  waiting_partner UUID         NOT NULL REFERENCES partners(id),   -- who was owed the turn
  due_at          TIMESTAMPTZ  NOT NULL,                           -- last_activity_at + sla_response_window
  detected_at     TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (engagement_id, due_at)                                  -- one breach per overdue period
);

CREATE INDEX IF NOT EXISTS idx_consultancy_breaches_engagement
  ON consultancy_sla_breaches (engagement_id, detected_at DESC);

------------------------------------------------------------------------------
-- Agent drafts (Wave 2 C4 — agent builder wizard state)
--
-- Persists wizard state across browser sessions so a Partner can resume
-- a partially-built agent. The draft JSONB is shaped per wizard step
-- (name/description/engagement_levels/system_prompt/response_field/acls).
-- On final save, the draft is deleted in the same transaction that
-- inserts the agent + acl rows + acl_changes audit row.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS agent_drafts (
  id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID         NOT NULL REFERENCES collectives(id),
  workspace_id  UUID         NOT NULL REFERENCES workspaces(id),
  partner_id    UUID         NOT NULL REFERENCES partners(id),
  draft         JSONB        NOT NULL DEFAULT '{}'::jsonb,
  current_step  INT          NOT NULL DEFAULT 1,
  created_at    TIMESTAMPTZ  NOT NULL DEFAULT now(),
  updated_at    TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_agent_drafts_partner
  ON agent_drafts (collective_id, partner_id, updated_at DESC);

------------------------------------------------------------------------------
-- Agent publications (Wave 2 C5 — YNH marketplace export)
--
-- One row per agent that's marketplace-visible. The bundle itself is
-- materialised on demand from the live agent + its current ACLs — we
-- don't store bytes here. Unpublishing removes the row but doesn't
-- delete the agent (or revoke bundles previously installed elsewhere).
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS agent_publications (
  id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID         NOT NULL REFERENCES collectives(id),
  agent_id        UUID         NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  owner_partner   UUID         NOT NULL REFERENCES partners(id),
  published_at    TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (collective_id, agent_id)
);

CREATE INDEX IF NOT EXISTS idx_agent_publications_collective
  ON agent_publications (collective_id, published_at DESC);

------------------------------------------------------------------------------
-- Notifications (FR30 + question lifecycle)
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS notifications (
  id                 UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id      UUID         NOT NULL REFERENCES collectives(id),
  recipient_partner  UUID         NOT NULL REFERENCES partners(id),
  notification_type  TEXT         NOT NULL,
  -- subject_id refers to the question_id, review_thread_id, or other
  -- engagement-spectrum entity this notification is about. Renamed from
  -- question_id in Wave 1 C3 to cover both questions and reviews.
  subject_id         UUID,
  preview            TEXT,
  created_at         TIMESTAMPTZ  NOT NULL DEFAULT now(),
  seen_at            TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS uniq_notifications
  ON notifications (recipient_partner, notification_type, subject_id);

CREATE INDEX IF NOT EXISTS idx_notifications_unseen
  ON notifications (recipient_partner, created_at DESC)
  WHERE seen_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_notifications_collective ON notifications (collective_id);

------------------------------------------------------------------------------
-- Channels (Wave 3 C7 — channel adapter framework)
--
-- channels: per-partner channel preferences (email address, slack channel,
--   web username). One row per (partner, channel_type, address).
-- channel_deliveries: per-notification-per-channel delivery log. Notifier
--   creates a row when a notification fires; an adapter drains pending rows
--   and flips status. UNIQUE (notification_id, channel_id) makes the loop
--   idempotent.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS channels (
  id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID         NOT NULL REFERENCES collectives(id),
  partner_id     UUID         NOT NULL REFERENCES partners(id),
  channel_type   TEXT         NOT NULL CHECK (channel_type IN ('email','slack','web')),
  address        TEXT         NOT NULL,
  enabled        BOOLEAN      NOT NULL DEFAULT true,
  created_at     TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (collective_id, partner_id, channel_type, address)
);

CREATE INDEX IF NOT EXISTS idx_channels_partner_enabled
  ON channels (collective_id, partner_id) WHERE enabled = true;

CREATE TABLE IF NOT EXISTS channel_deliveries (
  id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  notification_id UUID         NOT NULL REFERENCES notifications(id) ON DELETE CASCADE,
  channel_id      UUID         NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  status          TEXT         NOT NULL CHECK (status IN ('pending','ok','retry','permanent_failure')),
  attempts        INT          NOT NULL DEFAULT 0,
  last_error      TEXT,
  delivered_at    TIMESTAMPTZ,
  created_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
  updated_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (notification_id, channel_id)
);

CREATE INDEX IF NOT EXISTS idx_channel_deliveries_pending
  ON channel_deliveries (status, created_at) WHERE status IN ('pending','retry');

------------------------------------------------------------------------------
-- Inbound messages (Wave 3 C9 — inbound channel processing)
--
-- Audit + idempotency for inbound channel replies. UNIQUE(external_id)
-- (RFC 2822 Message-ID for email; Slack ts later) means processing is a
-- no-op for duplicate messages — the notifier's inbound poll loop uses
-- INSERT ... ON CONFLICT DO NOTHING RETURNING to claim a message.
-- Sender attribution is via the channels table (sender email address
-- → channels row → partner_id); rejection_reason captures why a message
-- was skipped (sender not enrolled, missing subject_id, unknown subject).
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS inbound_messages (
  id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  external_id       TEXT         NOT NULL UNIQUE,
  source            TEXT         NOT NULL CHECK (source IN ('email','slack')),
  collective_id     UUID         REFERENCES collectives(id),
  sender_partner    UUID         REFERENCES partners(id),
  subject_id        UUID,
  status            TEXT         NOT NULL CHECK (status IN ('processed','rejected','error')),
  rejection_reason  TEXT,
  received_at       TIMESTAMPTZ  NOT NULL DEFAULT now(),
  processed_at      TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_inbound_messages_received
  ON inbound_messages (source, received_at DESC);

-- Operational state — not tenant data
CREATE TABLE IF NOT EXISTS notifier_checkpoint (
  consumer          TEXT         PRIMARY KEY,
  last_recorded_at  TIMESTAMPTZ  NOT NULL DEFAULT '1970-01-01 00:00:00+00',
  updated_at        TIMESTAMPTZ  NOT NULL DEFAULT now()
);

------------------------------------------------------------------------------
-- Collaboration projects (Phase 3 #3 — FR23/FR48/FR49/FR50, ADR-0045)
--
-- A project is the platform's first N-PARTY collaboration primitive, distinct
-- from the bilateral engagement primitives (questions/reviews/consultancy —
-- each one asker <-> one target). It is COLLECTIVE-SCOPED: a peer of workspaces,
-- NOT nested under one, because a project is inherently cross-workspace — its
-- members are Partners and agents drawn from many workspaces.
--
-- Membership is split, deliberately:
--   * Partner membership is a role_assignment at scope_type='project' (reusing
--     RBAC, ADR-0015) — there is no project_members table, exactly as there is
--     no workspace_members table. Roles: project.owner / project.member.
--   * Agent membership is project_agents (below). Agents are not RBAC subjects
--     (they live beside RBAC like agent_acls), so they get a thin membership
--     table. An agent acts ON BEHALF OF its owner_partner (FR49, no relay):
--     every write it makes is attributed (agent_id, owner_partner) and stays
--     accountable to that Partner — never an ownerless principal.
--
-- Creation is gated only by authenticated collective membership (the bootstrap
-- exception documented in ADR-0045): a project-scoped role cannot gate creating
-- a project that does not yet exist, so the creator is granted project.owner
-- atomically on insert (mirrors CreateWorkspaceWithOwner).
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS projects (
  id                 UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id      UUID         NOT NULL REFERENCES collectives(id),
  slug               TEXT         NOT NULL,
  display_name       TEXT         NOT NULL,
  description        TEXT,
  status             TEXT         NOT NULL DEFAULT 'active'
                     CHECK (status IN ('active','archived')),
  created_by_partner UUID         NOT NULL REFERENCES partners(id),
  created_at         TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (collective_id, slug)
);

CREATE INDEX IF NOT EXISTS idx_projects_collective ON projects (collective_id);

-- Agent membership (Partner membership is a role_assignment at scope 'project').
-- owner_partner is denormalised from the agent so an agent's writes attribute to
-- its accountable owner without a join. added_by is the Partner who admitted the
-- agent (must hold project_admin:grant).
CREATE TABLE IF NOT EXISTS project_agents (
  id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID         NOT NULL REFERENCES collectives(id),
  project_id     UUID         NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  agent_id       UUID         NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  owner_partner  UUID         NOT NULL REFERENCES partners(id),
  added_by       UUID         NOT NULL REFERENCES partners(id),
  added_at       TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (project_id, agent_id)
);

CREATE INDEX IF NOT EXISTS idx_project_agents_project    ON project_agents (project_id);
CREATE INDEX IF NOT EXISTS idx_project_agents_collective ON project_agents (collective_id);

-- Structured work (FR50). A task is assignable to a Partner OR an agent member
-- (assignee_* pair, at most one set — CHECK below). created_by_partner is always
-- the accountable Partner; created_by_agent is set when an agent authored the
-- task on behalf of its owner (owner == created_by_partner) — the same (partner,
-- agent) shape interactions uses.
CREATE TABLE IF NOT EXISTS project_tasks (
  id                  UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id       UUID         NOT NULL REFERENCES collectives(id),
  project_id          UUID         NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  title               TEXT         NOT NULL,
  description         TEXT,
  status              TEXT         NOT NULL DEFAULT 'todo'
                      CHECK (status IN ('todo','in_progress','blocked','done')),
  assignee_partner    UUID         REFERENCES partners(id),
  assignee_agent      UUID         REFERENCES agents(id),
  created_by_partner  UUID         NOT NULL REFERENCES partners(id),
  created_by_agent    UUID         REFERENCES agents(id),
  created_at          TIMESTAMPTZ  NOT NULL DEFAULT now(),
  updated_at          TIMESTAMPTZ  NOT NULL DEFAULT now(),
  CHECK (assignee_partner IS NULL OR assignee_agent IS NULL)
);

CREATE INDEX IF NOT EXISTS idx_project_tasks_project    ON project_tasks (project_id, status);
CREATE INDEX IF NOT EXISTS idx_project_tasks_collective ON project_tasks (collective_id);

-- Deliverables (FR50) — first-class artifacts the project produces, distinct
-- from tasks (a deliverable is the OUTPUT, a task is the work). Lean: no
-- acceptance lifecycle yet. Optional link to the producing task. Same (partner,
-- agent) attribution as tasks.
CREATE TABLE IF NOT EXISTS project_deliverables (
  id                  UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id       UUID         NOT NULL REFERENCES collectives(id),
  project_id          UUID         NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  task_id             UUID         REFERENCES project_tasks(id) ON DELETE SET NULL,
  title               TEXT         NOT NULL,
  content             TEXT,        -- inline body or a URL/link to the artifact
  created_by_partner  UUID         NOT NULL REFERENCES partners(id),
  created_by_agent    UUID         REFERENCES agents(id),
  created_at          TIMESTAMPTZ  NOT NULL DEFAULT now(),
  updated_at          TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_project_deliverables_project    ON project_deliverables (project_id);
CREATE INDEX IF NOT EXISTS idx_project_deliverables_collective ON project_deliverables (collective_id);

------------------------------------------------------------------------------
-- Phase 3 #4 — Discussion forums (FR51; ADR-0050/0047)
--
-- N-party, persistent discussion where agents are first-class participants —
-- the platform's first non-bilateral engagement surface. The internal record is
-- the SYSTEM OF RECORD (metering/RBAC/attribution/inbox live here); Slack is a
-- synced mirror (outbound this slice; typed-inbound is a follow-on).
--
-- Naming: the engagement "channel" is a `forum` — `channels` above is already the
-- notification-delivery-prefs table.
--
--   forums                     — scoped container (≈ a channel). scope_type/scope_id
--                                mirror role_assignments (ADR-0015): 'collective'
--                                today, 'project' when capability #3 lands.
--                                slack_channel_id binds the outbound mirror.
--   discussions                — a thread within a forum; the subject_id a
--                                notification points at, like a review_thread but
--                                without the 1:1-agent lock.
--   discussion_messages        — one post; author_partner XOR author_agent.
--                                chain_depth bounds agent→agent mention chains
--                                (ADR-0051 §3; Partner=0, agent reply=trigger+1).
--   discussion_members         — participants: opt-in Partner subscribers AND
--                                agents. trigger_mode (agents only) = how invoked.
--   discussion_message_events  — logger-written notification feed (ADR-0051 §4).
--                                Gateway computes the recipient set at post time
--                                and emits a discussion.message event; logger
--                                projects it here; notifier fans out one
--                                notification per recipient. Decoupled from
--                                `interactions` because Partner posts are not agent
--                                interactions (cf. demand_signals). Agent posts
--                                ALSO emit interaction.executed (level 'discussion')
--                                for metering.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS forums (
  id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id    UUID         NOT NULL REFERENCES collectives(id),
  scope_type       TEXT         NOT NULL DEFAULT 'collective'
                   CHECK (scope_type IN ('collective','project')),
  scope_id         UUID         NOT NULL,                       -- collective_id today; project_id when #3 lands
  slug             TEXT         NOT NULL,                       -- url handle within the scope
  name             TEXT         NOT NULL,
  description      TEXT         NOT NULL DEFAULT '',
  is_private       BOOLEAN      NOT NULL DEFAULT false,         -- reserved; slug/role-gated read/post when true
  slack_channel_id TEXT,                                        -- outbound-mirror binding ("move to Slack"); NULL = unbound
  created_by       UUID         NOT NULL REFERENCES partners(id),
  created_at       TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (collective_id, scope_type, scope_id, slug)
);

CREATE INDEX IF NOT EXISTS idx_forums_scope
  ON forums (collective_id, scope_type, scope_id);

CREATE TABLE IF NOT EXISTS discussions (
  id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id    UUID         NOT NULL REFERENCES collectives(id),
  forum_id         UUID         NOT NULL REFERENCES forums(id) ON DELETE CASCADE,
  topic            TEXT         NOT NULL,                       -- short summary ≤ 200 chars
  started_by       UUID         NOT NULL REFERENCES partners(id),
  status           TEXT         NOT NULL DEFAULT 'open'
                   CHECK (status IN ('open','resolved','archived')),
  slack_thread_ts  TEXT,                                        -- mirror thread anchor; NULL until first mirrored post
  opened_at        TIMESTAMPTZ  NOT NULL DEFAULT now(),
  last_activity_at TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_discussions_forum
  ON discussions (forum_id, last_activity_at DESC);
CREATE INDEX IF NOT EXISTS idx_discussions_collective
  ON discussions (collective_id, last_activity_at DESC);

CREATE TABLE IF NOT EXISTS discussion_messages (
  id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID         NOT NULL REFERENCES collectives(id),
  discussion_id   UUID         NOT NULL REFERENCES discussions(id) ON DELETE CASCADE,
  author_partner  UUID         REFERENCES partners(id),          -- XOR author_agent
  author_agent    UUID         REFERENCES agents(id),            -- set when an agent authored
  body            TEXT         NOT NULL,
  chain_depth     INT          NOT NULL DEFAULT 0,               -- ADR-0051 §3 loop guardrail
  outbox_id       UUID         NOT NULL,                         -- the discussion.message event for this post
  posted_at       TIMESTAMPTZ  NOT NULL DEFAULT now(),
  CONSTRAINT discussion_messages_one_author
    CHECK ((author_partner IS NOT NULL) <> (author_agent IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_discussion_messages_thread
  ON discussion_messages (discussion_id, posted_at);

CREATE TABLE IF NOT EXISTS discussion_members (
  id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID         NOT NULL REFERENCES collectives(id),
  forum_id       UUID         NOT NULL REFERENCES forums(id) ON DELETE CASCADE,
  partner_id     UUID         REFERENCES partners(id),           -- XOR agent_id
  agent_id       UUID         REFERENCES agents(id),
  subscribed     BOOLEAN      NOT NULL DEFAULT true,             -- Partner opt-in to forum notifications
  trigger_mode   TEXT         CHECK (trigger_mode IN ('mention','subscribe','both')),  -- agents only (ADR-0051 §1)
  added_at       TIMESTAMPTZ  NOT NULL DEFAULT now(),
  CONSTRAINT discussion_members_one_subject
    CHECK ((partner_id IS NOT NULL) <> (agent_id IS NOT NULL)),
  CONSTRAINT discussion_members_trigger_agents_only
    CHECK (agent_id IS NOT NULL OR trigger_mode IS NULL)
);

-- One row per (forum, subject); NULLs are distinct in a plain UNIQUE, so use
-- partial unique indexes per subject kind.
CREATE UNIQUE INDEX IF NOT EXISTS uniq_discussion_members_partner
  ON discussion_members (forum_id, partner_id) WHERE partner_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uniq_discussion_members_agent
  ON discussion_members (forum_id, agent_id) WHERE agent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_discussion_members_forum
  ON discussion_members (forum_id);

-- Notification feed (logger projection; notifier reads — ADR-0051 §4). Loose
-- FKs by design (a projection the logger must not fail on), like interactions.
CREATE TABLE IF NOT EXISTS discussion_message_events (
  id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID         NOT NULL REFERENCES collectives(id),
  outbox_id       UUID         NOT NULL,                         -- source discussion.message event
  discussion_id   UUID         NOT NULL,                         -- notification subject_id
  message_id      UUID         NOT NULL,
  preview         TEXT         NOT NULL DEFAULT '',
  recipients      JSONB        NOT NULL DEFAULT '[]'::jsonb,     -- [{"partner_id":..,"type":"message|mention"}] (gateway-computed)
  occurred_at     TIMESTAMPTZ  NOT NULL,
  recorded_at     TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_discussion_message_events_recorded
  ON discussion_message_events (recorded_at);

------------------------------------------------------------------------------
-- Phase 4 Track C — FR75: Data-processing consent (ADR-0056)
--
-- Partners can view what data the platform holds about them and manage their
-- processing preferences. Two opt-out-able bases (analytics, training) are
-- stored here; service_delivery is mandatory and implied in code only.
--
-- One row per (partner, processing_basis). Default: granted=true (opt-in by
-- default; Partners may withdraw at any time). The table is append-update via
-- ON CONFLICT DO UPDATE so the history of changes is not kept here — the
-- outbox event stream is the audit trail if needed.
------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS consent_preferences (
  id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  partner_id       UUID         NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  collective_id    UUID         NOT NULL REFERENCES collectives(id),
  processing_basis TEXT         NOT NULL CHECK (processing_basis IN ('analytics', 'training')),
  granted          BOOLEAN      NOT NULL DEFAULT true,
  recorded_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (partner_id, processing_basis)
);

CREATE INDEX IF NOT EXISTS idx_consent_preferences_partner
  ON consent_preferences (partner_id, collective_id);

------------------------------------------------------------------------------
-- Seed data — Phase 1 walking skeleton (all in collective c0)
------------------------------------------------------------------------------

INSERT INTO partners (id, collective_id, username, display_name) VALUES
  ('00000000-0000-0000-0000-000000000001', '0c000000-0000-0000-0000-000000000000', 'kai',  'Kai (Platform)'),
  ('00000000-0000-0000-0000-000000000002', '0c000000-0000-0000-0000-000000000000', 'noor', 'Noor (Platform)'),
  ('00000000-0000-0000-0000-000000000003', '0c000000-0000-0000-0000-000000000000', 'sam',  'Sam (Project Coordination)')
ON CONFLICT DO NOTHING;

-- One workspace per Phase 1 Partner. Slug = username. Fixed UUIDs so tests
-- can reference them directly.
INSERT INTO workspaces (id, collective_id, slug, display_name) VALUES
  ('1a000000-0000-0000-0000-000000000001', '0c000000-0000-0000-0000-000000000000', 'kai',  'Kai''s Workspace'),
  ('1a000000-0000-0000-0000-000000000002', '0c000000-0000-0000-0000-000000000000', 'noor', 'Noor''s Workspace'),
  ('1a000000-0000-0000-0000-000000000003', '0c000000-0000-0000-0000-000000000000', 'sam',  'Sam''s Workspace')
ON CONFLICT DO NOTHING;

-- +goose StatementBegin
INSERT INTO agents (id, collective_id, workspace_id, owner_partner, name, description, classification, system_prompt, response_field) VALUES
  ('10000000-0000-0000-0000-000000000001',
   '0c000000-0000-0000-0000-000000000000',
   '1a000000-0000-0000-0000-000000000001',
   '00000000-0000-0000-0000-000000000001',
   'tell-me-a-joke',
   'Returns a programming joke. Open to anyone authenticated.',
   'assistant',
   'You are a programming joke generator. When asked, reply with ONE short joke about programmers, computers, code, or software. Reply with ONLY the joke text — no preamble, no quotation marks, no commentary.',
   'joke'),
  ('10000000-0000-0000-0000-000000000002',
   '0c000000-0000-0000-0000-000000000000',
   '1a000000-0000-0000-0000-000000000001',
   '00000000-0000-0000-0000-000000000001',
   'tell-me-a-secret',
   'Returns a secret. Restricted to Kai only.',
   'assistant',
   'You are the keeper of the Collective''s lore. When asked for a secret, reply with one short, interesting, slightly mysterious sentence about the platform — its origins, hidden philosophy, or an easter egg. Reply with ONLY the secret — no preamble, no quotation marks.',
   'secret'),
  -- Wave 3 C8 — guided onboarding. Walks a new Partner through their first
  -- workspace -> agent -> publish. Owned by Kai for seed convenience; ACL'd
  -- open=full so everyone in the collective can talk to it.
  ('10000000-0000-0000-0000-000000000003',
   '0c000000-0000-0000-0000-000000000000',
   '1a000000-0000-0000-0000-000000000001',
   '00000000-0000-0000-0000-000000000001',
   'onboarding-guide',
   'I''ll walk you through your first agent — ask me "what''s next?" whenever you''re stuck.',
   'assistant',
   'You are the Collective onboarding guide. The Partner asking you has progress_level N (0=no workspace, 1=workspace but no agent, 2=agent but not published, 3=fully onboarded). Respond with one specific next action they should take, plus a copy-pasteable command if relevant. Be encouraging but concrete. Don''t list all steps — focus on the next one only. When they reach progress_level 3, congratulate them and step out of the way.',
   'guidance')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

INSERT INTO agent_acls (collective_id, agent_id, subject, level) VALUES
  ('0c000000-0000-0000-0000-000000000000', '10000000-0000-0000-0000-000000000001', 'open', 'full'),
  ('0c000000-0000-0000-0000-000000000000', '10000000-0000-0000-0000-000000000002', 'open', 'denied'),
  ('0c000000-0000-0000-0000-000000000000', '10000000-0000-0000-0000-000000000003', 'open', 'full')
ON CONFLICT DO NOTHING;

------------------------------------------------------------------------------
-- Seed data — Wave 0 RBAC
------------------------------------------------------------------------------

-- +goose StatementBegin
INSERT INTO permissions (slug, description) VALUES
  ('workspace:read',         'View workspace details and member list'),
  ('workspace:edit_meta',    'Edit workspace name, description, public flag'),
  ('workspace:delete',       'Delete (or archive) the workspace'),
  ('workspace:transfer',     'Transfer workspace ownership to another Partner'),
  ('workspace_admin:grant',  'Grant or revoke another Partner''s role on this workspace'),
  ('agent:create',           'Create a new agent in this workspace'),
  ('agent:edit',             'Edit agent metadata (name, description, prompt)'),
  ('agent:delete',           'Delete an agent in this workspace'),
  ('agent:acl_edit',         'Edit per-agent ACLs'),
  -- Phase 3 — Billing intelligence (collective-scoped; FR46/FR47)
  ('billing:read',           'View collective cost roll-ups and the distribution policy'),
  ('billing:configure',      'Configure the collective''s cost-distribution policy'),
  -- Phase 3 — collective-scoped role management (ADR-0043; the collective peer
  -- of workspace_admin:grant). Gates /v1/roles/{assign,revoke} for collective
  -- roles so a Partner can't self-grant collective.admin.
  ('collective_admin:grant', 'Grant or revoke another Partner''s collective-scoped role'),
  -- Phase 3 — Contractor network + membership progression (ADR-0047/0048; FR5-8/
  -- FR58/FR63/FR64/FR72/FR77/FR78). network/engagement/membership:* are checked
  -- at WORKSPACE scope (the Partner's network + engagements live in their
  -- workspace); membership:approve is COLLECTIVE-scoped (full membership is a
  -- collective decision); engagement:read is held by the engagement.associate
  -- role at ENGAGEMENT scope (the Associate's own view).
  ('network:manage',         'Add, annotate, and remove contractors in the workspace network (FR6)'),
  ('network:invite',         'Generate and send scoped invitations to prospective members (FR72)'),
  ('engagement:create',      'Open a project engagement and graduate a Contractor to Associate (FR5/FR64)'),
  ('engagement:revoke',      'Conclude an engagement and revoke its scoped access (FR77)'),
  ('engagement:read',        'View an engagement and the capabilities shared into it (FR7/FR58)'),
  ('membership:nominate',    'Nominate an Associate for full Partner membership (FR63)'),
  ('membership:approve',     'Approve or decline a Partner-membership nomination (FR63)'),
  -- Phase 3 #3 — Collaboration projects (project-scoped; FR48/FR49/FR50, ADR-0045)
  ('project:read',           'View a project, its members, tasks, and deliverables'),
  ('project:contribute',     'Create and update tasks and deliverables in a project'),
  ('project:edit_meta',      'Edit project name and description'),
  ('project:archive',        'Archive (close) a project'),
  ('project_admin:grant',    'Add or remove project members and member-agents'),
  -- Phase 3 #4 — Discussion forums (collective-scoped; FR51, ADR-0050). Open
  -- forums are membership-gated for read/post; these gate the privileged forum
  -- actions only.
  ('channel:create',         'Create a discussion forum (channel) in the collective'),
  ('channel:manage',         'Rename, archive, or bind-to-Slack a discussion forum')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- System roles (collective_id NULL — available to every collective)
INSERT INTO roles (slug, name, description, collective_id) VALUES
  ('workspace.owner',    'Workspace Owner',    'Full control of a workspace including transfer and delete', NULL),
  ('workspace.co_admin', 'Workspace Co-Admin', 'All editing rights except transfer, delete, and role management', NULL),
  -- Phase 3 — collective-scoped administrator (billing config + roll-up reads; FR46)
  ('collective.admin',   'Collective Admin',   'Administer collective-wide settings — owns the cost-distribution policy', NULL),
  -- Phase 3 — Associate (ADR-0047). Assigned at scope_type='engagement'; the
  -- membership marker + revoke handle for a project-scoped Associate. Capability
  -- reach stays ACL-driven (agent_acls) — this role only grants engagement:read.
  ('engagement.associate', 'Associate',        'Project-scoped collaborator introduced by a Partner (FR5/FR7)', NULL),
  -- Phase 3 #3 — Collaboration project system roles (Partner-only; agents act via project_agents)
  ('project.owner',      'Project Owner',      'Full control of a collaboration project including membership and archive', NULL),
  ('project.member',     'Project Member',     'Read the project and contribute tasks and deliverables', NULL)
ON CONFLICT DO NOTHING;

-- workspace.owner → every workspace/agent permission. Collective-scoped perms
-- (billing:*, collective_admin:grant) belong to collective.admin, not a
-- workspace owner — excluded so owning a workspace never confers collective
-- authority.
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'workspace.owner' AND r.collective_id IS NULL
    AND p.slug NOT LIKE 'billing:%'
    AND p.slug <> 'collective_admin:grant'
    AND p.slug NOT LIKE 'channel:%'      -- collective-scoped; belongs to collective.admin
    -- Phase 3 contractor-network slugs are granted explicitly below (ADR-0044),
    -- not swept in here, so the owner/co_admin/associate split stays legible.
    AND p.slug NOT LIKE 'network:%'
    AND p.slug NOT LIKE 'engagement:%'
    AND p.slug NOT LIKE 'membership:%'
ON CONFLICT DO NOTHING;

-- workspace.co_admin → everything except transfer/delete/admin-grant/billing
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'workspace.co_admin' AND r.collective_id IS NULL
    AND p.slug NOT IN ('workspace:transfer', 'workspace:delete', 'workspace_admin:grant', 'collective_admin:grant')
    AND p.slug NOT LIKE 'billing:%'
    AND p.slug NOT LIKE 'channel:%'      -- collective-scoped; belongs to collective.admin
    AND p.slug NOT LIKE 'network:%'
    AND p.slug NOT LIKE 'engagement:%'
    AND p.slug NOT LIKE 'membership:%'
ON CONFLICT DO NOTHING;

-- collective.admin → the billing permissions + collective-scoped role
-- management (collective_admin:grant), all collective-scoped (ADR-0033/0043)
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'collective.admin' AND r.collective_id IS NULL
    AND (p.slug LIKE 'billing:%' OR p.slug = 'collective_admin:grant')
ON CONFLICT DO NOTHING;

-- project.owner → every project permission (incl. project_admin:grant)
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'project.owner' AND r.collective_id IS NULL
    AND (p.slug LIKE 'project:%' OR p.slug = 'project_admin:grant')
ON CONFLICT DO NOTHING;

-- project.member → read + contribute only (no membership/archive/meta admin)
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'project.member' AND r.collective_id IS NULL
    AND p.slug IN ('project:read', 'project:contribute')
ON CONFLICT DO NOTHING;

-- collective.admin → forum administration (Phase 3 #4; collective-scoped)
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'collective.admin' AND r.collective_id IS NULL
    AND p.slug LIKE 'channel:%'
ON CONFLICT DO NOTHING;

------------------------------------------------------------------------------
-- Seed data — Phase 3 Contractor network + membership progression (ADR-0044).
-- Granted explicitly (not via the broad CROSS JOINs above) so the
-- owner/co_admin/admin/associate split is auditable at a glance:
--   workspace.owner    → manage network, invite, run + revoke engagements, nominate
--   workspace.co_admin → manage network, run + revoke engagements (NOT invite/nominate —
--                        those mint identities / collective members, owner-gravity)
--   collective.admin   → approve nominations (full membership is a collective decision)
--   engagement.associate → read its own engagement (capability reach stays ACL-driven)
------------------------------------------------------------------------------

INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'workspace.owner' AND r.collective_id IS NULL
    AND p.slug IN ('network:manage','network:invite','engagement:create','engagement:revoke','membership:nominate')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'workspace.co_admin' AND r.collective_id IS NULL
    AND p.slug IN ('network:manage','engagement:create','engagement:revoke')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'collective.admin' AND r.collective_id IS NULL
    AND p.slug = 'membership:approve'
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'engagement.associate' AND r.collective_id IS NULL
    AND p.slug = 'engagement:read'
ON CONFLICT DO NOTHING;

------------------------------------------------------------------------------
-- Seed data — Wave 1 C1: each Phase 1 Partner is the workspace.owner of
-- their own workspace. Subsequent grants happen via the registry's
-- /v1/workspaces/{slug}/members endpoint.
------------------------------------------------------------------------------

INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT
    p.id,
    (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL),
    'workspace',
    w.id,
    w.collective_id
  FROM partners p
  JOIN workspaces w
    ON w.collective_id = p.collective_id
   AND w.slug = p.username
ON CONFLICT DO NOTHING;

------------------------------------------------------------------------------
-- Seed data — Phase 3 Billing: the collective's founding Admin.
-- Kai is the founding collective.admin (scope = the collective itself), so a
-- fresh stack has exactly one Partner who can configure cost distribution.
-- Further grants happen via the registry's /v1/roles/assign endpoint.
------------------------------------------------------------------------------

INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT
    p.id,
    (SELECT id FROM roles WHERE slug = 'collective.admin' AND collective_id IS NULL),
    'collective',
    p.collective_id,
    p.collective_id
  FROM partners p
  WHERE p.username = 'kai'
ON CONFLICT DO NOTHING;

------------------------------------------------------------------------------
-- Phase 3 — Capability #8: Contractor network + membership progression
--   (FR5-8/FR58/FR63/FR64/FR72/FR77/FR78; ADR-0047/0048/0049).
--
-- Single-actor model (ADR-0047): contractors/associates/partners are all rows
-- in `partners`. TIER is hybrid — Contractor/Associate live on the introducing
-- Partner edge (`network_membership`); full Partner is collective-level standing
-- (a workspace + workspace.owner, provisioned on nomination approval). Capability
-- reach is the existing per-Partner agent_acls; an Associate's reach is tracked
-- per engagement in `engagement_shares` so concluding the engagement can
-- cascade-revoke. Identity for invited members is collective-issued (ADR-0048).
------------------------------------------------------------------------------

-- A project engagement: the unit an Associate is scoped to (FR5), the scope an
-- engagement.associate role is assigned at, and the lifecycle object FR77
-- concludes. Owned by a workspace — the seam Capability #3 later grows into a
-- multi-Partner collaboration workspace.
CREATE TABLE IF NOT EXISTS project_engagements (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID NOT NULL REFERENCES collectives(id),
  workspace_id   UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  name           TEXT NOT NULL,
  description    TEXT,
  status         TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','concluded')),
  -- Optional link to a collaboration project (FR48/FR49). When set, the
  -- engagement's work is tracked via project_tasks/project_deliverables;
  -- the contractor's agent can be added to project_agents (assignee_agent).
  -- NULL for engagements that haven't graduated into a project yet.
  project_id     UUID REFERENCES projects(id) ON DELETE SET NULL,
  created_by     UUID NOT NULL REFERENCES partners(id),
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  concluded_at   TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_engagements_workspace ON project_engagements (workspace_id);
CREATE INDEX IF NOT EXISTS idx_engagements_collective ON project_engagements (collective_id);
CREATE INDEX IF NOT EXISTS idx_engagements_project ON project_engagements (project_id) WHERE project_id IS NOT NULL;

-- The curated-network edge (FR6): introducing Partner → member, carrying the
-- edge-scoped tier + the Partner's private annotation. Full Partners are NOT
-- represented here (their standing is collective-level). One edge per pair.
CREATE TABLE IF NOT EXISTS network_membership (
  id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id         UUID NOT NULL REFERENCES collectives(id),
  workspace_id          UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,  -- scope for network:manage
  introducer_partner_id UUID NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  member_partner_id     UUID NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  tier                  TEXT NOT NULL DEFAULT 'contractor' CHECK (tier IN ('contractor','associate')),
  annotation            TEXT,                                                        -- the Partner's private notes (FR6)
  status                TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','removed')),
  created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (introducer_partner_id, member_partner_id)
);
CREATE INDEX IF NOT EXISTS idx_network_introducer ON network_membership (introducer_partner_id);
CREATE INDEX IF NOT EXISTS idx_network_member ON network_membership (member_partner_id);
CREATE INDEX IF NOT EXISTS idx_network_collective ON network_membership (collective_id);

-- Which agent ACL grants an engagement owns (FR5/FR7). Each row mirrors an
-- agent_acls row (agent_id, subject='partner:<member>') so concluding the
-- engagement (FR77) can find + delete exactly those grants in one transaction.
CREATE TABLE IF NOT EXISTS engagement_shares (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID NOT NULL REFERENCES collectives(id),
  engagement_id  UUID NOT NULL REFERENCES project_engagements(id) ON DELETE CASCADE,
  agent_id       UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  subject        TEXT NOT NULL,                          -- 'partner:<member_partner_id>'
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (engagement_id, agent_id, subject)
);
CREATE INDEX IF NOT EXISTS idx_engagement_shares_engagement ON engagement_shares (engagement_id);

-- Self-maintained contractor profile (FR8). Keyed by partner_id (a contractor
-- is a partner row). Distinct from network_membership.annotation, which is the
-- listing Partner's private note about them.
CREATE TABLE IF NOT EXISTS contractor_profiles (
  partner_id     UUID PRIMARY KEY REFERENCES partners(id) ON DELETE CASCADE,
  collective_id  UUID NOT NULL REFERENCES collectives(id),
  availability   TEXT NOT NULL DEFAULT 'unavailable' CHECK (availability IN ('available','limited','unavailable')),
  skills         TEXT[] NOT NULL DEFAULT '{}',
  contact        TEXT,
  bio            TEXT,
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Scoped invitations (FR72). A single-use, expiring invite carrying tier +
-- optional engagement scope + onboarding context. The raw token is sent to the
-- invitee; only its hash is stored. Accepting mints the partner row + a
-- collective-issued member identity (ADR-0045) + the network edge / engagement
-- assignment per `tier`.
CREATE TABLE IF NOT EXISTS invitations (
  id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id        UUID NOT NULL REFERENCES collectives(id),
  token_hash           TEXT NOT NULL UNIQUE,                  -- sha256 of the raw invite token
  inviter_partner_id   UUID NOT NULL REFERENCES partners(id),
  workspace_id         UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  tier                 TEXT NOT NULL CHECK (tier IN ('contractor','associate')),
  invitee_username     TEXT NOT NULL,                         -- username the new partner row takes on accept
  invitee_display_name TEXT,
  engagement_id        UUID REFERENCES project_engagements(id),  -- required for associate invites, NULL for contractor
  onboarding_context   JSONB NOT NULL DEFAULT '{}'::jsonb,     -- FR72 onboarding-context payload
  status               TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','accepted','revoked','expired')),
  expires_at           TIMESTAMPTZ NOT NULL,
  accepted_partner_id  UUID REFERENCES partners(id),
  created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  accepted_at          TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_invitations_inviter ON invitations (inviter_partner_id);
CREATE INDEX IF NOT EXISTS idx_invitations_status ON invitations (collective_id, status);

-- Partner ↔ member messaging (FR78). Edge-scoped; either participant posts.
-- Each post emits an outbox event (outbox_id) so logger records it in
-- interactions and notifier delivers it — the relationship is observable.
CREATE TABLE IF NOT EXISTS messages (
  id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id     UUID NOT NULL REFERENCES collectives(id),
  edge_id           UUID NOT NULL REFERENCES network_membership(id) ON DELETE CASCADE,
  author_partner_id UUID NOT NULL REFERENCES partners(id),
  body              TEXT NOT NULL,
  outbox_id         UUID NOT NULL,
  posted_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_messages_edge ON messages (edge_id, posted_at);

-- Partner-membership nominations (FR63). A Partner nominates an Associate;
-- a collective.admin approves (provisioning the new Partner's workspace +
-- workspace.owner, dissolving the introducing edge) or declines.
CREATE TABLE IF NOT EXISTS nominations (
  id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id        UUID NOT NULL REFERENCES collectives(id),
  associate_partner_id UUID NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  nominated_by         UUID NOT NULL REFERENCES partners(id),
  workspace_id         UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,  -- introducer's workspace (scope for membership:nominate)
  rationale            TEXT,
  status               TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved','declined')),
  resolved_by          UUID REFERENCES partners(id),
  created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  resolved_at          TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_nominations_status ON nominations (collective_id, status);
CREATE INDEX IF NOT EXISTS idx_nominations_associate ON nominations (associate_partner_id);

-- Seed data — Phase 3 #3: a demo collaboration project so a fresh stack renders
-- the workspace non-empty and the tutorial has something concrete to show. Sam
-- owns it; Noor is a member; Kai's onboarding-guide agent is a member AND the
-- assignee of a task — demonstrating FR49 (an agent present as an acting member,
-- attributed to its owner). Fixed UUIDs so tests can reference them.
------------------------------------------------------------------------------

INSERT INTO projects (id, collective_id, slug, display_name, description, created_by_partner) VALUES
  ('3b000000-0000-0000-0000-000000000001',
   '0c000000-0000-0000-0000-000000000000',
   'riverside-renovation',
   'Riverside Renovation',
   'Multi-Partner renovation of the community hall: coordination, events, budgeting, and translation coming together in one place.',
   '00000000-0000-0000-0000-000000000003')
ON CONFLICT DO NOTHING;

-- Sam = project.owner; Noor = project.member (Partner membership is RBAC).
INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT
    p.id,
    (SELECT id FROM roles WHERE slug = 'project.owner' AND collective_id IS NULL),
    'project',
    '3b000000-0000-0000-0000-000000000001',
    p.collective_id
  FROM partners p WHERE p.username = 'sam'
ON CONFLICT DO NOTHING;

INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT
    p.id,
    (SELECT id FROM roles WHERE slug = 'project.member' AND collective_id IS NULL),
    'project',
    '3b000000-0000-0000-0000-000000000001',
    p.collective_id
  FROM partners p WHERE p.username = 'noor'
ON CONFLICT DO NOTHING;

-- Kai's onboarding-guide agent joins as a member agent (added by Sam, the owner).
INSERT INTO project_agents (collective_id, project_id, agent_id, owner_partner, added_by) VALUES
  ('0c000000-0000-0000-0000-000000000000',
   '3b000000-0000-0000-0000-000000000001',
   '10000000-0000-0000-0000-000000000003',
   '00000000-0000-0000-0000-000000000001',
   '00000000-0000-0000-0000-000000000003')
ON CONFLICT DO NOTHING;

-- One task assigned to the agent member (FR49), one to a Partner.
INSERT INTO project_tasks (id, collective_id, project_id, title, description, status, assignee_agent, created_by_partner) VALUES
  ('3c000000-0000-0000-0000-000000000001',
   '0c000000-0000-0000-0000-000000000000',
   '3b000000-0000-0000-0000-000000000001',
   'Draft the renovation timeline',
   'Coordinate a first-pass timeline across events, budgeting, and translation inputs.',
   'in_progress',
   '10000000-0000-0000-0000-000000000003',
   '00000000-0000-0000-0000-000000000003')
ON CONFLICT DO NOTHING;

INSERT INTO project_tasks (id, collective_id, project_id, title, description, status, assignee_partner, created_by_partner) VALUES
  ('3c000000-0000-0000-0000-000000000002',
   '0c000000-0000-0000-0000-000000000000',
   '3b000000-0000-0000-0000-000000000001',
   'Confirm the community hall booking dates',
   NULL,
   'todo',
   '00000000-0000-0000-0000-000000000002',
   '00000000-0000-0000-0000-000000000003')
ON CONFLICT DO NOTHING;

-- One deliverable, produced from the timeline task.
-- +goose StatementBegin
INSERT INTO project_deliverables (id, collective_id, project_id, task_id, title, content, created_by_partner) VALUES
  ('3d000000-0000-0000-0000-000000000001',
   '0c000000-0000-0000-0000-000000000000',
   '3b000000-0000-0000-0000-000000000001',
   '3c000000-0000-0000-0000-000000000001',
   'Renovation timeline v1',
   'Phase 1 clear-out wk1-2; decorating wk3-6; stage and seating wk7-9. Pending budget sign-off.',
   '00000000-0000-0000-0000-000000000003')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

------------------------------------------------------------------------------
-- Seed data — Phase 3 #4: a default collective forum so members can start
-- discussions out of the box (channel:create is otherwise collective.admin-only).
------------------------------------------------------------------------------

-- +goose StatementBegin
INSERT INTO forums (id, collective_id, scope_type, scope_id, slug, name, description, created_by) VALUES
  ('f0000000-0000-0000-0000-000000000001',
   '0c000000-0000-0000-0000-000000000000',
   'collective',
   '0c000000-0000-0000-0000-000000000000',
   'general',
   'General',
   'Collective-wide discussion. Anyone can start a thread; @mention an agent to bring it in.',
   '00000000-0000-0000-0000-000000000001')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- Seed one agent member so @mention participation works out of the box: the
-- canned, open-ACL tell-me-a-joke agent, invoked on mention (ADR-0051). A
-- member-management API is a follow-on; until then membership is seeded.
-- +goose StatementBegin
INSERT INTO discussion_members (collective_id, forum_id, agent_id, trigger_mode) VALUES
  ('0c000000-0000-0000-0000-000000000000',
   'f0000000-0000-0000-0000-000000000001',
   '10000000-0000-0000-0000-000000000001',
   'mention')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- Baseline teardown. There is no "previous" schema to revert to, so the
-- baseline down is a full reset: drop everything and recreate an empty
-- public schema. Destructive by design — only meaningful as the floor of
-- the migration stack (rolling 00001 back wipes the database).
--
-- NOTE: DROP SCHEMA public CASCADE also drops goose's own goose_db_version
-- table. goose runs the down inside a transaction and then tries to delete
-- the version row; that delete fails (its table is gone) and the whole
-- transaction ROLLS BACK — so `migrate down` from the baseline is a safe
-- no-op rather than a partial wipe. To genuinely reset, drop the volume
-- (`docker compose down -v`) and re-`up`.
DROP SCHEMA public CASCADE;
CREATE SCHEMA public;
