-- +goose Up
-- Keycloak's durable datastore (ADR-0123). The schema must exist before Keycloak
-- (Liquibase) connects with KC_DB_SCHEMA=keycloak — it populates tables here but
-- does not create the schema itself.
--
-- ADR-0163 S2 note: the three-layer PROD split moves Keycloak onto its OWN
-- `keycloak` database (infra-layer compose points KC_DB_URL there, no
-- KC_DB_SCHEMA), so the split box never uses this schema. But this migration is
-- GLOBAL — it also runs against the dev/CI stack (docker-compose.yml) and any
-- pre-split box, where Keycloak still rides the `collective` DB under
-- KC_DB_SCHEMA=keycloak. Neutering it there breaks Keycloak. So the schema
-- creation STAYS; on a split channel database (collective_prod/collective_edge)
-- it just leaves an empty, unused schema. Fully retiring this — neutering the
-- migration AND moving the dev stack's Keycloak to its own DB — is a deliberate
-- follow-up, not part of the S2 compose split.
--
-- Owned by whoever migrates (the `collective` role wherever this schema is
-- used): naming that role would stop a channel's own owner role, which is not a
-- member of it, from migrating an empty database.
CREATE SCHEMA IF NOT EXISTS keycloak;

-- +goose Down
-- Intentionally a no-op. Dropping this schema would destroy every member's
-- login + credentials (ADR-0121). Migrations are forward-only in prod
-- (ADR-0046/0076); never make losing the identity store a one-command mistake.
-- A genuine teardown is a deliberate manual `DROP SCHEMA keycloak CASCADE`.
SELECT 1;
