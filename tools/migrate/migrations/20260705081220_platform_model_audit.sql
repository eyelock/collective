-- +goose Up
-- ADR-0164 — an append-only audit trail for platform-scoped LLM catalogue and
-- platform-model-admin mutations. Closes the gap ADR-0150 (§Consequences, "No
-- audit trail beyond granted_by/granted_at") and ADR-0151 (§Consequences, "No
-- audit trail for who set the platform default") both explicitly deferred.
--
-- These are the cross-collective-sensitive operations, all gated by the
-- platform-model-admin role (ADR-0150) — retire/un-retire/replace/add a model,
-- set the platform-default model, and grant/revoke the role itself. Unlike a
-- collective-scoped ACL change (ADR-0019's acl_changes, which FKs to
-- collectives/agents/partners), these have NO collective_id and NO partner_id:
-- the actor is a platform identity keyed by username, exactly like
-- platform_model_admins itself — so this is a deliberately standalone table,
-- not a row shape on acl_changes.
--
-- actor  = the platform-model-admin username that performed the action ('' only
--          if a JWT ever lacked the claim — the gate already refuses that, so
--          in practice always populated).
-- action = a stable verb: retire_model | unretire_model | set_replacement |
--          create_model | set_platform_default | grant_admin | revoke_admin.
-- target = the human-readable subject: a model id / vendor:model / grantee
--          username, depending on action.
-- before_state / after_state = ADR-0019-style JSONB snapshots of the change.

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS platform_model_audit (
  id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  actor        TEXT        NOT NULL DEFAULT '',
  action       TEXT        NOT NULL,
  target       TEXT        NOT NULL DEFAULT '',
  before_state JSONB       NOT NULL DEFAULT '{}',
  after_state  JSONB       NOT NULL DEFAULT '{}',
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_platform_model_audit_created
  ON platform_model_audit (created_at DESC);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS platform_model_audit;
-- +goose StatementEnd
