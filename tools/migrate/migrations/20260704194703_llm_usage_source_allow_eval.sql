-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0158 — allow source='eval' in the llm_usage ledger.
--
-- The llm_usage.source CHECK was created as ('gateway','concierge') by
-- 20260620090626_llm_usage_and_price_book.sql and never widened when eval-source
-- metering landed (ADR-0138/0140/0146 added emitEvalLLMUsage with source='eval'
-- + the eval_kind column, but not this constraint). Effect: EVERY eval-source
-- llm.usage event — Bronze/Silver/Gold eval runs AND capture-from-use drafts
-- (ADR-0158) — was rejected at projection time (SQLSTATE 23514), dead-lettered
-- after maxAttempts, and never billed. The bronze E2E (T61.6) missed it because
-- it asserts the interactions raw-event log, not the llm_usage ledger.
--
-- Widen the constraint so eval spend actually lands in the ledger. Historical
-- dead-lettered events are not retroactively reprocessed (attempts exhausted);
-- this fixes projection going forward for all eval sources.
------------------------------------------------------------------------------
ALTER TABLE llm_usage DROP CONSTRAINT IF EXISTS llm_usage_source_check;
ALTER TABLE llm_usage ADD CONSTRAINT llm_usage_source_check
  CHECK (source IN ('gateway', 'concierge', 'eval'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE llm_usage DROP CONSTRAINT IF EXISTS llm_usage_source_check;
ALTER TABLE llm_usage ADD CONSTRAINT llm_usage_source_check
  CHECK (source IN ('gateway', 'concierge'));
-- +goose StatementEnd
