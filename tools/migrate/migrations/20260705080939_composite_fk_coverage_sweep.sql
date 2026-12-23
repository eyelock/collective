-- +goose Up
-- ADR-0067 coverage sweep: extend the composite (collective_id, id) FK net to
-- tenant-scoped tables added AFTER 20260529123242_composite_fk_tenant_net.sql
-- (Skills IDE, integrations/marketplace, forum participants, per-collective
-- config singletons). Same mechanics as the original migration: plain
-- transactional ADD CONSTRAINT (validates immediately, dev data volume is
-- trivial), ON DELETE behaviour preserved verbatim, MATCH SIMPLE default
-- preserves today's optional-FK semantics. Body sourced from live-schema
-- introspection (information_schema/pg_catalog) against a migrated dev DB,
-- 2026-07-05 -- not from re-reading migration files.
--
-- Two referenced parents (integrations, skills) did not exist at the time of
-- the original migration and lack the UNIQUE(collective_id, id) covering
-- index every composite-FK parent needs -- added here first.
--
-- Deferred (same reasoning as ADR-0067's agent_skills/plugin_skills/
-- channel_deliveries exception): skill_gold_targets. It links to
-- skill_gold_enrollment (itself tenant-scoped) but carries no collective_id
-- of its own -- hardening it needs a NOT NULL collective_id column its
-- writer (services/registry, skill-gold enrollment path) must populate,
-- an app change out of scope for a schema-only migration.

-- 1. new parent UNIQUE(collective_id, id) targets
ALTER TABLE integrations ADD CONSTRAINT integrations_cid_id_key UNIQUE (collective_id, id);
ALTER TABLE skills ADD CONSTRAINT skills_cid_id_key UNIQUE (collective_id, id);

-- 2. composite FK rewrites (ON DELETE preserved)
ALTER TABLE collective_eval_settings DROP CONSTRAINT collective_eval_settings_updated_by_fkey;
ALTER TABLE collective_eval_settings ADD CONSTRAINT collective_eval_settings_updated_by_fkey FOREIGN KEY (collective_id, updated_by) REFERENCES partners (collective_id, id) ON DELETE SET NULL;
ALTER TABLE collective_llm_defaults DROP CONSTRAINT collective_llm_defaults_updated_by_fkey;
ALTER TABLE collective_llm_defaults ADD CONSTRAINT collective_llm_defaults_updated_by_fkey FOREIGN KEY (collective_id, updated_by) REFERENCES partners (collective_id, id);
ALTER TABLE delivery_routes DROP CONSTRAINT delivery_routes_integration_id_fkey;
ALTER TABLE delivery_routes ADD CONSTRAINT delivery_routes_integration_id_fkey FOREIGN KEY (collective_id, integration_id) REFERENCES integrations (collective_id, id);
ALTER TABLE discussion_bindings DROP CONSTRAINT discussion_bindings_partner_integration_id_fkey;
ALTER TABLE discussion_bindings ADD CONSTRAINT discussion_bindings_partner_integration_id_fkey FOREIGN KEY (collective_id, partner_integration_id) REFERENCES integrations (collective_id, id);
ALTER TABLE discussion_participants DROP CONSTRAINT discussion_participants_added_by_fkey;
ALTER TABLE discussion_participants ADD CONSTRAINT discussion_participants_added_by_fkey FOREIGN KEY (collective_id, added_by) REFERENCES partners (collective_id, id);
ALTER TABLE discussion_participants DROP CONSTRAINT discussion_participants_discussion_id_fkey;
ALTER TABLE discussion_participants ADD CONSTRAINT discussion_participants_discussion_id_fkey FOREIGN KEY (collective_id, discussion_id) REFERENCES discussions (collective_id, id) ON DELETE CASCADE;
ALTER TABLE discussion_participants DROP CONSTRAINT discussion_participants_partner_id_fkey;
ALTER TABLE discussion_participants ADD CONSTRAINT discussion_participants_partner_id_fkey FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id);
ALTER TABLE forums DROP CONSTRAINT forums_archived_by_fkey;
ALTER TABLE forums ADD CONSTRAINT forums_archived_by_fkey FOREIGN KEY (collective_id, archived_by) REFERENCES partners (collective_id, id);
ALTER TABLE identity_links DROP CONSTRAINT identity_links_integration_id_fkey;
ALTER TABLE identity_links ADD CONSTRAINT identity_links_integration_id_fkey FOREIGN KEY (collective_id, integration_id) REFERENCES integrations (collective_id, id) ON DELETE SET NULL;
ALTER TABLE integrations DROP CONSTRAINT partner_integrations_partner_id_fkey;
ALTER TABLE integrations ADD CONSTRAINT partner_integrations_partner_id_fkey FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id);
ALTER TABLE integrations DROP CONSTRAINT partner_integrations_workspace_id_fkey;
ALTER TABLE integrations ADD CONSTRAINT partner_integrations_workspace_id_fkey FOREIGN KEY (collective_id, workspace_id) REFERENCES workspaces (collective_id, id);
ALTER TABLE llm_usage DROP CONSTRAINT llm_usage_skill_id_fkey;
ALTER TABLE llm_usage ADD CONSTRAINT llm_usage_skill_id_fkey FOREIGN KEY (collective_id, skill_id) REFERENCES skills (collective_id, id) ON DELETE SET NULL;
ALTER TABLE partner_preferences DROP CONSTRAINT partner_preferences_partner_id_fkey;
ALTER TABLE partner_preferences ADD CONSTRAINT partner_preferences_partner_id_fkey FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id) ON DELETE CASCADE;
ALTER TABLE skill_evals DROP CONSTRAINT skill_evals_run_by_fkey;
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_run_by_fkey FOREIGN KEY (collective_id, run_by) REFERENCES partners (collective_id, id) ON DELETE SET NULL;
ALTER TABLE skill_evals DROP CONSTRAINT skill_evals_skill_id_fkey;
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_skill_id_fkey FOREIGN KEY (collective_id, skill_id) REFERENCES skills (collective_id, id) ON DELETE CASCADE;
ALTER TABLE skill_gold_enrollment DROP CONSTRAINT skill_gold_enrollment_enrolled_by_fkey;
ALTER TABLE skill_gold_enrollment ADD CONSTRAINT skill_gold_enrollment_enrolled_by_fkey FOREIGN KEY (collective_id, enrolled_by) REFERENCES partners (collective_id, id) ON DELETE CASCADE;
ALTER TABLE skill_gold_enrollment DROP CONSTRAINT skill_gold_enrollment_skill_id_fkey;
ALTER TABLE skill_gold_enrollment ADD CONSTRAINT skill_gold_enrollment_skill_id_fkey FOREIGN KEY (collective_id, skill_id) REFERENCES skills (collective_id, id) ON DELETE CASCADE;
ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_decided_by_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_decided_by_fkey FOREIGN KEY (collective_id, decided_by) REFERENCES partners (collective_id, id) ON DELETE SET NULL;
ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_dest_plugin_id_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_dest_plugin_id_fkey FOREIGN KEY (collective_id, dest_plugin_id) REFERENCES plugins (collective_id, id) ON DELETE CASCADE;
ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_installed_skill_id_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_installed_skill_id_fkey FOREIGN KEY (collective_id, installed_skill_id) REFERENCES skills (collective_id, id) ON DELETE SET NULL;
ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_requester_id_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_requester_id_fkey FOREIGN KEY (collective_id, requester_id) REFERENCES partners (collective_id, id) ON DELETE CASCADE;
ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_source_skill_id_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_source_skill_id_fkey FOREIGN KEY (collective_id, source_skill_id) REFERENCES skills (collective_id, id) ON DELETE CASCADE;
ALTER TABLE skill_security_scans DROP CONSTRAINT skill_security_scans_run_by_fkey;
ALTER TABLE skill_security_scans ADD CONSTRAINT skill_security_scans_run_by_fkey FOREIGN KEY (collective_id, run_by) REFERENCES partners (collective_id, id) ON DELETE SET NULL;
ALTER TABLE skill_security_scans DROP CONSTRAINT skill_security_scans_skill_id_fkey;
ALTER TABLE skill_security_scans ADD CONSTRAINT skill_security_scans_skill_id_fkey FOREIGN KEY (collective_id, skill_id) REFERENCES skills (collective_id, id) ON DELETE CASCADE;
ALTER TABLE skills DROP CONSTRAINT skills_imported_from_skill_id_fkey;
ALTER TABLE skills ADD CONSTRAINT skills_imported_from_skill_id_fkey FOREIGN KEY (collective_id, imported_from_skill_id) REFERENCES skills (collective_id, id) ON DELETE SET NULL;
ALTER TABLE stores DROP CONSTRAINT stores_partner_integration_id_fkey;
ALTER TABLE stores ADD CONSTRAINT stores_partner_integration_id_fkey FOREIGN KEY (collective_id, partner_integration_id) REFERENCES integrations (collective_id, id);
ALTER TABLE task_bindings DROP CONSTRAINT task_bindings_partner_integration_id_fkey;
ALTER TABLE task_bindings ADD CONSTRAINT task_bindings_partner_integration_id_fkey FOREIGN KEY (collective_id, partner_integration_id) REFERENCES integrations (collective_id, id);

-- +goose Down

ALTER TABLE collective_eval_settings DROP CONSTRAINT collective_eval_settings_updated_by_fkey;
ALTER TABLE collective_eval_settings ADD CONSTRAINT collective_eval_settings_updated_by_fkey FOREIGN KEY (updated_by) REFERENCES partners (id) ON DELETE SET NULL;
ALTER TABLE collective_llm_defaults DROP CONSTRAINT collective_llm_defaults_updated_by_fkey;
ALTER TABLE collective_llm_defaults ADD CONSTRAINT collective_llm_defaults_updated_by_fkey FOREIGN KEY (updated_by) REFERENCES partners (id);
ALTER TABLE delivery_routes DROP CONSTRAINT delivery_routes_integration_id_fkey;
ALTER TABLE delivery_routes ADD CONSTRAINT delivery_routes_integration_id_fkey FOREIGN KEY (integration_id) REFERENCES integrations (id);
ALTER TABLE discussion_bindings DROP CONSTRAINT discussion_bindings_partner_integration_id_fkey;
ALTER TABLE discussion_bindings ADD CONSTRAINT discussion_bindings_partner_integration_id_fkey FOREIGN KEY (partner_integration_id) REFERENCES integrations (id);
ALTER TABLE discussion_participants DROP CONSTRAINT discussion_participants_added_by_fkey;
ALTER TABLE discussion_participants ADD CONSTRAINT discussion_participants_added_by_fkey FOREIGN KEY (added_by) REFERENCES partners (id);
ALTER TABLE discussion_participants DROP CONSTRAINT discussion_participants_discussion_id_fkey;
ALTER TABLE discussion_participants ADD CONSTRAINT discussion_participants_discussion_id_fkey FOREIGN KEY (discussion_id) REFERENCES discussions (id) ON DELETE CASCADE;
ALTER TABLE discussion_participants DROP CONSTRAINT discussion_participants_partner_id_fkey;
ALTER TABLE discussion_participants ADD CONSTRAINT discussion_participants_partner_id_fkey FOREIGN KEY (partner_id) REFERENCES partners (id);
ALTER TABLE forums DROP CONSTRAINT forums_archived_by_fkey;
ALTER TABLE forums ADD CONSTRAINT forums_archived_by_fkey FOREIGN KEY (archived_by) REFERENCES partners (id);
ALTER TABLE identity_links DROP CONSTRAINT identity_links_integration_id_fkey;
ALTER TABLE identity_links ADD CONSTRAINT identity_links_integration_id_fkey FOREIGN KEY (integration_id) REFERENCES integrations (id) ON DELETE SET NULL;
ALTER TABLE integrations DROP CONSTRAINT partner_integrations_partner_id_fkey;
ALTER TABLE integrations ADD CONSTRAINT partner_integrations_partner_id_fkey FOREIGN KEY (partner_id) REFERENCES partners (id);
ALTER TABLE integrations DROP CONSTRAINT partner_integrations_workspace_id_fkey;
ALTER TABLE integrations ADD CONSTRAINT partner_integrations_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES workspaces (id);
ALTER TABLE llm_usage DROP CONSTRAINT llm_usage_skill_id_fkey;
ALTER TABLE llm_usage ADD CONSTRAINT llm_usage_skill_id_fkey FOREIGN KEY (skill_id) REFERENCES skills (id) ON DELETE SET NULL;
ALTER TABLE partner_preferences DROP CONSTRAINT partner_preferences_partner_id_fkey;
ALTER TABLE partner_preferences ADD CONSTRAINT partner_preferences_partner_id_fkey FOREIGN KEY (partner_id) REFERENCES partners (id) ON DELETE CASCADE;
ALTER TABLE skill_evals DROP CONSTRAINT skill_evals_run_by_fkey;
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_run_by_fkey FOREIGN KEY (run_by) REFERENCES partners (id) ON DELETE SET NULL;
ALTER TABLE skill_evals DROP CONSTRAINT skill_evals_skill_id_fkey;
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_skill_id_fkey FOREIGN KEY (skill_id) REFERENCES skills (id) ON DELETE CASCADE;
ALTER TABLE skill_gold_enrollment DROP CONSTRAINT skill_gold_enrollment_enrolled_by_fkey;
ALTER TABLE skill_gold_enrollment ADD CONSTRAINT skill_gold_enrollment_enrolled_by_fkey FOREIGN KEY (enrolled_by) REFERENCES partners (id) ON DELETE CASCADE;
ALTER TABLE skill_gold_enrollment DROP CONSTRAINT skill_gold_enrollment_skill_id_fkey;
ALTER TABLE skill_gold_enrollment ADD CONSTRAINT skill_gold_enrollment_skill_id_fkey FOREIGN KEY (skill_id) REFERENCES skills (id) ON DELETE CASCADE;
ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_decided_by_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_decided_by_fkey FOREIGN KEY (decided_by) REFERENCES partners (id) ON DELETE SET NULL;
ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_dest_plugin_id_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_dest_plugin_id_fkey FOREIGN KEY (dest_plugin_id) REFERENCES plugins (id) ON DELETE CASCADE;
ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_installed_skill_id_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_installed_skill_id_fkey FOREIGN KEY (installed_skill_id) REFERENCES skills (id) ON DELETE SET NULL;
ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_requester_id_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_requester_id_fkey FOREIGN KEY (requester_id) REFERENCES partners (id) ON DELETE CASCADE;
ALTER TABLE skill_install_requests DROP CONSTRAINT skill_install_requests_source_skill_id_fkey;
ALTER TABLE skill_install_requests ADD CONSTRAINT skill_install_requests_source_skill_id_fkey FOREIGN KEY (source_skill_id) REFERENCES skills (id) ON DELETE CASCADE;
ALTER TABLE skill_security_scans DROP CONSTRAINT skill_security_scans_run_by_fkey;
ALTER TABLE skill_security_scans ADD CONSTRAINT skill_security_scans_run_by_fkey FOREIGN KEY (run_by) REFERENCES partners (id) ON DELETE SET NULL;
ALTER TABLE skill_security_scans DROP CONSTRAINT skill_security_scans_skill_id_fkey;
ALTER TABLE skill_security_scans ADD CONSTRAINT skill_security_scans_skill_id_fkey FOREIGN KEY (skill_id) REFERENCES skills (id) ON DELETE CASCADE;
ALTER TABLE skills DROP CONSTRAINT skills_imported_from_skill_id_fkey;
ALTER TABLE skills ADD CONSTRAINT skills_imported_from_skill_id_fkey FOREIGN KEY (imported_from_skill_id) REFERENCES skills (id) ON DELETE SET NULL;
ALTER TABLE stores DROP CONSTRAINT stores_partner_integration_id_fkey;
ALTER TABLE stores ADD CONSTRAINT stores_partner_integration_id_fkey FOREIGN KEY (partner_integration_id) REFERENCES integrations (id);
ALTER TABLE task_bindings DROP CONSTRAINT task_bindings_partner_integration_id_fkey;
ALTER TABLE task_bindings ADD CONSTRAINT task_bindings_partner_integration_id_fkey FOREIGN KEY (partner_integration_id) REFERENCES integrations (id);

ALTER TABLE integrations DROP CONSTRAINT integrations_cid_id_key;
ALTER TABLE skills DROP CONSTRAINT skills_cid_id_key;
