-- +goose Up
CREATE TYPE member_offboard_action AS ENUM ('deactivated', 'reactivated', 'purged');
CREATE TYPE member_deactivation_reason AS ENUM (
    'voluntary_departure',
    'misconduct',
    'inactivity',
    'gdpr_request',
    'other'
);

CREATE TABLE member_status_changes (
    id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    collective_id   UUID        NOT NULL REFERENCES collectives(id),
    target_partner  UUID        NOT NULL,
    actor_partner   UUID        NOT NULL,
    action          member_offboard_action     NOT NULL,
    reason_category member_deactivation_reason,
    reason_note     TEXT,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX member_status_changes_target ON member_status_changes (collective_id, target_partner);
CREATE INDEX member_status_changes_actor  ON member_status_changes (collective_id, actor_partner);
CREATE INDEX member_status_changes_time   ON member_status_changes (collective_id, occurred_at DESC);

-- +goose Down
DROP TABLE member_status_changes;
DROP TYPE member_deactivation_reason;
DROP TYPE member_offboard_action;
