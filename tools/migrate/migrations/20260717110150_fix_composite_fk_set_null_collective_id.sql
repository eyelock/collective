-- Composite tenant-scoped FKs of the shape
--   FOREIGN KEY (collective_id, child_col) REFERENCES parent (collective_id, id) ON DELETE SET NULL
-- null EVERY referencing column on parent delete, per Postgres semantics for a
-- multi-column FK's referential action — including collective_id, which is
-- NOT NULL on every one of these child tables. So deleting the parent row
-- (e.g. a plugin an agent points at) currently fails outright with a NOT NULL
-- violation instead of detaching the child, on every environment (issue #528
-- surfaced one instance via e2e chapter 60; this migration fixes all 12
-- currently-live constraints sharing the fault, found via a live pg_constraint
-- sweep, not a migration-file grep — two constraints #528 originally named
-- were already superseded by later migrations and are not part of this list).
--
-- Fix: Postgres 15+ supports a column list on the referential action, so
-- ON DELETE SET NULL (child_col) nulls only the intended column and leaves
-- collective_id (and hence tenancy) untouched — the same semantics the
-- pre-composite single-column FKs had before the tenant-net composite-FK
-- migration (20260529123242) widened the referencing set.
-- +goose Up
-- +goose StatementBegin
ALTER TABLE agents DROP CONSTRAINT agents_plugin_id_fkey;
ALTER TABLE agents ADD CONSTRAINT agents_plugin_id_fkey
  FOREIGN KEY (collective_id, plugin_id) REFERENCES plugins (collective_id, id)
  ON DELETE SET NULL (plugin_id);

ALTER TABLE plugins DROP CONSTRAINT plugins_primary_agent_id_fkey;
ALTER TABLE plugins ADD CONSTRAINT plugins_primary_agent_id_fkey
  FOREIGN KEY (collective_id, primary_agent_id) REFERENCES agents (collective_id, id)
  ON DELETE SET NULL (primary_agent_id);

ALTER TABLE invitations DROP CONSTRAINT invitations_card_id_fkey;
ALTER TABLE invitations ADD CONSTRAINT invitations_card_id_fkey
  FOREIGN KEY (collective_id, card_id) REFERENCES contractor_cards (collective_id, id)
  ON DELETE SET NULL (card_id);

ALTER TABLE contractor_cards DROP CONSTRAINT contractor_cards_member_fkey;
ALTER TABLE contractor_cards ADD CONSTRAINT contractor_cards_member_fkey
  FOREIGN KEY (collective_id, member_partner_id) REFERENCES partners (collective_id, id)
  ON DELETE SET NULL (member_partner_id);

ALTER TABLE skills DROP CONSTRAINT skills_imported_from_skill_id_fkey;
ALTER TABLE skills ADD CONSTRAINT skills_imported_from_skill_id_fkey
  FOREIGN KEY (collective_id, imported_from_skill_id) REFERENCES skills (collective_id, id)
  ON DELETE SET NULL (imported_from_skill_id);

ALTER TABLE llm_usage DROP CONSTRAINT llm_usage_skill_id_fkey;
ALTER TABLE llm_usage ADD CONSTRAINT llm_usage_skill_id_fkey
  FOREIGN KEY (collective_id, skill_id) REFERENCES skills (collective_id, id)
  ON DELETE SET NULL (skill_id);

ALTER TABLE identity_links DROP CONSTRAINT identity_links_integration_id_fkey;
ALTER TABLE identity_links ADD CONSTRAINT identity_links_integration_id_fkey
  FOREIGN KEY (collective_id, integration_id) REFERENCES integrations (collective_id, id)
  ON DELETE SET NULL (integration_id);

ALTER TABLE skill_evals DROP CONSTRAINT skill_evals_run_by_fkey;
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_run_by_fkey
  FOREIGN KEY (collective_id, run_by) REFERENCES partners (collective_id, id)
  ON DELETE SET NULL (run_by);

ALTER TABLE collective_eval_settings DROP CONSTRAINT collective_eval_settings_updated_by_fkey;
ALTER TABLE collective_eval_settings ADD CONSTRAINT collective_eval_settings_updated_by_fkey
  FOREIGN KEY (collective_id, updated_by) REFERENCES partners (collective_id, id)
  ON DELETE SET NULL (updated_by);

ALTER TABLE skill_security_scans DROP CONSTRAINT skill_security_scans_run_by_fkey;
ALTER TABLE skill_security_scans ADD CONSTRAINT skill_security_scans_run_by_fkey
  FOREIGN KEY (collective_id, run_by) REFERENCES partners (collective_id, id)
  ON DELETE SET NULL (run_by);

ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_decided_by_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_decided_by_fkey
  FOREIGN KEY (collective_id, decided_by) REFERENCES partners (collective_id, id)
  ON DELETE SET NULL (decided_by);

ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_installed_skill_id_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_installed_skill_id_fkey
  FOREIGN KEY (collective_id, installed_skill_id) REFERENCES skills (collective_id, id)
  ON DELETE SET NULL (installed_skill_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agents DROP CONSTRAINT agents_plugin_id_fkey;
ALTER TABLE agents ADD CONSTRAINT agents_plugin_id_fkey
  FOREIGN KEY (collective_id, plugin_id) REFERENCES plugins (collective_id, id) ON DELETE SET NULL;

ALTER TABLE plugins DROP CONSTRAINT plugins_primary_agent_id_fkey;
ALTER TABLE plugins ADD CONSTRAINT plugins_primary_agent_id_fkey
  FOREIGN KEY (collective_id, primary_agent_id) REFERENCES agents (collective_id, id) ON DELETE SET NULL;

ALTER TABLE invitations DROP CONSTRAINT invitations_card_id_fkey;
ALTER TABLE invitations ADD CONSTRAINT invitations_card_id_fkey
  FOREIGN KEY (collective_id, card_id) REFERENCES contractor_cards (collective_id, id) ON DELETE SET NULL;

ALTER TABLE contractor_cards DROP CONSTRAINT contractor_cards_member_fkey;
ALTER TABLE contractor_cards ADD CONSTRAINT contractor_cards_member_fkey
  FOREIGN KEY (collective_id, member_partner_id) REFERENCES partners (collective_id, id) ON DELETE SET NULL;

ALTER TABLE skills DROP CONSTRAINT skills_imported_from_skill_id_fkey;
ALTER TABLE skills ADD CONSTRAINT skills_imported_from_skill_id_fkey
  FOREIGN KEY (collective_id, imported_from_skill_id) REFERENCES skills (collective_id, id) ON DELETE SET NULL;

ALTER TABLE llm_usage DROP CONSTRAINT llm_usage_skill_id_fkey;
ALTER TABLE llm_usage ADD CONSTRAINT llm_usage_skill_id_fkey
  FOREIGN KEY (collective_id, skill_id) REFERENCES skills (collective_id, id) ON DELETE SET NULL;

ALTER TABLE identity_links DROP CONSTRAINT identity_links_integration_id_fkey;
ALTER TABLE identity_links ADD CONSTRAINT identity_links_integration_id_fkey
  FOREIGN KEY (collective_id, integration_id) REFERENCES integrations (collective_id, id) ON DELETE SET NULL;

ALTER TABLE skill_evals DROP CONSTRAINT skill_evals_run_by_fkey;
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_run_by_fkey
  FOREIGN KEY (collective_id, run_by) REFERENCES partners (collective_id, id) ON DELETE SET NULL;

ALTER TABLE collective_eval_settings DROP CONSTRAINT collective_eval_settings_updated_by_fkey;
ALTER TABLE collective_eval_settings ADD CONSTRAINT collective_eval_settings_updated_by_fkey
  FOREIGN KEY (collective_id, updated_by) REFERENCES partners (collective_id, id) ON DELETE SET NULL;

ALTER TABLE skill_security_scans DROP CONSTRAINT skill_security_scans_run_by_fkey;
ALTER TABLE skill_security_scans ADD CONSTRAINT skill_security_scans_run_by_fkey
  FOREIGN KEY (collective_id, run_by) REFERENCES partners (collective_id, id) ON DELETE SET NULL;

ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_decided_by_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_decided_by_fkey
  FOREIGN KEY (collective_id, decided_by) REFERENCES partners (collective_id, id) ON DELETE SET NULL;

ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_installed_skill_id_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_installed_skill_id_fkey
  FOREIGN KEY (collective_id, installed_skill_id) REFERENCES skills (collective_id, id) ON DELETE SET NULL;
-- +goose StatementEnd
