-- +goose Up
-- ADR-0168 — a consent gate on Concierge-discovered agents. The front-door
-- /v1/chat tool loop (ADR-0061) can discover-then-invoke a Partner's agent
-- before the requester ever sees who they're about to talk to. This table
-- backs the gate: the first time a conversation (ADR-0078 grouping key) is
-- about to hand off to an agent the requester doesn't own, the concierge
-- withholds the real dispatch and a pending row is parked here instead —
-- POST /v1/concierge/confirmations/{id}/confirm replays the stored payload
-- through the same invocation path the request would have taken; /decline
-- closes it out without ever invoking the agent.
--
-- Deliberately NOT a reuse of pending_interactions (FR31 / ADR-0054): that
-- table is owner-consent (the agent owner approves inbound work, durable and
-- inbox-visible across sessions). This is requester-consent — the person who
-- asked an open question is mid-conversation, synchronously, right now — so
-- it is short-TTL and carries no notifier/cross-session visibility.
CREATE TABLE pending_agent_confirmations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    collective_id UUID NOT NULL REFERENCES collectives(id),
    conversation_id TEXT NOT NULL,
    requester_partner UUID NOT NULL REFERENCES partners(id),
    agent_id UUID NOT NULL,
    agent_name TEXT NOT NULL,
    agent_owner_username TEXT NOT NULL,
    teaser TEXT NOT NULL DEFAULT '',
    engagement_level TEXT NOT NULL DEFAULT 'assistant',
    -- request_payload is replayed verbatim on confirm (mirrors FR31's own
    -- replay-the-snapshot idiom); agent_snapshot pins the invoke config as of
    -- the moment the hand-off was proposed, same reasoning as ADR-0054 §4.
    request_payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    agent_snapshot JSONB NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'confirmed', 'declined')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    decided_at TIMESTAMPTZ,
    -- 10 minutes: long enough for a human to read a confirm card mid-chat,
    -- short enough that this never needs notifier/inbox plumbing. An expired
    -- row is simply not found by the lookup query — a fresh discovery attempt
    -- creates a new one rather than reviving a stale confirmation.
    expires_at TIMESTAMPTZ NOT NULL DEFAULT (now() + INTERVAL '10 minutes')
);

CREATE INDEX idx_pending_agent_confirmations_lookup
    ON pending_agent_confirmations (collective_id, conversation_id, agent_id, requester_partner, status);

-- +goose Down
DROP TABLE pending_agent_confirmations;
