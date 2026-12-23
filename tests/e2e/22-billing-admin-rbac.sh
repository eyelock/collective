#!/usr/bin/env bash
# 22 — Billing admin RBAC (Phase 3 C6, ADR-0033; broadened by #327/ADR-0153).
#
# Verifies the seeded billing authorization foundation:
#   - the billing:* permissions exist and are collective-scoped
#   - founding admin Kai holds billing:read + billing:configure at the
#     collective scope
#   - a non-admin (Sam) holds billing:read via the baseline collective.member
#     role (#327) but NOT billing:configure — workspace.owner does not grant
#     billing:configure either
#   - the collective.admin role can be granted/revoked via the partner-roles
#     flipping the billing:configure check
#   - the cost-distribution policy API (GET/PUT /v1/billing/policy) is gated
#     on billing:read / billing:configure, and PUT round-trips through GET
#
# Exercises the schema + seed (PR2) through the registry RBAC surface
# (/v1/permissions/check, /v1/partners/{id}/roles) and the policy
# API (PR3 — /v1/billing/policy).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 22 — Billing Admin RBAC ==============================="

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"
# The default collective (c0) — collective-scoped grants use the collective's
# own id as the scope_id (see ADR-0033 / Wave 0 collective scope).
COLLECTIVE_ID="0c000000-0000-0000-0000-000000000000"

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)

# check <token> <permission> <partner_id> -> echoes True/False
# collective.admin grants are scoped to the collective's own id.
check() {
  local body
  body=$(curl -s --max-time 2 -H "Authorization: Bearer $1" \
    "$REGISTRY_URL/v1/permissions/check?partner_id=$3&permission=$2&scope_type=collective&scope_id=$COLLECTIVE_ID")
  jpath "$body" "['allowed']" 2>/dev/null || echo missing
}

step "T22.1" "Founding admin Kai has billing:configure at collective scope"
assert_eq "True" "$(check "$KAI_TOKEN" billing:configure "$KAI_ID")"

step "T22.2" "Kai also has billing:read at collective scope"
assert_eq "True" "$(check "$KAI_TOKEN" billing:read "$KAI_ID")"

step "T22.3" "Non-admin Sam lacks billing:configure (workspace.owner != billing)"
assert_eq "False" "$(check "$SAM_TOKEN" billing:configure "$SAM_ID")"

step "T22.3a" "...but Sam DOES have billing:read via baseline collective.member (#327)"
assert_eq "True" "$(check "$SAM_TOKEN" billing:read "$SAM_ID")"

step "T22.4" "Grant collective.admin to Sam at collective scope"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"role_slug\":\"collective.admin\",\"scope_type\":\"collective\"}" \
  "$REGISTRY_URL/v1/partners/$SAM_ID/roles")
assert_eq "200" "$status"

step "T22.5" "After grant, Sam has billing:configure"
assert_eq "True" "$(check "$SAM_TOKEN" billing:configure "$SAM_ID")"

step "T22.6" "Revoke collective.admin from Sam"
status=$(http_status -X DELETE -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/partners/$SAM_ID/roles/collective.admin?scope_type=collective")
assert_eq "200" "$status"

step "T22.7" "After revoke, Sam's billing:configure is false again"
assert_eq "False" "$(check "$SAM_TOKEN" billing:configure "$SAM_ID")"

# --- Role-assignment is itself gated (ADR-0043) --------------------------
# The grant/revoke endpoints must not be self-serve: a non-admin cannot mint
# themselves collective.admin. collective-scoped grants need collective_admin:grant.

step "T22.7a" "Non-admin Sam cannot self-grant collective.admin (403)"
status=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"role_slug\":\"collective.admin\",\"scope_type\":\"collective\"}" \
  "$REGISTRY_URL/v1/partners/$SAM_ID/roles")
assert_eq "403" "$status"

step "T22.7b" "...and the grant did not take — Sam still lacks billing:configure"
assert_eq "False" "$(check "$SAM_TOKEN" billing:configure "$SAM_ID")"

step "T22.7c" "Non-admin Sam cannot revoke Kai's collective.admin either (403)"
status=$(http_status -X DELETE -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/partners/$KAI_ID/roles/collective.admin?scope_type=collective")
assert_eq "403" "$status"

# --- Cost-distribution policy API (PR3 / FR46) ---------------------------

step "T22.8" "Admin Kai configures the cost-distribution policy (PUT, true-cost markups ADR-0118)"
status=$(http_status -X PUT -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"method":"usage_proportional","markup_multiplier":1.2,"collective_key_markup":0,"partner_key_markup":0,"concierge_cost_allocation":"per_caller","currency":"USD"}' \
  "$REGISTRY_URL/v1/billing/policy")
assert_eq "200" "$status"

step "T22.9" "GET reflects the configured policy (method + markup + concierge dial)"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/billing/policy")
assert_eq "usage_proportional" "$(jpath "$RESP" "['method']")"
assert_eq "1.2" "$(jpython "$RESP" "d['markup_multiplier']")"
assert_eq "per_caller" "$(jpath "$RESP" "['concierge_cost_allocation']")"

step "T22.10" "Non-admin Sam cannot configure the policy (403)"
status=$(http_status -X PUT -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d '{"method":"even"}' \
  "$REGISTRY_URL/v1/billing/policy")
assert_eq "403" "$status"

step "T22.11" "Non-admin Sam CAN read the policy (200) — billing:read via collective.member (#327)"
status=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/billing/policy")
assert_eq "200" "$status"

step "T22.12" "Unknown method is rejected (400)"
status=$(http_status -X PUT -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"method":"barter"}' \
  "$REGISTRY_URL/v1/billing/policy")
assert_eq "400" "$status"

print_summary
