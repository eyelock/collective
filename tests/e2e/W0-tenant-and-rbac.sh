#!/usr/bin/env bash
# W0 — Tenant isolation + RBAC. Wave 0 acceptance tests.
#
# Covers:
#   - registry rejects requests without collective_id
#   - registry rejects requests for unknown collective slugs
#   - HasPermission returns false when no role is assigned
#   - Role grant → permission check true; non-granted permissions still false
#   - Role revoke → permission check false again
#   - composite FKs reject a cross-tenant reference at the schema layer (ADR-0067)
#
# Cross-tenant data-leak tests at the JWT layer are covered by unit tests
# in libs/auth (TestVerifyClaims/missing collective_id), since forging a
# Keycloak-signed token with a different collective_id is out of scope for
# shell-based E2E. The *schema-level* guarantee — a row in one collective
# cannot reference a parent in another — is enforced by composite
# (collective_id, id) FKs (ADR-0067) and checked directly via SQL in W0.12–W0.13.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Wave 0 — Tenant isolation + RBAC ================================"

# Deterministic scope_id for permission tests. Doesn't need to be a real
# workspace row — Wave 0 only checks the role-assignment join, not the scope's
# existence. C1 will add real workspaces.
TEST_SCOPE_ID="cafe0000-0000-0000-0000-000000000001"
KAI_ID="00000000-0000-0000-0000-000000000001"

# Registry now derives caller + collective from the forwarded JWT (ADR-0031);
# partner_id in the permission-check query is the *subject* being checked, not
# the caller. collective_id in the query is ignored when a token is present.
KAI_TOKEN=$(acquire_token kai)
AUTH=(-H "Authorization: Bearer $KAI_TOKEN")

step "W0.1" "Registry rejects unauthenticated request (no token)"
status=$(http_status "$REGISTRY_URL/v1/agents")
assert_eq "401" "$status"

step "W0.2" "Registry rejects an invalid token"
status=$(http_status -H "Authorization: Bearer not.a.real.jwt" "$REGISTRY_URL/v1/agents")
assert_eq "401" "$status"

step "W0.3" "Registry accepts a valid token"
status=$(http_status "${AUTH[@]}" "$REGISTRY_URL/v1/agents")
assert_eq "200" "$status"

step "W0.4" "HasPermission is false when no role is assigned"
body=$(curl -s --max-time 2 "${AUTH[@]}" "$REGISTRY_URL/v1/permissions/check?partner_id=$KAI_ID&permission=agent:create&scope_type=workspace&scope_id=$TEST_SCOPE_ID")
assert_eq "False" "$(jpath "$body" "['allowed']" 2>/dev/null || echo missing)"

step "W0.5" "Grant workspace.co_admin to Kai at test scope"
status=$(http_status -X POST "${AUTH[@]}" -H 'Content-Type: application/json' \
  -d "{\"role_slug\":\"workspace.co_admin\",\"scope_type\":\"workspace\",\"scope_id\":\"$TEST_SCOPE_ID\"}" \
  "$REGISTRY_URL/v1/partners/$KAI_ID/roles")
assert_eq "200" "$status"

step "W0.6" "Granted role lets Kai create agents at this scope"
body=$(curl -s --max-time 2 "${AUTH[@]}" "$REGISTRY_URL/v1/permissions/check?partner_id=$KAI_ID&permission=agent:create&scope_type=workspace&scope_id=$TEST_SCOPE_ID")
assert_eq "True" "$(jpath "$body" "['allowed']" 2>/dev/null || echo missing)"

step "W0.7" "Co-admin role does NOT grant workspace:transfer"
body=$(curl -s --max-time 2 "${AUTH[@]}" "$REGISTRY_URL/v1/permissions/check?partner_id=$KAI_ID&permission=workspace:transfer&scope_type=workspace&scope_id=$TEST_SCOPE_ID")
assert_eq "False" "$(jpath "$body" "['allowed']" 2>/dev/null || echo missing)"

step "W0.8" "Granted permission is scope-specific (other scope returns false)"
body=$(curl -s --max-time 2 "${AUTH[@]}" "$REGISTRY_URL/v1/permissions/check?partner_id=$KAI_ID&permission=agent:create&scope_type=workspace&scope_id=cafe0000-0000-0000-0000-000000000002")
assert_eq "False" "$(jpath "$body" "['allowed']" 2>/dev/null || echo missing)"

step "W0.9" "Unknown role slug rejected on assign"
status=$(http_status -X POST "${AUTH[@]}" -H 'Content-Type: application/json' \
  -d "{\"role_slug\":\"workspace.fake_role\",\"scope_type\":\"workspace\",\"scope_id\":\"$TEST_SCOPE_ID\"}" \
  "$REGISTRY_URL/v1/partners/$KAI_ID/roles")
assert_eq "404" "$status"

step "W0.10" "Revoke role removes the assignment"
status=$(http_status -X DELETE "${AUTH[@]}" \
  "$REGISTRY_URL/v1/partners/$KAI_ID/roles/workspace.co_admin?scope_type=workspace&scope_id=$TEST_SCOPE_ID")
assert_eq "200" "$status"

step "W0.11" "After revoke, agent:create permission is false again"
body=$(curl -s --max-time 2 "${AUTH[@]}" "$REGISTRY_URL/v1/permissions/check?partner_id=$KAI_ID&permission=agent:create&scope_type=workspace&scope_id=$TEST_SCOPE_ID")
assert_eq "False" "$(jpath "$body" "['allowed']" 2>/dev/null || echo missing)"

# Schema-level tenant integrity (ADR-0067). Composite (collective_id, id) FKs make
# a cross-tenant reference structurally impossible. Both checks run inside a
# transaction that is rolled back, so they leave no rows behind, and are
# self-contained — they rely only on the seeded `c0` collective, not on any
# runtime persona. (Requires the composite-FK migration applied; run-all.sh does
# `migrate up` before the suite.)
step "W0.12" "Composite FK rejects a cross-tenant reference (ADR-0067)"
xtenant=$(psql_exec -v ON_ERROR_STOP=0 <<'SQL' 2>&1
BEGIN;
INSERT INTO collectives (id, slug, name) VALUES ('11111111-1111-1111-1111-111111111111','w0neg','W0 Neg') ON CONFLICT DO NOTHING;
INSERT INTO partners (id, collective_id, username, display_name) VALUES ('22222222-2222-2222-2222-222222222222','11111111-1111-1111-1111-111111111111','w0neguser','W0 Neg') ON CONFLICT DO NOTHING;
INSERT INTO consent_preferences (collective_id, partner_id, processing_basis, granted)
  SELECT id, '22222222-2222-2222-2222-222222222222', 'analytics', true FROM collectives WHERE slug='c0';
ROLLBACK;
SQL
)
assert_eq "rejected" "$(echo "$xtenant" | grep -q 'violates foreign key constraint' && echo rejected || echo allowed)"

step "W0.13" "Composite FK allows a same-tenant reference"
sametenant=$(psql_exec -v ON_ERROR_STOP=0 <<'SQL' 2>&1
BEGIN;
INSERT INTO partners (id, collective_id, username, display_name)
  SELECT '33333333-3333-3333-3333-333333333333', id, 'w0posuser', 'W0 Pos' FROM collectives WHERE slug='c0';
INSERT INTO consent_preferences (collective_id, partner_id, processing_basis, granted)
  SELECT id, '33333333-3333-3333-3333-333333333333', 'analytics', true FROM collectives WHERE slug='c0';
ROLLBACK;
SQL
)
assert_eq "allowed" "$(echo "$sametenant" | grep -q 'violates foreign key' && echo blocked || echo allowed)"

print_summary
