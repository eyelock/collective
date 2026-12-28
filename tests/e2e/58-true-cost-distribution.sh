#!/usr/bin/env bash
# 58 — True-cost distribution: the cost basis flips count → real money (ADR-0118).
#
# Distribution stops counting interactions and sums `computed_cost` over the
# ADR-0117 llm_usage ledger. Every key_source (ADR-0119) is a billable bucket
# with its own markup; collective-/partner-key usage bills 0 by default but
# always surfaces as true cost. A concierge_cost_allocation dial splits the
# collective-borne discovery pool, separate from `method`.
#
# We seed the ledger through POST /v1/llm/usage (the concierge producer path) —
# every seeded row is a concierge row (NULL owner_partner, recorded caller), so
# the split is governed by concierge_cost_allocation. Three priced sonnet calls,
# 1,000,000 input tokens each @ $3.00/Mtok → computed_cost 3.0 apiece:
#
#   - kai, key_source=platform   → the recoverable bucket
#   - sam, key_source=partner    → sam's own BYOK, billed 0
#   - sam, key_source=collective → the collective's own key, billed 0
#
# Then we drive four policies and assert the split sums real money, markup scales
# the bill (not the true cost), BYOK/collective rows bill 0 but show an estimate,
# the concierge dial works, and a collective-key "tax" is a value change.
#
# Kai is a collective admin (seed); Sam is a plain partner.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

post() { curl -s --max-time 5 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }
put()  { curl -s --max-time 5 -X PUT  -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }
get()  { curl -s --max-time 5 -H "Authorization: Bearer $1" "$2"; }

echo "===  Tutorial 58 — True-cost distribution (ADR-0118)  ==="

KAI_TOKEN=$(acquire_token kai)
SAM_TOKEN=$(acquire_token sam)

C0_FILTER="collective_id IN (SELECT id FROM collectives WHERE slug='c0')"

# Start from a clean ledger for c0 so the split is deterministic (other chapters
# seed + clean their own rows; this clears any stray rows before seeding ours).
psql_exec -c "DELETE FROM llm_usage WHERE $C0_FILTER;" >/dev/null 2>&1

# Seed one priced sonnet call. Echoes the usage_id (outbox_id of the ledger row).
seed() { # token key_source
  jpython "$(post "$1" "$GATEWAY_URL/v1/llm/usage" \
    "{\"vendor\":\"anthropic\",\"model\":\"claude-sonnet-4-6\",\"input_tokens\":1000000,\"output_tokens\":0,\"key_source\":\"$2\"}")" \
    "d.get('usage_id','')"
}

# poll predicate: the rounded Σ computed_cost over c0's seeded sonnet rows.
ledger_sum() { psql_exec -c "SELECT round(COALESCE(SUM(computed_cost),0),2)::text FROM llm_usage WHERE $C0_FILTER AND model='claude-sonnet-4-6';"; }

# Read a partner's billed cost / true cost out of a distribution JSON, by NAME.
billed_of() { jpython "$1" "next((p['cost'] for p in d['partners'] if p['username']=='$2'), -1)"; }
true_of()   { jpython "$1" "next((p['true_cost'] for p in d['partners'] if p['username']=='$2'), -1)"; }
total()     { jpython "$1" "d['$2']"; }
# Assert two floats are equal within tolerance (cost is float8 on the wire).
assert_approx() { assert_eq "1" "$(python3 -c "print(1 if abs(($1)-($2))<1e-6 else 0)")"; }

# ── Seed three priced calls across the three key_source buckets ─────────────
step "T58.1" "seed three priced sonnet calls (kai/platform, sam/partner, sam/collective) — \$3.00 each"
KAI_PLAT=$(seed "$KAI_TOKEN" platform);   assert_nonempty "$KAI_PLAT"
SAM_BYOK=$(seed "$SAM_TOKEN" partner);    assert_nonempty "$SAM_BYOK"
SAM_COLL=$(seed "$SAM_TOKEN" collective); assert_nonempty "$SAM_COLL"
assert_eq "9.00" "$(poll_until 15 "9.00" ledger_sum)"

# ── 1. per_caller + 2× markup: cost basis flips, markup scales the bill ─────
step "T58.2" "policy: per_caller, 2× platform markup, BYOK + collective untouched"
assert_eq "200" "$(http_status -X PUT -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"method":"usage_proportional","markup_multiplier":2.0,"collective_key_markup":0,"partner_key_markup":0,"concierge_cost_allocation":"per_caller","currency":"USD"}' \
  "$REGISTRY_URL/v1/billing/policy")"

RESP=$(get "$KAI_TOKEN" "$METER_URL/v1/usage/distribution")

step "T58.3" "kai's platform call bills at 2× true cost (3.00 → 6.00); true cost stays 3.00"
assert_approx "$(billed_of "$RESP" kai)" 6.0
assert_approx "$(true_of "$RESP" kai)" 3.0

step "T58.4" "sam's BYOK + collective calls bill 0 but surface 6.00 of true cost (the estimate)"
assert_approx "$(billed_of "$RESP" sam)" 0.0
assert_approx "$(true_of "$RESP" sam)" 6.0

step "T58.5" "totals: 6.00 billed (real money, not counts), 9.00 true cost"
assert_approx "$(total "$RESP" total_cost)" 6.0
assert_approx "$(total "$RESP" total_true_cost)" 9.0

# ── 2. concierge even: the discovery pool splits across participants ────────
step "T58.6" "policy: concierge even, pass-through markup — the pool splits evenly"
assert_eq "200" "$(http_status -X PUT -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"method":"usage_proportional","markup_multiplier":1.0,"collective_key_markup":0,"partner_key_markup":0,"concierge_cost_allocation":"even","currency":"USD"}' \
  "$REGISTRY_URL/v1/billing/policy")"
RESP=$(get "$KAI_TOKEN" "$METER_URL/v1/usage/distribution")

step "T58.7" "platform pool 3.00 splits evenly across the 2 participants → 1.50 billed each"
assert_approx "$(billed_of "$RESP" kai)" 1.5
assert_approx "$(billed_of "$RESP" sam)" 1.5
assert_approx "$(total "$RESP" total_cost)" 3.0
assert_approx "$(total "$RESP" total_true_cost)" 9.0

# ── 3. A collective-key tax is a value change ──────────────────────────────
step "T58.8" "policy: per_caller, recover collective-key cost at 1× (the 'tax')"
assert_eq "200" "$(http_status -X PUT -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"method":"usage_proportional","markup_multiplier":1.0,"collective_key_markup":1.0,"partner_key_markup":0,"concierge_cost_allocation":"per_caller","currency":"USD"}' \
  "$REGISTRY_URL/v1/billing/policy")"
RESP=$(get "$KAI_TOKEN" "$METER_URL/v1/usage/distribution")

step "T58.9" "sam's collective-key call now bills 3.00 (BYOK still 0); raising a markup is all it took"
assert_approx "$(billed_of "$RESP" sam)" 3.0
assert_approx "$(true_of "$RESP" sam)" 6.0
assert_approx "$(total "$RESP" total_cost)" 6.0

# ── 4. billing:read is now baseline (#327) — a plain partner CAN read ──────
# billing:read broadened from collective.admin-only to collective.member
# (every Partner), so the endpoint is no longer gated for a plain partner —
# only billing:configure (PUT /v1/billing/policy, T22.10) still is.
step "T58.10" "a plain partner CAN now read the distribution (200, #327)"
assert_eq "200" "$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$METER_URL/v1/usage/distribution")"

# ── 5. rows that name nobody are still counted, never a 500 ────────────────
step "T58.11" "a ledger row with neither owner nor caller is reported as unattributed, and stays in the totals"
assert_eq "200" "$(http_status -X PUT -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"method":"usage_proportional","markup_multiplier":1.0,"collective_key_markup":0,"partner_key_markup":0,"concierge_cost_allocation":"per_caller","currency":"USD"}' \
  "$REGISTRY_URL/v1/billing/policy")"
NOBODY=$(psql_exec -c "SELECT gen_random_uuid();" | tr -d ' ')
psql_exec -c "INSERT INTO llm_usage (outbox_id, collective_id, source, vendor, model, computed_cost, occurred_at)
  SELECT '$NOBODY', id, 'gateway', 'anthropic', 'e2e-c58-nobody', 2, now() FROM collectives WHERE slug='c0';" >/dev/null
RESP=$(get "$KAI_TOKEN" "$METER_URL/v1/usage/distribution")
assert_approx "$(total "$RESP" unattributed_true_cost)" 2.0
assert_approx "$(total "$RESP" total_true_cost)" 11.0

step "T58.12" "agent_owner: use of a collective-owned agent (no owner, ADR-0094) still answers 200"
assert_eq "200" "$(http_status -X PUT -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"method":"agent_owner","markup_multiplier":1.0,"concierge_cost_allocation":"per_caller","currency":"USD"}' \
  "$REGISTRY_URL/v1/billing/policy")"
# A day far in the past keeps the row apart from anything the meter projects.
psql_exec -c "INSERT INTO usage_aggregates (collective_id, caller_partner, agent_id, owner_partner, engagement_level, period_day, status, interaction_count)
  SELECT a.collective_id, p.id, a.id, p.id, 'answer', DATE '2000-01-01', 'ok', 1
  FROM agents a JOIN collectives c ON c.id = a.collective_id AND c.slug='c0'
  JOIN partners p ON p.collective_id = c.id AND p.username='kai'
  WHERE a.owner_partner IS NULL LIMIT 1;" >/dev/null
assert_eq "200" "$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage/distribution")"

# ── Tidy-up: remove this chapter's ledger rows + reset the policy ──────────
psql_exec -c "DELETE FROM llm_usage WHERE outbox_id IN ('$KAI_PLAT','$SAM_BYOK','$SAM_COLL','$NOBODY');" >/dev/null 2>&1
psql_exec -c "DELETE FROM usage_aggregates WHERE period_day = DATE '2000-01-01';" >/dev/null 2>&1
put "$KAI_TOKEN" "$REGISTRY_URL/v1/billing/policy" \
  '{"method":"usage_proportional","markup_multiplier":1.0,"concierge_cost_allocation":"even","currency":"USD"}' >/dev/null 2>&1

print_summary
