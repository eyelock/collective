-- ADR-0135 §4 — an integration identity is "I am <addr> in THIS workspace", so
-- uniqueness is per-integration. The original (collective, adapter, address) key
-- collapsed two integrations on the same workspace onto one row; this corrects the
-- Slice-2 migration (20260626142242) that left that key intact. NULLS NOT DISTINCT
-- keeps a single NULL-integration row per address for non-workspace adapters (email).

-- +goose Up
ALTER TABLE identity_links
  DROP CONSTRAINT identity_links_collective_id_adapter_address_key;

ALTER TABLE identity_links
  ADD CONSTRAINT identity_links_collective_adapter_address_integration_key
  UNIQUE NULLS NOT DISTINCT (collective_id, adapter, address, integration_id);

-- +goose Down
-- Lossy if a member has the same address on two integrations — re-adding the
-- 3-col key will fail until such duplicates are removed.
ALTER TABLE identity_links
  DROP CONSTRAINT identity_links_collective_adapter_address_integration_key;

ALTER TABLE identity_links
  ADD CONSTRAINT identity_links_collective_id_adapter_address_key
  UNIQUE (collective_id, adapter, address);
