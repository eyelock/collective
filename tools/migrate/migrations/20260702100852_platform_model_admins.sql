-- +goose Up
-- ADR-0150 — a platform-wide "model admin" role, gating who may mutate the
-- LLM catalogue (retire/un-retire/set-replacement — ADR-0149). Deliberately
-- NOT built on role_assignments: every row there carries a NOT NULL
-- collective_id and HasPermission hard-filters on exactly one collective
-- (derived from the caller's JWT) — there is no row shape in that table that
-- means "valid in every collective." A platform-wide grant needs a genuinely
-- separate table.
--
-- Keyed by username (preferred_username), not partner_id: realm-per-collective
-- (ADR-0103/0104) means the same human has a DIFFERENT partner_id in every
-- collective they belong to, with no linking row anywhere in the schema.
-- username is the one claim Keycloak issues consistently regardless of which
-- collective's realm a person logs into, so it's the only stable cross-
-- collective identity available without inventing a new login system.
--
-- Scope is deliberately narrow — this table exists only to gate LLM catalogue
-- mutation, not as a general-purpose platform-admin/superadmin primitive.

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS platform_model_admins (
  id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  username    TEXT NOT NULL UNIQUE,
  granted_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  granted_by  TEXT NOT NULL DEFAULT ''  -- '' for the bootstrap seed row below
);
-- +goose StatementEnd

-- Bootstrap: no in-app path can grant the FIRST platform model admin — nobody
-- holds the role yet to authorize it through the normal (now RBAC-gated) API,
-- the same chicken-and-egg shape as the very first collective.admin
-- (tools/provision-partner grants that one via direct SQL too). Seed kai, the
-- existing canary/primary operator persona (ADR-0099) — once seeded, kai can
-- grant further platform model admins through the admin UI.
-- +goose StatementBegin
INSERT INTO platform_model_admins (username, granted_by) VALUES ('kai', '')
ON CONFLICT (username) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS platform_model_admins;
-- +goose StatementEnd
