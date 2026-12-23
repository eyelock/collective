#!/usr/bin/env bash
# 12 — Permission changes are live (Wave 1 C2).
#
# Flagship demonstration of C2's exit criterion: edit ACL → next interaction
# reflects the change with no service restart. Plus the new C2 surfaces:
# audit history, the explained-decision access/test endpoint.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 12 — Permission changes are live ======================"

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"

# Kai (the joke agent's owner) makes the registry calls; identity comes from
# the forwarded JWT (ADR-0031).
KAI_TOKEN=$(acquire_token kai)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

# Restore the seeded "open=full" baseline so the test is idempotent.
# (Earlier C2 smoke runs may have left history rows + altered ACLs.)
curl -s -H "Authorization: Bearer $KAI_TOKEN" -XPUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  "$REGISTRY_URL/v1/agents/$JOKE_ID/acls" >/dev/null

step "T12.1" "Baseline — Sam calls tell-me-a-joke → 200"
SAM_TOKEN=$(acquire_token sam)
STATUS=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\"}" "$GATEWAY_URL/v1/interactions")
assert_eq "200" "$STATUS"

step "T12.2" "Effective ACL shows Sam allowed via open=full"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/acls/effective")
SAM_REASON=$(jpython "$RESP" "next(r['reason'] for r in d['effective'] if r['username']=='sam')")
assert_eq "open full" "$SAM_REASON"

step "T12.3" "Preview a denying change — diff shows Sam would lose access"
PREV=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" -XPOST -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"denied"}]}' \
  "$REGISTRY_URL/v1/agents/$JOKE_ID/acls/preview")
SAM_CHANGED=$(jpython "$PREV" "next(r['changed'] for r in d['diff'] if r['username']=='sam')")
assert_eq "True" "$SAM_CHANGED"

step "T12.4" "Apply the change — open=denied — with reason"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" -XPUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"denied"}],"reason":"T12 lockdown"}' \
  "$REGISTRY_URL/v1/agents/$JOKE_ID/acls")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T12.5" "Audit history shows the change with reason + before/after"
HIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/acls/history")
# GET /v1/agents/{id}/acls/history is a bare array (ADR-0139), not a {agent_id,history: [...]} envelope.
LATEST_REASON=$(jpython "$HIST" "d[0]['reason']")
assert_eq "T12 lockdown" "$LATEST_REASON"

step "T12.6" "Sam's next call returns 403 — no service restart, no token refresh"
STATUS=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\"}" "$GATEWAY_URL/v1/interactions")
assert_eq "403" "$STATUS"

step "T12.7" "Live test confirms Sam would be denied + explains why"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" -XPOST -H 'Content-Type: application/json' \
  -d '{"caller_username":"sam"}' \
  "$REGISTRY_URL/v1/agents/$JOKE_ID/access/test")
assert_eq "False" "$(jpath "$RESP" "['allowed']")"

step "T12.8" "Decision path includes the 'open ACL' matched=true row"
OPEN_MATCH=$(jpython "$RESP" "any(p['step']=='open ACL' and p['matched']==True for p in d['path'])")
assert_eq "True" "$OPEN_MATCH"

step "T12.9" "Restore open=full — Sam's calls succeed again"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" -XPUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}],"reason":"T12 restore"}' \
  "$REGISTRY_URL/v1/agents/$JOKE_ID/acls")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T12.10" "Sam can call again → 200 (same JWT, no restart)"
STATUS=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\"}" "$GATEWAY_URL/v1/interactions")
assert_eq "200" "$STATUS"

print_summary
