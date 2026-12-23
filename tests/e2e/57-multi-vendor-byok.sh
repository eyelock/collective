#!/usr/bin/env bash
# 57 — Multi-vendor LLM selection + partner BYOK (ADR-0119).
#
# Two orthogonal axes resolved at dispatch: WHICH (vendor, model) runs (agent →
# collective → platform) and WHOSE key pays (caller-BYOK → collective →
# platform). This chapter drives the selectable catalogue, the collective
# default, the per-agent pin, the key_source ledger signal, and BYOK key
# storage — all without a live model key (the dispatch itself needs a real
# vendor call, but every selection/persistence surface is exercised here):
#
#   1. GET /v1/llm/models returns the seeded, enabled catalogue — both vendors:
#      Anthropic (haiku/sonnet/opus) AND OpenAI (the gpt-5 frontier line).
#   2. An agent is created with a vendor/model pin — it persists (create path).
#   3. PATCH /v1/agents/{id} re-pins the agent — the edit-existing path.
#   4. A collective admin sets the collective default → GET reflects it, and
#      GET /v1/llm/config resolves to it (key_source=platform) — for an Anthropic
#      model AND for an OpenAI model (genuine cross-vendor selection).
#   5. A model that isn't in the enabled catalogue is refused (400).
#   6. A plain partner cannot set the collective default (403).
#   7. key_source rides the llm_usage ledger: a report with key_source=partner
#      lands key_source='partner' (the signal ADR-0118 §4 waits on); and an
#      OpenAI usage row prices against the seeded OpenAI rate (true cost, ADR-0117).
#   8. A partner stores a BYOK key (Anthropic AND OpenAI) — each lands as a
#      vendor integration on their own scope (reusing the encrypted substrate).
#   9. A partner sets their OWN default model (the partner resolution tier,
#      agent pin -> partner -> collective -> platform); unlisted refused, clears.
#  10. Clearing the collective default falls back to the platform default.
#  11. Platform-operator gating + audit trail (ADR-0150/0151/0164): the
#      cross-collective catalogue mutations (create/retire a model, set the
#      platform default, grant/revoke the role) are refused for a non-operator
#      — even a collective ADMIN — allowed for the platform model admin, and
#      every such action writes a platform_model_audit row.
#
# The live model DISPATCH (gateway OpenAI/Anthropic adapters) and the BYOK
# validate-on-save probe both need a real vendor key, so they are unit-tested,
# not exercised here — this chapter drives every selection/persistence/pricing
# surface that does NOT require a real vendor call (matching the no-key premise).
#
# Kai is a collective admin AND, from the dev seed step, a platform model admin (ADR-0150); Sam is
# a plain partner (and, mid-chapter, a collective admin who is still NOT a
# platform operator — the exact ADR-0150 blast-radius the gate closes).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

COLLECTIVE=c0

post()        { curl -s --max-time 5 -X POST   -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }
put()         { curl -s --max-time 5 -X PUT    -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }
patch()       { curl -s --max-time 5 -X PATCH  -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }
put_status()  { curl -s -o /dev/null -w "%{http_code}" --max-time 5 -X PUT -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }
post_status() { curl -s -o /dev/null -w "%{http_code}" --max-time 5 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }
get()         { curl -s --max-time 5 -H "Authorization: Bearer $1" "$2"; }

echo "===  Tutorial 57 — Multi-vendor LLM selection + partner BYOK (ADR-0119)  ==="

KAI_TOKEN=$(acquire_token kai)
SAM_TOKEN=$(acquire_token sam)
# Sam's workspace id — a partner-owned integration is encrypted under the
# workspace key, so the BYOK create (T57.8) must carry it.
SAM_WS=$(jpython "$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam?collective_id=$COLLECTIVE")" "d.get('workspace_id','') or d.get('id','')")

# Idempotency: clear anything a crashed prior run left behind. The collective
# default is GLOBAL state for c0, so it is always reset at the end (step 9) and
# defensively here.
psql_exec -c "DELETE FROM agents WHERE name LIKE 'e2e-c57-%';" >/dev/null 2>&1
psql_exec -c "DELETE FROM integrations WHERE display_name LIKE 'e2e-c57-%';" >/dev/null 2>&1
psql_exec -c "DELETE FROM collective_llm_defaults WHERE collective_id IN (SELECT id FROM collectives WHERE slug='c0');" >/dev/null 2>&1
psql_exec -c "DELETE FROM partner_llm_defaults WHERE partner_id IN (SELECT id FROM partners WHERE username='sam');" >/dev/null 2>&1

# A poll_until predicate: echo one usage event's key_source (empty until the
# logger has drained the outbox and projected the row).
keysrc_row() { psql_exec -c "SELECT key_source FROM llm_usage WHERE outbox_id='$1';"; }
# Same shape for computed_cost — proves the OpenAI price-book seed prices a row.
cost_row()   { psql_exec -c "SELECT computed_cost FROM llm_usage WHERE outbox_id='$1';"; }

# ── 1. The selectable catalogue (both vendors) ─────────────────────────────
step "T57.1" "GET /v1/llm/models returns the seeded Anthropic catalogue"
MODELS=$(get "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/models")
SEEDED=$(jpython "$MODELS" \
  "'ok' if {('anthropic','claude-haiku-4-5'),('anthropic','claude-sonnet-4-6'),('anthropic','claude-opus-4-8')} <= {(m['vendor'],m['model']) for m in d.get('models',[])} else 'MISSING'")
assert_eq "ok" "$SEEDED"

step "T57.1b" "the catalogue is genuinely multi-vendor — the OpenAI frontier line is seeded"
SEEDED_OAI=$(jpython "$MODELS" \
  "'ok' if {('openai','gpt-5.4-nano'),('openai','gpt-5.4-mini'),('openai','gpt-5.4'),('openai','gpt-5.5')} <= {(m['vendor'],m['model']) for m in d.get('models',[])} else 'MISSING'")
assert_eq "ok" "$SEEDED_OAI"

# ── 2. A per-agent vendor/model pin (create path) ──────────────────────────
step "T57.2" "an agent created with a vendor/model pin persists it (FR66 create path)"
AGENT_ID=$(jpython "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/agents" \
  '{"name":"e2e-c57-pinned","classification":"assistant","preferred_vendor":"anthropic","preferred_model":"claude-opus-4-8"}')" "d.get('agent_id','')")
assert_nonempty "$AGENT_ID"

step "T57.2b" "the pin reads back on the workspace listing"
PIN=$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/agents?collective_id=$COLLECTIVE")
PIN_VAL=$(jpython "$PIN" \
  "next((m['preferred_vendor']+'|'+m['preferred_model'] for m in d.get('agents',[]) if m.get('agent_id')=='$AGENT_ID'), 'MISSING')")
assert_eq "anthropic|claude-opus-4-8" "$PIN_VAL"

# ── 3. Re-pin via the edit-existing PATCH ──────────────────────────────────
step "T57.3" "PATCH /v1/agents/{id} re-pins the agent (the edit-existing path)"
patch "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID?collective_id=$COLLECTIVE" \
  '{"preferred_vendor":"anthropic","preferred_model":"claude-sonnet-4-6"}' >/dev/null
PIN2=$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/agents?collective_id=$COLLECTIVE")
PIN2_VAL=$(jpython "$PIN2" \
  "next((m['preferred_vendor']+'|'+m['preferred_model'] for m in d.get('agents',[]) if m.get('agent_id')=='$AGENT_ID'), 'MISSING')")
assert_eq "anthropic|claude-sonnet-4-6" "$PIN2_VAL"

# ── 4. The collective default (admin) → resolved by /v1/llm/config ─────────
step "T57.4" "a collective admin sets the collective default to an enabled model"
SET=$(put "$KAI_TOKEN" "$GATEWAY_URL/v1/llm/collective-default" \
  '{"vendor":"anthropic","model":"claude-sonnet-4-6"}')
assert_eq "ok" "$(jpython "$SET" "d.get('status','')")"

step "T57.4b" "GET /v1/llm/config resolves to the collective default (key_source=platform)"
CFG=$(get "$KAI_TOKEN" "$GATEWAY_URL/v1/llm/config")
assert_eq "anthropic|claude-sonnet-4-6|platform" \
  "$(jpython "$CFG" "d.get('vendor','')+'|'+d.get('model','')+'|'+d.get('key_source','')")"

step "T57.4c" "the collective default can be an OpenAI model — cross-vendor selection"
SET_OAI=$(put "$KAI_TOKEN" "$GATEWAY_URL/v1/llm/collective-default" \
  '{"vendor":"openai","model":"gpt-5.5"}')
assert_eq "ok" "$(jpython "$SET_OAI" "d.get('status','')")"
CFG_OAI=$(get "$KAI_TOKEN" "$GATEWAY_URL/v1/llm/config")
assert_eq "openai|gpt-5.5|platform" \
  "$(jpython "$CFG_OAI" "d.get('vendor','')+'|'+d.get('model','')+'|'+d.get('key_source','')")"

# ── 5. Only enabled-catalogue models are selectable ────────────────────────
step "T57.5" "a model not in the enabled catalogue is refused (400)"
assert_eq "400" "$(put_status "$KAI_TOKEN" "$GATEWAY_URL/v1/llm/collective-default" '{"vendor":"openai","model":"gpt-nonexistent"}')"

# ── 6. Setting the default needs integration:manage ────────────────────────
step "T57.6" "a plain partner cannot set the collective default (403)"
assert_eq "403" "$(put_status "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/collective-default" '{"vendor":"anthropic","model":"claude-haiku-4-5"}')"

# ── 7. key_source rides the ledger (the ADR-0118 §4 signal) ────────────────
step "T57.7" "a usage report with key_source=partner lands key_source='partner' on the ledger"
RID=$(jpython "$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/usage" \
  '{"vendor":"anthropic","model":"claude-sonnet-4-6","input_tokens":100,"output_tokens":50,"key_source":"partner"}')" "d.get('usage_id','')")
assert_nonempty "$RID"
assert_eq "partner" "$(poll_until 10 "partner" keysrc_row "$RID")"

step "T57.7b" "an OpenAI usage row prices against the seeded OpenAI rate (true cost, ADR-0117)"
# 1,000,000 input tok @ gpt-5.5 \$5.00/Mtok, 0 output → computed_cost = 5.000000.
# A non-zero cost proves the OpenAI price-book seed (gap #2) actually prices spend.
RID_OAI=$(jpython "$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/usage" \
  '{"vendor":"openai","model":"gpt-5.5","input_tokens":1000000,"output_tokens":0,"key_source":"partner"}')" "d.get('usage_id','')")
assert_nonempty "$RID_OAI"
assert_eq "5.000000" "$(poll_until 10 "5.000000" cost_row "$RID_OAI")"

# ── 8. A partner stores a BYOK key (reusing the integrations substrate) ─────
step "T57.8" "a partner stores a BYOK Anthropic key as an anthropic integration"
BYOK_ID=$(jpython "$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/integrations" \
  "{\"owner_scope\":\"partner\",\"workspace_id\":\"$SAM_WS\",\"kind\":\"anthropic\",\"display_name\":\"e2e-c57-byok\",\"credentials\":{\"api_key\":\"sk-ant-e2e-fake\"}}")" "d.get('id','')")
assert_nonempty "$BYOK_ID"

step "T57.8b" "it lists as the caller's anthropic integration (secret never returned)"
BLIST=$(get "$SAM_TOKEN" "$GATEWAY_URL/v1/integrations")
assert_eq "anthropic|partner" "$(jpython "$BLIST" \
  "next((r['kind']+'|'+r['owner_scope'] for r in d.get('integrations',[]) if r.get('id')=='$BYOK_ID'), 'MISSING')")"

step "T57.8c" "the same partner brings an OpenAI key too — multi-vendor BYOK side by side"
OAI_BYOK_ID=$(jpython "$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/integrations" \
  "{\"owner_scope\":\"partner\",\"workspace_id\":\"$SAM_WS\",\"kind\":\"openai\",\"display_name\":\"e2e-c57-byok-oai\",\"credentials\":{\"api_key\":\"sk-e2e-fake-openai\"}}")" "d.get('id','')")
assert_nonempty "$OAI_BYOK_ID"

step "T57.8d" "it lists as the caller's openai integration (the who-pays axis, second vendor)"
BLIST2=$(get "$SAM_TOKEN" "$GATEWAY_URL/v1/integrations")
assert_eq "openai|partner" "$(jpython "$BLIST2" \
  "next((r['kind']+'|'+r['owner_scope'] for r in d.get('integrations',[]) if r.get('id')=='$OAI_BYOK_ID'), 'MISSING')")"

# ── 9. The partner default tier (a Partner's own default) ──────────────────
step "T57.9" "a partner sets their OWN default model (the partner resolution tier)"
PSET=$(put "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/partner-default" \
  '{"vendor":"anthropic","model":"claude-opus-4-8"}')
assert_eq "ok" "$(jpython "$PSET" "d.get('status','')")"

step "T57.9b" "GET /v1/llm/partner-default reflects it"
PGET=$(get "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/partner-default")
assert_eq "anthropic|claude-opus-4-8" \
  "$(jpython "$PGET" "d.get('vendor','')+'|'+d.get('model','')")"

step "T57.9c" "a partner's unlisted model is refused (400); clearing returns to inherit"
assert_eq "400" "$(put_status "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/partner-default" '{"vendor":"openai","model":"gpt-nonexistent"}')"
put "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/partner-default" '{"vendor":"","model":""}' >/dev/null
assert_eq "|" "$(jpython "$(get "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/partner-default")" "d.get('vendor','')+'|'+d.get('model','')")"

# ── 10. Clearing the collective default falls back to the platform default ─
step "T57.10" "clearing the collective default falls /v1/llm/config back to the platform default"
put "$KAI_TOKEN" "$GATEWAY_URL/v1/llm/collective-default" '{"vendor":"","model":""}' >/dev/null
CFG2=$(get "$KAI_TOKEN" "$GATEWAY_URL/v1/llm/config")
# Platform default vendor is anthropic; the model is whatever ANTHROPIC_MODEL /
# the built-in default is — assert it's back on the platform tier (not sonnet).
assert_eq "anthropic" "$(jpython "$CFG2" "d.get('vendor','')")"

# ── 11. Platform-operator gating + audit trail (ADR-0150/0151/0164) ─────────
# The cross-collective catalogue mutations are gated by the platform-model-admin
# role (the "platform operator" authority above collective-admin), and each one
# now leaves a platform_model_audit record (who/what/when/before-after).
COLLECTIVE_ID=$(psql_exec -c "SELECT id FROM collectives WHERE slug='c0';" | tr -d ' ')
SAM_ID=$(psql_exec -c "SELECT id FROM partners WHERE username='sam' AND collective_id='$COLLECTIVE_ID' LIMIT 1;" | tr -d ' ')
# Idempotency: clear any canary row / audit rows a crashed prior run left behind.
psql_exec -c "DELETE FROM llm_price_book WHERE vendor='e2e-c57' AND model='audit-canary';" >/dev/null 2>&1
psql_exec -c "DELETE FROM llm_models    WHERE vendor='e2e-c57' AND model='audit-canary';" >/dev/null 2>&1
psql_exec -c "DELETE FROM platform_model_admins WHERE partner_id='$SAM_ID';" >/dev/null 2>&1
audit_count() { psql_exec -c "SELECT count(*) FROM platform_model_audit WHERE action='$1' AND target='$2' AND actor='kai';" | tr -d ' '; }

step "T57.11" "a platform model admin (kai) adds a brand-new catalogue model (create path)"
assert_eq "ok" "$(jpython "$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/llm/models" \
  '{"vendor":"e2e-c57","model":"audit-canary","display_name":"e2e-c57 Audit Canary","context_window":100000,"input_per_mtok":1,"output_per_mtok":1}')" "d.get('status','')")"
CANARY_ID=$(psql_exec -c "SELECT id FROM llm_models WHERE vendor='e2e-c57' AND model='audit-canary';" | tr -d ' ')
assert_nonempty "$CANARY_ID"

step "T57.11b" "  …the create left an audit row (actor=kai, action=create_model)"
assert_eq "1" "$(audit_count create_model 'e2e-c57:audit-canary')"

step "T57.12" "a plain partner (sam) cannot retire a model — 403 (not a platform operator)"
assert_eq "403" "$(post_status "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/models/$CANARY_ID/retire")"

# The core ADR-0150 assertion: being a collective ADMIN does NOT confer the
# platform-operator authority to mutate the shared catalogue.
step "T57.13" "grant sam collective.admin — she still cannot retire (collective-admin ≠ platform operator, 403)"
assert_eq "200" "$(post_status "$KAI_TOKEN" "$REGISTRY_URL/v1/partners/$SAM_ID/roles" \
  "{\"role_slug\":\"collective.admin\",\"scope_type\":\"collective\"}")"
assert_eq "403" "$(post_status "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/models/$CANARY_ID/retire")"

step "T57.14" "the platform model admin (kai) can retire it — 200, and it's audited"
assert_eq "ok" "$(jpython "$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/llm/models/$CANARY_ID/retire")" "d.get('status','')")"
assert_eq "1" "$(audit_count retire_model "$CANARY_ID")"

step "T57.15" "granting the platform-model-admin role is itself gated + audited"
assert_eq "403" "$(post_status "$SAM_TOKEN" "$GATEWAY_URL/v1/platform/model-admins" '{"username":"noor"}')"
assert_eq "ok"  "$(jpython "$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/platform/model-admins" '{"username":"sam"}')" "d.get('status','')")"
assert_eq "1"   "$(audit_count grant_admin sam)"

step "T57.15b" "  …now a platform operator, sam CAN retire/un-retire (the gate follows the role, not the collective)"
assert_eq "ok" "$(jpython "$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/models/$CANARY_ID/unretire")" "d.get('status','')")"

step "T57.15c" "  …and revoking the role is audited too (the record ADR-0150 flagged as missing)"
assert_eq "ok" "$(jpython "$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/platform/model-admins/$COLLECTIVE_ID/$SAM_ID/revoke")" "d.get('status','')")"
assert_eq "1"  "$(audit_count revoke_admin sam)"

step "T57.16" "setting the platform-default model is gated + audited (before/after)"
assert_eq "403" "$(put_status "$SAM_TOKEN" "$GATEWAY_URL/v1/llm/platform-default" '{"vendor":"anthropic","model":"claude-sonnet-4-6"}')"
assert_eq "ok"  "$(jpython "$(put "$KAI_TOKEN" "$GATEWAY_URL/v1/llm/platform-default" '{"vendor":"anthropic","model":"claude-sonnet-4-6"}')" "d.get('status','')")"
assert_eq "1"   "$(psql_exec -c "SELECT count(*) FROM platform_model_audit WHERE action='set_platform_default' AND actor='kai';" | tr -d ' ')"
# Clear the platform default flag again so it doesn't leak into other chapters.
put "$KAI_TOKEN" "$GATEWAY_URL/v1/llm/platform-default" '{"vendor":"","model":""}' >/dev/null

# ── Tidy-up: this chapter's rows + the global collective/partner defaults ──
psql_exec -c "DELETE FROM agents WHERE name LIKE 'e2e-c57-%';" >/dev/null 2>&1
psql_exec -c "DELETE FROM integrations WHERE display_name LIKE 'e2e-c57-%';" >/dev/null 2>&1
psql_exec -c "DELETE FROM llm_usage WHERE outbox_id IN ('$RID','$RID_OAI');" >/dev/null 2>&1
psql_exec -c "DELETE FROM collective_llm_defaults WHERE collective_id IN (SELECT id FROM collectives WHERE slug='c0');" >/dev/null 2>&1
psql_exec -c "DELETE FROM partner_llm_defaults WHERE partner_id IN (SELECT id FROM partners WHERE username='sam');" >/dev/null 2>&1
# Platform-operator section: drop the canary model + its price row + audit rows,
# and undo sam's temporary collective.admin / platform-model-admin grants.
psql_exec -c "DELETE FROM llm_price_book WHERE vendor='e2e-c57' AND model='audit-canary';" >/dev/null 2>&1
psql_exec -c "DELETE FROM llm_models    WHERE vendor='e2e-c57' AND model='audit-canary';" >/dev/null 2>&1
psql_exec -c "DELETE FROM platform_model_audit WHERE actor='kai' AND (target='$CANARY_ID' OR target='e2e-c57:audit-canary' OR target='sam' OR action='set_platform_default');" >/dev/null 2>&1
psql_exec -c "DELETE FROM platform_model_admins WHERE partner_id='$SAM_ID';" >/dev/null 2>&1
curl -s -o /dev/null -X DELETE -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/partners/$SAM_ID/roles/collective.admin?scope_type=collective" 2>&1

print_summary
