-- ADR-0135 — Tie an external identity to the specific integration it lives in.
--
-- An "integration identity" is "I am U12345 in *this* Slack workspace" — so the
-- link records WHICH bound integration it belongs to. Nullable: legacy rows and
-- non-workspace links predate it. NOTE: this migration left the old
-- UNIQUE (collective, adapter, address) in place — a mistake. ADR-0135 §4 requires
-- per-integration uniqueness; a follow-up migration corrects the key. The OUTBOUND
-- path uses integration_id to post as the member in the right workspace.

-- +goose Up
ALTER TABLE identity_links
  ADD COLUMN integration_id UUID REFERENCES integrations(id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE identity_links
  DROP COLUMN IF EXISTS integration_id;
