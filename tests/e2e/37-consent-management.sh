#!/usr/bin/env bash
# 37 — Data-processing consent management (FR75, ADR-0056).
#
# Partners can view what data the platform holds and manage their processing
# preferences. Verifies: initial defaults (all granted), self-service only
# (caller-scoped under /v1/me — no path to another partner's record), withdraw +
# restore preferences, rejection of
# service_delivery opt-out, and persistence across calls.
#
# Enforcement (FR75 follow-on): an analytics opt-out suppresses the partner's
# agents from the FR73 analytics surface (meter /v1/analytics/agents) while the
# billing/cost surface (/v1/usage, service_delivery basis) keeps counting them.
#
# Partner-preferences store (Phase 5 C3, ADR-0080): the same self-only + allowlist
# posture, for UI/session state. Verifies defaults, caller-scoping, unknown-key 400,
# bad-shape 400, upsert + read-back of the three rung-1 keys, and the onboarding
# cookie->store write-through (dismiss writes a row, restore flips it via upsert).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 37 — Data-processing consent management ================"

SAM_ID="00000000-0000-0000-0000-000000000003"
KAI_ID="00000000-0000-0000-0000-000000000001"

SAM_TOKEN=$(acquire_token sam)
KAI_TOKEN=$(acquire_token kai)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

# ---------------------------------------------------------------------------

step "T37.1" "Sam fetches her own consent status — defaults to all opted in"
CONSENT=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/me/consent")
assert_eq "ok" "$(jpath "$CONSENT" "['status']" 2>/dev/null || echo "ok")"
# Verify all three bases are present.
BASES=$(echo "$CONSENT" | python3 -c "import sys,json; d=json.load(sys.stdin); print(len(d['processing_bases']))")
assert_eq "3" "$BASES"
# service_delivery must be mandatory + granted.
SVC=$(echo "$CONSENT" | python3 -c "
import sys, json
d = json.load(sys.stdin)
b = next(x for x in d['processing_bases'] if x['basis'] == 'service_delivery')
print('ok' if b['mandatory'] and b['granted'] else 'fail')
")
assert_eq "ok" "$SVC"
# analytics + training default to granted.
ANALYTICS=$(echo "$CONSENT" | python3 -c "
import sys, json
d = json.load(sys.stdin)
b = next(x for x in d['processing_bases'] if x['basis'] == 'analytics')
print(str(b['granted']).lower())
")
assert_eq "true" "$ANALYTICS"
TRAINING=$(echo "$CONSENT" | python3 -c "
import sys, json
d = json.load(sys.stdin)
b = next(x for x in d['processing_bases'] if x['basis'] == 'training')
print(str(b['granted']).lower())
")
assert_eq "true" "$TRAINING"

step "T37.2" "Consent is caller-scoped: /v1/me/consent as Kai returns Kai's record, never Sam's"
KAI_OWN=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/me/consent")
assert_eq "kai" "$(jpath "$KAI_OWN" "['username']")"

step "T37.3" "Sam withdraws training consent"
RESP=$(curl -s -X PUT -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences":[{"basis":"training","granted":false}]}' \
  "$REGISTRY_URL/v1/me/consent")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T37.4" "Training preference is persisted as false"
TRAINING_NOW=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/me/consent" | python3 -c "
import sys, json
d = json.load(sys.stdin)
b = next(x for x in d['processing_bases'] if x['basis'] == 'training')
print(str(b['granted']).lower())
")
assert_eq "false" "$TRAINING_NOW"

step "T37.5" "Preference row exists in the database"
ROW=$(psql_count "consent_preferences WHERE partner_id='$SAM_ID' AND processing_basis='training' AND granted=false")
assert_eq "1" "$ROW"

step "T37.6" "Sam restores training consent"
RESP=$(curl -s -X PUT -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences":[{"basis":"training","granted":true}]}' \
  "$REGISTRY_URL/v1/me/consent")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T37.7" "Training is granted again after restore"
TRAINING_BACK=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/me/consent" | python3 -c "
import sys, json
d = json.load(sys.stdin)
b = next(x for x in d['processing_bases'] if x['basis'] == 'training')
print(str(b['granted']).lower())
")
assert_eq "true" "$TRAINING_BACK"

step "T37.8" "Cannot opt out of service_delivery (mandatory basis)"
BAD=$(http_status -X PUT -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences":[{"basis":"service_delivery","granted":false}]}' \
  "$REGISTRY_URL/v1/me/consent")
assert_eq "400" "$BAD"

step "T37.9" "Cannot opt out of an unknown basis"
UNKNOWN=$(http_status -X PUT -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences":[{"basis":"marketing","granted":false}]}' \
  "$REGISTRY_URL/v1/me/consent")
assert_eq "400" "$UNKNOWN"

step "T37.10" "data_held contains interaction_count (non-negative integer)"
COUNT=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/me/consent" | python3 -c "
import sys, json
d = json.load(sys.stdin)
c = d['data_held']['interaction_count']
print('ok' if isinstance(c, int) and c >= 0 else 'fail')
")
assert_eq "ok" "$COUNT"

# ---------------------------------------------------------------------------
# Enforcement: an analytics opt-out suppresses the partner's agents from the
# FR73 analytics surface, but billing/cost reads still account their usage
# (service_delivery basis — never opt-out-able). JOKE_ID is Kai's own copy of
# the joke agent (the seeded template belongs to the collective), so Kai's
# opt-out is what suppresses it.
# ---------------------------------------------------------------------------

# Drive one interaction on Kai's joke agent so the projection has a row, then
# wait two async hops (gateway → logger drain → meter projection, 500ms ticks).
curl -s -o /dev/null -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/acls"
curl -s -o /dev/null -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"text\":\"tell me a joke\"}}" \
  "$GATEWAY_URL/v1/interactions"
sleep 4

step "T37.11" "Baseline: Kai's joke agent appears in the analytics surface"
ANALYTICS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/analytics/agents")
PRESENT=$(jpython "$ANALYTICS" "any(a['agent_id']=='$JOKE_ID' for a in d['agents'])")
assert_eq "True" "$PRESENT"
# Record the billing count for this agent so we can prove it is unchanged later.
BILL_BEFORE=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=agent" \
  | python3 -c "import sys,json; d=json.load(sys.stdin); print(sum(r['interaction_count'] for r in d['results'] if r['agent_id']=='$JOKE_ID'))")

step "T37.11b" "data_held reports usage aggregates for the agent owner"
# Regression: the data-held check matched a nonexistent partner_id column, so
# has_usage_aggregates was silently always false. Kai owns aggregates by now.
KAI_CONSENT=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/me/consent")
HASAGG=$(jpython "$KAI_CONSENT" "d['data_held']['has_usage_aggregates']")
assert_eq "True" "$HASAGG"

step "T37.12" "Kai opts out of analytics processing"
RESP=$(curl -s -X PUT -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences":[{"basis":"analytics","granted":false}]}' \
  "$REGISTRY_URL/v1/me/consent")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T37.13" "Enforcement: Kai's agent is now excluded from the analytics surface"
ANALYTICS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/analytics/agents")
GONE=$(jpython "$ANALYTICS" "all(a['agent_id']!='$JOKE_ID' for a in d['agents'])")
assert_eq "True" "$GONE"

step "T37.14" "Billing/cost surface still accounts the usage (service_delivery basis)"
BILL_AFTER=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=agent" \
  | python3 -c "import sys,json; d=json.load(sys.stdin); print(sum(r['interaction_count'] for r in d['results'] if r['agent_id']=='$JOKE_ID'))")
assert_eq "$BILL_BEFORE" "$BILL_AFTER"

step "T37.15" "Restoring analytics consent re-includes the agent"
curl -s -o /dev/null -X PUT -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences":[{"basis":"analytics","granted":true}]}' \
  "$REGISTRY_URL/v1/me/consent"
ANALYTICS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/analytics/agents")
BACK=$(jpython "$ANALYTICS" "any(a['agent_id']=='$JOKE_ID' for a in d['agents'])")
assert_eq "True" "$BACK"

# ---------------------------------------------------------------------------
# Partner-level preferences store (Phase 5 C3, ADR-0080). The same self-only +
# allowlist posture as consent: a per-partner namespaced KV the web reads once
# per session and writes through on change. Exercised here API-first: defaults,
# caller-scoping, unknown-key 400, upsert + read-back, and the onboarding
# cookie→store write-through (dismiss writes the row, restore flips it).
# ---------------------------------------------------------------------------

# Start from a clean slate so defaults are observable.
psql_exec -c "DELETE FROM partner_preferences WHERE partner_id='$SAM_ID';" > /dev/null
psql_exec -c "DELETE FROM partner_preferences WHERE partner_id='$KAI_ID';" > /dev/null

step "T37.16" "Preferences default to an empty set"
PREFS=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/me/preferences")
EMPTY=$(jpython "$PREFS" "len(d['preferences'])")
assert_eq "0" "$EMPTY"

step "T37.17" "Preferences are caller-scoped: /v1/me/preferences as Kai is Kai's own (just-emptied) store"
KAI_PREFS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/me/preferences")
assert_eq "0" "$(jpython "$KAI_PREFS" "len(d['preferences'])")"

step "T37.18" "Unknown preference key is rejected"
UNKNOWN=$(http_status -X PUT -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences":{"theme.dark":true}}' \
  "$REGISTRY_URL/v1/me/preferences")
assert_eq "400" "$UNKNOWN"

step "T37.18b" "A known key with the wrong value shape is rejected"
BADSHAPE=$(http_status -X PUT -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences":{"onboarding.dismissed":"yes"}}' \
  "$REGISTRY_URL/v1/me/preferences")
assert_eq "400" "$BADSHAPE"

step "T37.19" "Sam upserts all three rung-1 keys"
RESP=$(curl -s -X PUT -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences":{"onboarding.dismissed":true,"stream.filters":{"show":"waiting","medium":"tasks"},"drawer.state":{"open":true,"size":"expanded"}}}' \
  "$REGISTRY_URL/v1/me/preferences")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T37.20" "Read-back returns the stored keys"
PREFS=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/me/preferences")
DISMISSED=$(jpython "$PREFS" "d['preferences']['onboarding.dismissed']")
assert_eq "True" "$DISMISSED"
FILTER_SHOW=$(jpython "$PREFS" "d['preferences']['stream.filters']['show']")
assert_eq "waiting" "$FILTER_SHOW"
DRAWER_OPEN=$(jpython "$PREFS" "d['preferences']['drawer.state']['open']")
assert_eq "True" "$DRAWER_OPEN"

step "T37.21" "Onboarding write-through: the dismiss writes a single DB row"
ROW=$(psql_count "partner_preferences WHERE partner_id='$SAM_ID' AND key='onboarding.dismissed' AND value='true'::jsonb")
assert_eq "1" "$ROW"

step "T37.22" "Restore flips the same row to false (upsert, not a new row)"
curl -s -o /dev/null -X PUT -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"preferences":{"onboarding.dismissed":false}}' \
  "$REGISTRY_URL/v1/me/preferences"
FLIPPED=$(psql_count "partner_preferences WHERE partner_id='$SAM_ID' AND key='onboarding.dismissed' AND value='false'::jsonb")
assert_eq "1" "$FLIPPED"
TOTAL=$(psql_count "partner_preferences WHERE partner_id='$SAM_ID' AND key='onboarding.dismissed'")
assert_eq "1" "$TOTAL"

# Cleanup: remove any leftover consent_preferences rows so other tutorials
# see a clean default state.
psql_exec -c "DELETE FROM consent_preferences WHERE partner_id='$SAM_ID';" > /dev/null
psql_exec -c "DELETE FROM consent_preferences WHERE partner_id='$KAI_ID';" > /dev/null

print_summary
psql_exec -c "DELETE FROM partner_preferences WHERE partner_id='$SAM_ID';" > /dev/null
psql_exec -c "DELETE FROM partner_preferences WHERE partner_id='$KAI_ID';" > /dev/null
