#!/usr/bin/env bash
# 29 — Collective admin console (Phase 3 #10, ADR-0042).
#
# The web /admin page is a thin reflector: it holds no RBAC logic and renders
# whatever the registry's collective.admin-gated endpoint returns (ADR-0037).
# The OIDC cookie session the page needs isn't scriptable here, so — as with
# the billing surfaces (17/22) — this exercises the API that *backs* the
# console: GET /v1/admin/members, gated on collective:admin (ADR-0088, which
# de-overloaded the ADR-0042-era billing:read marker).
#
# Asserts:
#   - an admin (Kai) gets the member list, with collective-scoped roles
#   - a non-admin (Sam) is denied (403) — the page would render a clean 403
#   - granting collective.admin opens the console; revoking closes it again
#   - billing:read alone reads costs but does NOT open the console (ADR-0088)

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 29 — Collective admin console ========================"

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"
COLLECTIVE_ID="0c000000-0000-0000-0000-000000000000"

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)

step "T29.1" "Admin Kai can open the console — GET /v1/admin/members → 200"
status=$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/admin/members")
assert_eq "200" "$status"

step "T29.2" "Members list covers the whole collective (kai, noor, sam all present)"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/admin/members")
assert_eq "True" "$(jpython "$RESP" "all(u in [m['username'] for m in d] for u in ['kai','noor','sam'])")"

step "T29.3" "Kai is shown holding collective.admin; sam holds only the collective.member baseline"
assert_eq "True"  "$(jpython "$RESP" "'collective.admin' in [m for m in d if m['username']=='kai'][0]['roles']")"
# Every Partner holds collective.member at collective scope (forums are
# self-serve); sam must carry the baseline and nothing privileged.
assert_eq "True"  "$(jpython "$RESP" "[m for m in d if m['username']=='sam'][0]['roles'] == ['collective.member']")"

step "T29.3b" "  …the members list carries tiers — alex is an Associate, sam a Partner"
assert_eq "associate" "$(jpython "$RESP" "[m for m in d if m['username']=='alex'][0]['tier']")"
assert_eq "partner"   "$(jpython "$RESP" "[m for m in d if m['username']=='sam'][0]['tier']")"

step "T29.3c" "  …granting collective.admin to an Associate is refused → 403"
ALEX_ID=$(jpython "$RESP" "[m for m in d if m['username']=='alex'][0]['partner_id']")
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"role_slug\":\"collective.admin\",\"scope_type\":\"collective\"}" \
  "$REGISTRY_URL/v1/partners/$ALEX_ID/roles")
assert_eq "403" "$status"

step "T29.4" "Non-admin Sam is denied the console — GET /v1/admin/members → 403"
status=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/admin/members")
assert_eq "403" "$status"

step "T29.5" "Grant collective.admin to Sam"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"role_slug\":\"collective.admin\",\"scope_type\":\"collective\"}" \
  "$REGISTRY_URL/v1/partners/$SAM_ID/roles")
assert_eq "200" "$status"

step "T29.6" "The console now opens for Sam — GET /v1/admin/members → 200"
status=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/admin/members")
assert_eq "200" "$status"

step "T29.7" "Sam's row now reflects the collective.admin role"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/admin/members")
assert_eq "True" "$(jpython "$RESP" "'collective.admin' in [m for m in d if m['username']=='sam'][0]['roles']")"

step "T29.8" "Revoke collective.admin from Sam"
status=$(http_status -X DELETE -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/partners/$SAM_ID/roles/collective.admin?scope_type=collective")
assert_eq "200" "$status"

step "T29.9" "After revoke, the console is closed to Sam again — 403"
status=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/admin/members")
assert_eq "403" "$status"

# --- Channels + audit oversight (same collective.admin gate) -------------

step "T29.10" "Admin Kai can read the channels oversight — 200, well-formed"
status=$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/admin/channels")
assert_eq "200" "$status"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/admin/channels")
assert_eq "True" "$(jpython "$RESP" "isinstance(d['routes'], list)")"

step "T29.11" "Non-admin Sam is denied the channels oversight — 403"
status=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/admin/channels")
assert_eq "403" "$status"

step "T29.12" "Admin Kai can read the audit trail — 200, well-formed"
status=$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/admin/audit")
assert_eq "200" "$status"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/admin/audit")
assert_eq "True" "$(jpython "$RESP" "isinstance(d['changes'], list)")"

step "T29.13" "Non-admin Sam is denied the audit trail — 403"
status=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/admin/audit")
assert_eq "403" "$status"

# --- billing:read no longer opens the console (ADR-0088) -------------------
# A custom role carrying ONLY billing:read — the "bookkeeper" the de-overload
# makes expressible. Direct SQL: there is no custom-role API yet, and the
# point is the permission set, not the management surface.

NOOR_ID="00000000-0000-0000-0000-000000000002"
NOOR_TOKEN=$(acquire_token noor dev)

# Deterministic re-runs: clear any leftover viewer role first.
psql_exec -c "
  DELETE FROM role_assignments WHERE role_id IN (SELECT id FROM roles WHERE slug='e2e.billing.viewer');
  DELETE FROM role_permissions WHERE role_id IN (SELECT id FROM roles WHERE slug='e2e.billing.viewer');
  DELETE FROM roles WHERE slug='e2e.billing.viewer';" >/dev/null 2>&1

step "T29.14" "Stand up a billing-read-only custom role and grant it to Noor"
psql_exec -c "
  INSERT INTO roles (slug, name, description, collective_id)
    VALUES ('e2e.billing.viewer', 'E2E Billing Viewer', 'billing:read and nothing else', '$COLLECTIVE_ID');
  INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
    WHERE r.slug='e2e.billing.viewer' AND p.slug='billing:read';
  INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
    SELECT '$NOOR_ID', r.id, 'collective', '$COLLECTIVE_ID', '$COLLECTIVE_ID'
    FROM roles r WHERE r.slug='e2e.billing.viewer';" >/dev/null
ASSIGNED=$(psql_count "role_assignments ra JOIN roles r ON r.id=ra.role_id WHERE r.slug='e2e.billing.viewer' AND ra.partner_id='$NOOR_ID'")
assert_eq "1" "$ASSIGNED"

step "T29.15" "Noor (billing:read only) can read the cost policy — 200"
status=$(http_status -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/billing/policy")
assert_eq "200" "$status"

step "T29.16" "  …but the console stays closed to her — GET /v1/admin/members → 403"
status=$(http_status -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/admin/members")
assert_eq "403" "$status"

step "T29.17" "  …and so does the audit trail — 403 (billing:read means billing again)"
status=$(http_status -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/admin/audit")
assert_eq "403" "$status"

# Cleanup — remove the viewer role and its grant.
psql_exec -c "
  DELETE FROM role_assignments WHERE role_id IN (SELECT id FROM roles WHERE slug='e2e.billing.viewer');
  DELETE FROM role_permissions WHERE role_id IN (SELECT id FROM roles WHERE slug='e2e.billing.viewer');
  DELETE FROM roles WHERE slug='e2e.billing.viewer';" >/dev/null

print_summary
