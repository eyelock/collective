-- ADR-0135 — External identities resolve at read time (Slice 1, inbound).
--
-- A discussion opened by an inbound message whose external author maps to no
-- member must record the EXTERNAL starter, not silently fall back to the forum
-- owner. The old started_by NOT NULL forced that fallback (spine_writers.go
-- `else f.CreatedBy`), so every unmapped inbound thread showed as "started by"
-- the forum's creator — misattribution, not resolution.
--
-- started_by relaxes to nullable; a started_by_external/_adapter pair preserves
-- the real external starter, resolved to a member at read time via the existing
-- per-adapter identity_links (no identity_links change here — per-integration is
-- Slice 2/outbound). Exactly one of (started_by, started_by_external) is set,
-- mirroring discussion_messages' one_author CHECK. The composite FK on
-- (collective_id, started_by) is left intact: a nullable composite FK is fine —
-- NULLs simply don't enforce.

-- +goose Up
ALTER TABLE discussions
  ALTER COLUMN started_by DROP NOT NULL,
  ADD COLUMN started_by_external         TEXT,
  ADD COLUMN started_by_external_adapter TEXT;

-- Exactly one starter: a member OR an external handle, never both, never neither.
ALTER TABLE discussions
  ADD CONSTRAINT discussions_one_starter CHECK (
    (started_by IS NOT NULL AND started_by_external IS NULL)
    OR (started_by IS NULL AND started_by_external IS NOT NULL)
  );

-- An external starter must name its adapter, so read-time resolution can key
-- identity_links and the badge can name the source.
ALTER TABLE discussions
  ADD CONSTRAINT discussions_external_starter_has_adapter CHECK (
    started_by_external IS NULL OR started_by_external_adapter IS NOT NULL
  );

-- +goose Down
ALTER TABLE discussions
  DROP CONSTRAINT IF EXISTS discussions_external_starter_has_adapter,
  DROP CONSTRAINT IF EXISTS discussions_one_starter,
  DROP COLUMN IF EXISTS started_by_external_adapter,
  DROP COLUMN IF EXISTS started_by_external;

-- Restore NOT NULL. Reversible on a fresh schema (the standard up→down proof);
-- would block only if external-started rows exist, which dev reversal won't have.
ALTER TABLE discussions
  ALTER COLUMN started_by SET NOT NULL;
