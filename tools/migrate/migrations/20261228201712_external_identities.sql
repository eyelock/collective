-- +goose Up
-- A member's external handle counts once they have proven it is theirs, and only
-- on the integration the proof was made through. external_identities holds each
-- member's claim to a handle; external_identity_challenges holds each code or
-- line given out to prove one. integration_moves records when an integration
-- was pointed at another system: a proof does not count for what was stored
-- before a move that came ahead of the proof.
--
-- Only new tables and new rows: no existing table changes, so the previous
-- release still runs on this schema. identity_links is left as it is.

-- integration_id has no foreign key, so a proof survives the integration.
CREATE TABLE external_identities (
    id             UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    collective_id  UUID        NOT NULL REFERENCES collectives(id),
    partner_id     UUID,
    adapter        TEXT        NOT NULL CHECK (adapter IN ('slack','github','jira','email')),
    address        TEXT        NOT NULL,
    integration_id UUID,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    proven_at      TIMESTAMPTZ,
    ended_at       TIMESTAMPTZ,
    end_reason     TEXT        CHECK (end_reason IN ('unlinked','released','integration_changed','purged')),
    ended_by       UUID,
    CONSTRAINT external_identities_partner_fkey
        FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id),
    CONSTRAINT external_identities_proof_names_integration
        CHECK (proven_at IS NULL OR integration_id IS NOT NULL),
    CONSTRAINT external_identities_only_a_proof_ends
        CHECK (ended_at IS NULL OR (proven_at IS NOT NULL AND end_reason IS NOT NULL))
);

-- One member at a time holds a handle: per integration, and for email per
-- collective.
CREATE UNIQUE INDEX external_identities_held_handle_key
    ON external_identities (collective_id, integration_id, lower(address))
    WHERE proven_at IS NOT NULL AND ended_at IS NULL AND adapter <> 'email';
CREATE UNIQUE INDEX external_identities_held_email_key
    ON external_identities (collective_id, lower(address))
    WHERE proven_at IS NOT NULL AND ended_at IS NULL AND adapter = 'email';
CREATE UNIQUE INDEX external_identities_member_key
    ON external_identities (collective_id, partner_id, adapter, lower(address), integration_id)
    NULLS NOT DISTINCT
    WHERE ended_at IS NULL;
CREATE INDEX idx_external_identities_proof
    ON external_identities (integration_id, lower(address))
    WHERE proven_at IS NOT NULL;

-- The code itself is never stored. A row outlives its link, so removing and
-- adding a link does not reset any limit.
CREATE TABLE external_identity_challenges (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    collective_id UUID        NOT NULL REFERENCES collectives(id),
    partner_id    UUID        NOT NULL,
    identity_id   UUID        NOT NULL,
    adapter       TEXT        NOT NULL CHECK (adapter IN ('slack','github','jira','email')),
    address       TEXT        NOT NULL,
    method        TEXT        NOT NULL CHECK (method IN ('code','comment')),
    code_hash     TEXT        NOT NULL,
    attempts      INTEGER     NOT NULL DEFAULT 0,
    outcome       TEXT        CHECK (outcome IN ('proven','held')),
    expires_at    TIMESTAMPTZ NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT external_identity_challenges_partner_fkey
        FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id)
);

-- One row each time an integration is pointed at another system. integration_id
-- has no foreign key, so the record survives the integration.
CREATE TABLE integration_moves (
    collective_id  UUID        NOT NULL REFERENCES collectives(id),
    integration_id UUID        NOT NULL,
    moved_at       TIMESTAMPTZ NOT NULL
);
CREATE INDEX idx_integration_moves ON integration_moves (integration_id, moved_at);

-- Every member's link comes across, not yet proven. An email link names no
-- integration. A handle a member holds twice, letter case ignored, is kept once,
-- the oldest. A link whose member no longer exists, or whose adapter nothing
-- looks up, has nothing to come across to.
INSERT INTO external_identities (collective_id, partner_id, adapter, address, integration_id, created_at)
SELECT DISTINCT ON (l.collective_id, l.recipient_id, l.adapter, lower(l.address), l.integration_id)
       l.collective_id, l.recipient_id, l.adapter, l.address, l.integration_id, l.created_at
FROM (
    SELECT id, collective_id, recipient_id, adapter, address, created_at,
           CASE WHEN adapter <> 'email' THEN integration_id END AS integration_id
    FROM identity_links
    WHERE recipient_kind = 'partner' AND adapter IN ('slack','github','jira','email')
) l
JOIN partners p ON p.collective_id = l.collective_id AND p.id = l.recipient_id
ORDER BY l.collective_id, l.recipient_id, l.adapter, lower(l.address), l.integration_id, l.created_at, l.id;

-- One notice for each active member with a link to prove. It is inserted with no
-- delivery rows, so it shows in the app only.
INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
SELECT DISTINCT e.collective_id, 'partner', e.partner_id, 'external_identity_unproven', e.partner_id,
       'Handles you linked under Profile, Integration identities must be proven before they count.'
FROM external_identities e
JOIN partners p ON p.id = e.partner_id AND p.deactivated_at IS NULL
ON CONFLICT (recipient_kind, recipient_id, notification_type, subject_id) DO NOTHING;

-- +goose Down
DELETE FROM notifications WHERE notification_type = 'external_identity_unproven';
DROP TABLE integration_moves;
DROP TABLE external_identity_challenges;
DROP TABLE external_identities;
