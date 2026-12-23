#!/usr/bin/env bash
# 56 — True cost metering: the llm_usage ledger (ADR-0117).
#
# Every LLM call's spend lands in the llm_usage ledger, priced against the
# llm_price_book effective at occurred_at. Visibility-only: cost distribution
# (ADR-0033) is untouched. This chapter drives the concierge producer path —
# POST /v1/llm/usage, the exact endpoint the concierge reports through — so the
# whole gateway → outbox → logger → ledger pipeline is exercised without a live
# model key:
#
#   1. A partner reports a priced call (anthropic/claude-sonnet-4-6, 1000 input +
#      2000 cache-read + 500 output). The logger prices it from the seeded price
#      book: (3.00*1000 + 0.30*2000 + 15.00*500)/1e6 = 0.0111.
#   1b. A DATED model ID (the snapshot suffix the Anthropic API echoes, e.g.
#      claude-haiku-4-5-20251001) prices off its undated base alias, not $0 — the
#      regression guard for the dated-model pricing fix (ADR-0117 amendment).
#   2. An unknown (vendor, model) records cost 0 with priced_at NULL — the honest
#      "unpriced, flagged" case, never a fabricated free figure.
#   2b. A known vendor with an unmatched model (anthropic/claude-bogus-9) also
#      stays unpriced — the base-prefix match must not greedily price unrelated
#      models.
#   3. The billing:read cost read (GET /v1/usage/cost) rolls both up by
#      (vendor, model) for a collective admin, surfacing the unpriced count.
#   4. Validation: a usage report with no vendor/model is rejected (400).
#
# Kai is a collective admin (seed); Sam is a plain partner.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

post()        { curl -s --max-time 5 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }
post_status() { curl -s -o /dev/null -w "%{http_code}" --max-time 5 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }
get()         { curl -s --max-time 5 -H "Authorization: Bearer $1" "$2"; }

echo "===  Tutorial 56 — True cost metering: the llm_usage ledger (ADR-0117)  ==="

KAI_TOKEN=$(acquire_token kai)
SAM_TOKEN=$(acquire_token sam)

# Idempotency: clear any unknown-vendor rows left by a crashed prior run (the
# priced rows are asserted by unique outbox_id, so they need no pre-clean).
psql_exec -c "DELETE FROM llm_usage WHERE vendor='e2e-c56-unknown';" >/dev/null 2>&1

# Echoes "round(cost,4)|priced_null" for one usage event's ledger row (empty
# until the logger has drained the outbox and projected the row). A poll_until
# predicate over the async gateway → outbox → logger pipeline.
ledger_row() {
  # priced_null is emitted as t/f (CASE, not ::text — a bool ::text renders the
  # full words 'true'/'false', which the assertions below don't expect).
  psql_exec -c "SELECT round(computed_cost,4)::text || '|' || (CASE WHEN priced_at IS NULL THEN 't' ELSE 'f' END) FROM llm_usage WHERE outbox_id='$1';"
}

# ── 1. A priced call is metered from the seeded price book ─────────────────
step "T56.1" "partner reports a priced anthropic/claude-sonnet-4-6 call"
PRICED=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/usage" \
  '{"vendor":"anthropic","model":"claude-sonnet-4-6","input_tokens":1000,"cache_read_tokens":2000,"output_tokens":500}')
PRICED_ID=$(jpython "$PRICED" "d.get('usage_id','')")
assert_nonempty "$PRICED_ID"

step "T56.2" "the logger prices it from the price book: (3.00*1000 + 0.30*2000 + 15.00*500)/1e6 = 0.0111"
ROW=$(poll_until 10 "0.0111|f" ledger_row "$PRICED_ID")
assert_eq "0.0111|f" "$ROW"

# ── 1b. A dated model ID prices off its undated base alias ──────────────────
# The Anthropic API echoes a dated snapshot (claude-haiku-4-5-20251001) while the
# price book is seeded only with the undated base (claude-haiku-4-5). The ledger
# must match the base alias, not record $0 (the dated-model pricing fix).
step "T56.3" "partner reports a dated anthropic/claude-haiku-4-5-20251001 call"
DATED=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/usage" \
  '{"vendor":"anthropic","model":"claude-haiku-4-5-20251001","input_tokens":1000,"output_tokens":500}')
DATED_ID=$(jpython "$DATED" "d.get('usage_id','')")
assert_nonempty "$DATED_ID"

step "T56.4" "the logger prices the dated ID from the base claude-haiku-4-5 row: (1.00*1000 + 5.00*500)/1e6 = 0.0035"
ROWD=$(poll_until 10 "0.0035|f" ledger_row "$DATED_ID")
assert_eq "0.0035|f" "$ROWD"

# ── 2. An unknown model is recorded but unpriced (honest, never fabricated) ─
step "T56.5" "partner reports an unknown vendor/model — recorded at cost 0, priced_at NULL"
UNPRICED=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/usage" \
  '{"vendor":"e2e-c56-unknown","model":"mystery-1","input_tokens":1000,"output_tokens":500}')
UNPRICED_ID=$(jpython "$UNPRICED" "d.get('usage_id','')")
assert_nonempty "$UNPRICED_ID"
ROW2=$(poll_until 10 "0.0000|t" ledger_row "$UNPRICED_ID")
assert_eq "0.0000|t" "$ROW2"

# ── 2b. A known vendor with an unmatched model stays unpriced ──────────────
# claude-bogus-9 shares the 'anthropic' vendor and a 'claude-' lead but is not a
# base alias of any seeded row — the base-prefix match must not price it. Guards
# the dated-model rule against greedy/false matches.
step "T56.6" "partner reports anthropic/claude-bogus-9 — no base alias matches, stays unpriced"
NOMATCH=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/usage" \
  '{"vendor":"anthropic","model":"claude-bogus-9","input_tokens":1000,"output_tokens":500}')
NOMATCH_ID=$(jpython "$NOMATCH" "d.get('usage_id','')")
assert_nonempty "$NOMATCH_ID"
ROWN=$(poll_until 10 "0.0000|t" ledger_row "$NOMATCH_ID")
assert_eq "0.0000|t" "$ROWN"

# ── 3. The billing:read cost read rolls spend up by (vendor, model) ────────
step "T56.7" "admin reads GET /v1/usage/cost — the sonnet call is present and priced"
COST=$(get "$KAI_TOKEN" "$METER_URL/v1/usage/cost")
SONNET_PRESENT=$(jpython "$COST" \
  "next(('present' for r in d.get('by_vendor_model',[]) if r.get('vendor')=='anthropic' and r.get('model')=='claude-sonnet-4-6' and r.get('cost',0) > 0), 'MISSING')")
assert_eq "present" "$SONNET_PRESENT"

step "T56.8" "the unpriced row is surfaced with unpriced_calls > 0 (flagged, not hidden)"
UNPRICED_FLAG=$(jpython "$COST" \
  "next(('flagged' for r in d.get('by_vendor_model',[]) if r.get('vendor')=='e2e-c56-unknown' and r.get('unpriced_calls',0) > 0), 'MISSING')")
assert_eq "flagged" "$UNPRICED_FLAG"

# ── 4. Validation: vendor/model are required ───────────────────────────────
step "T56.9" "a usage report with no vendor/model is rejected (400)"
BAD=$(post_status "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/usage" '{"input_tokens":10}')
assert_eq "400" "$BAD"

# ── 5. A source=eval event PROJECTS into the ledger (ADR-0158 constraint fix) ─
# Bronze/Silver/Gold eval runs and capture-from-use drafts emit source='eval'
# llm.usage events, but the llm_usage.source CHECK was ('gateway','concierge')
# only — so every eval-source event was rejected at projection and never billed.
# Emit a synthetic eval-source event straight onto the outbox (the only producer
# of source='eval' is internal eval/capture, not POST /v1/llm/usage) and assert
# the logger projects it, priced like any other sonnet call. Before the fix this
# poll times out (constraint violation, dead-lettered).
step "T56.10" "a source=eval llm.usage event is metered into the ledger (not rejected)"
C56_CID=$(psql_exec -c "SELECT id FROM collectives ORDER BY created_at LIMIT 1;" | tr -d '[:space:]')
EVAL_OID=$(psql_exec -c "SELECT gen_random_uuid();" | tr -d '[:space:]')
psql_exec -c "INSERT INTO outbox_events (id, collective_id, event_type, payload, created_at) VALUES ('$EVAL_OID','$C56_CID','llm.usage', jsonb_build_object('outbox_id','$EVAL_OID','collective_id','$C56_CID','source','eval','vendor','anthropic','model','claude-sonnet-4-6','key_source','platform','input_tokens',1000,'cache_read_tokens',2000,'output_tokens',500,'occurred_at',now()::text,'eval_kind','capture'), now());" >/dev/null
ROWE=$(poll_until 10 "0.0111|f" ledger_row "$EVAL_OID")
assert_eq "0.0111|f" "$ROWE"

# ── Tidy-up: remove this chapter's ledger rows ─────────────────────────────
psql_exec -c "DELETE FROM llm_usage WHERE vendor='e2e-c56-unknown' OR outbox_id IN ('$PRICED_ID','$DATED_ID','$UNPRICED_ID','$NOMATCH_ID','$EVAL_OID'); DELETE FROM outbox_events WHERE id='$EVAL_OID';" >/dev/null 2>&1

print_summary
