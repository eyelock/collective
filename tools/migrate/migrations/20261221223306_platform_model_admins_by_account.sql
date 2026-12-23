-- +goose Up
-- ADR-0150 decisions 2 and 3, as amended: a platform model-admin grant belongs
-- to one account in one collective (collective_id + partner_id), and no
-- migration grants the role. The first grant is an explicit operator command
-- (provision-partner platform-admin).

ALTER TABLE platform_model_admins
  ADD COLUMN collective_id UUID,
  ADD COLUMN partner_id    UUID;

-- The untouched bootstrap seed from 20260702100852.
DELETE FROM platform_model_admins WHERE username = 'kai' AND granted_by = '';

-- A grant held only a username, so it is carried over only when exactly one
-- partner has that username. Any other grant cannot be matched to one account
-- and is dropped; grant it again with the operator command.
UPDATE platform_model_admins a
   SET collective_id = p.collective_id,
       partner_id    = p.id
  FROM partners p
 WHERE p.username = a.username
   AND (SELECT count(*) FROM partners q WHERE q.username = a.username) = 1;
DELETE FROM platform_model_admins WHERE partner_id IS NULL;

ALTER TABLE platform_model_admins
  ALTER COLUMN collective_id SET NOT NULL,
  ALTER COLUMN partner_id    SET NOT NULL,
  DROP COLUMN username,
  ADD CONSTRAINT platform_model_admins_account_key UNIQUE (collective_id, partner_id),
  ADD CONSTRAINT platform_model_admins_account_fkey
    FOREIGN KEY (collective_id, partner_id)
    REFERENCES partners (collective_id, id) ON DELETE CASCADE;

-- +goose Down
ALTER TABLE platform_model_admins ADD COLUMN username TEXT;
UPDATE platform_model_admins a SET username = p.username FROM partners p WHERE p.id = a.partner_id;
-- The old shape allows one grant per username: keep the oldest.
DELETE FROM platform_model_admins a
 USING platform_model_admins b
 WHERE a.username = b.username AND (a.granted_at, a.id) > (b.granted_at, b.id);
ALTER TABLE platform_model_admins
  ALTER COLUMN username SET NOT NULL,
  DROP CONSTRAINT platform_model_admins_account_fkey,
  DROP CONSTRAINT platform_model_admins_account_key,
  DROP COLUMN collective_id,
  DROP COLUMN partner_id,
  ADD CONSTRAINT platform_model_admins_username_key UNIQUE (username);
