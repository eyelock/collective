#!/usr/bin/env bash
# 02 — Access Control. Covers owner override, open access, partner-specific
#      deny, and the authentication gates at both concierge and gateway.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 2 — Access Control  ===================================="

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now. The
# owner-override story plays on KAI'S OWN COPIES, resolved by name — copies
# carry the template's ACLs (joke open=full, secret open=denied) and a real
# owner, exactly what this chapter demonstrates.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)
SECRET_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-secret)

broker() {
  local token="$1" agent="$2" tmp
  tmp=$(mktemp)
  STATUS=$(curl -s -o "$tmp" -w "%{http_code}" -X POST "$CONCIERGE_URL/v1/concierge/broker" \
    -H "Content-Type: application/json" \
    -H "Authorization: Bearer $token" \
    -d "{\"agent_id\":\"$agent\"}")
  BODY=$(cat "$tmp")
  rm -f "$tmp"
}

# ---------------------------------------------------------------------------
# 2A — Authentication gate

step "T2.1" "no Authorization header → concierge returns 401"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\"}")
assert_eq "401" "$STATUS"

step "T2.2" "garbage token → concierge returns 401"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer not.a.real.jwt" \
  -d "{\"agent_id\":\"$JOKE_ID\"}")
assert_eq "401" "$STATUS"

step "T2.3" "garbage token → gateway also returns 401 directly (defence in depth)"
STATUS=$(http_status -X POST "$GATEWAY_URL/v1/interactions" \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer not.a.real.jwt" \
  -d "{\"agent_id\":\"$JOKE_ID\"}")
assert_eq "401" "$STATUS"

step "T2.4" "signature-tampered token → gateway returns 401"
# Replace the JWT signature entirely with obviously-bogus bytes.
TAMPERED="${KAI_TOKEN%.*}.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
STATUS=$(http_status -X POST "$GATEWAY_URL/v1/interactions" \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer $TAMPERED" \
  -d "{\"agent_id\":\"$JOKE_ID\"}")
assert_eq "401" "$STATUS"

# ---------------------------------------------------------------------------
# 2B — Open access path

step "T2.5" "Sam → tell-me-a-joke (open access) returns 200"
broker "$SAM_TOKEN" "$JOKE_ID"
assert_eq "200" "$STATUS"

step "T2.6" "  …agent_name in response is tell-me-a-joke"
assert_eq "tell-me-a-joke" "$(jpath "$BODY" "['agent_name']")"

# ---------------------------------------------------------------------------
# 2C — Owner override

step "T2.7" "Kai → tell-me-a-secret (owner) returns 200"
broker "$KAI_TOKEN" "$SECRET_ID"
assert_eq "200" "$STATUS"

step "T2.8" "  …response carries the secret payload"
assert_nonempty "$(jpath "$BODY" "['result']['secret']")"

# ---------------------------------------------------------------------------
# 2D — Partner-specific deny

step "T2.9" "Sam → tell-me-a-secret (denied) returns 403"
broker "$SAM_TOKEN" "$SECRET_ID"
assert_eq "403" "$STATUS"

step "T2.10" "  …reason is the open-deny ACL rule"
assert_eq "open deny" "$(jpath "$BODY" "['reason']")"

step "T2.11" "  …a denied interaction row is still recorded (audit trail)"
sleep 1
LATEST=$(psql_exec -c "
  SELECT status FROM interactions
  WHERE caller_partner = '$SAM_ID' AND agent_id = '$SECRET_ID'
  ORDER BY recorded_at DESC LIMIT 1;")
assert_eq "denied:open deny" "$LATEST"

# ---------------------------------------------------------------------------
# 2E — Registry probes (same logic exposed via the registry API directly)

step "T2.12" "registry /access for Kai+secret returns allowed=true (owner)"
REG=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$SECRET_ID/access")
assert_eq "True" "$(jpath "$REG" "['access']['allowed']")"
step "T2.13" "  …reason is 'owner'"
assert_eq "owner" "$(jpath "$REG" "['access']['reason']")"

step "T2.14" "registry /access for Sam+secret returns allowed=false"
REG=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$SECRET_ID/access")
assert_eq "False" "$(jpath "$REG" "['access']['allowed']")"
step "T2.15" "  …reason is 'open deny'"
assert_eq "open deny" "$(jpath "$REG" "['access']['reason']")"

step "T2.16" "registry /access for Sam+joke returns allowed=true (open full)"
REG=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/access")
assert_eq "True" "$(jpath "$REG" "['access']['allowed']")"
step "T2.17" "  …reason is 'open full'"
assert_eq "open full" "$(jpath "$REG" "['access']['reason']")"

# ---------------------------------------------------------------------------
# 2F — C2 visibility surfaces (effective / preview / live test / history)
# Kai (the owner) is the caller for these owner-facing surfaces; identity comes
# from the forwarded JWT (ADR-0031).

step "T2.18" "Effective ACL for joke shows Sam=full via open"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/acls/effective")
SAM_LEVEL=$(jpython "$RESP" "next(r['level'] for r in d['effective'] if r['username']=='sam')")
assert_eq "full" "$SAM_LEVEL"

step "T2.19" "Effective ACL for secret shows Sam=denied via open"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$SECRET_ID/acls/effective")
SAM_LEVEL=$(jpython "$RESP" "next(r['level'] for r in d['effective'] if r['username']=='sam')")
assert_eq "denied" "$SAM_LEVEL"

step "T2.20" "Effective ACL for secret shows Kai=owner override (no partner row, no open allow)"
KAI_REASON=$(jpython "$RESP" "next(r['reason'] for r in d['effective'] if r['username']=='kai')")
assert_eq "owner" "$KAI_REASON"

step "T2.21" "Preview a denying change to joke — diff shows what would change"
PREV=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"denied"}]}' \
  "$REGISTRY_URL/v1/agents/$JOKE_ID/acls/preview")
SAM_CHANGED=$(jpython "$PREV" "next(r['changed'] for r in d['diff'] if r['username']=='sam')")
assert_eq "True" "$SAM_CHANGED"

step "T2.22" "access/test by username explains Sam's allowed decision on joke"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"caller_username":"sam"}' \
  "$REGISTRY_URL/v1/agents/$JOKE_ID/access/test")
assert_eq "True" "$(jpath "$RESP" "['allowed']")"

step "T2.23" "access/test path includes the 'open ACL' matched step"
OPEN_MATCH=$(jpython "$RESP" "any(p['step']=='open ACL' and p['matched']==True for p in d['path'])")
assert_eq "True" "$OPEN_MATCH"

# ---------------------------------------------------------------------------
# An agent's prompt and runtime address go to those who can edit it. The reads
# give everyone else neither key; the list gives them to nobody.

# fields <json> <expr for the agent object> — which of the two keys it carries.
fields() {
  jpython "$1" "','.join(k for k in ('system_prompt','runtime_url') if k in $2)"
}

step "T2.24" "The owner reads both fields by id and from /access"
assert_eq "system_prompt,runtime_url" "$(fields "$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$SECRET_ID")" d)"
assert_eq "system_prompt,runtime_url" "$(fields "$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$SECRET_ID/access")" "d['agent']")"

step "T2.25" "A refused Partner reads neither"
assert_eq "" "$(fields "$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$SECRET_ID")" d)"
assert_eq "" "$(fields "$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$SECRET_ID/access")" "d['agent']")"

step "T2.26" "A Partner allowed to ask, but not to edit, reads neither"
assert_eq "" "$(fields "$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID")" d)"
assert_eq "" "$(fields "$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/access")" "d['agent']")"

step "T2.27" "The list carries neither for anyone, the owner included"
for TOKEN in "$KAI_TOKEN" "$SAM_TOKEN"; do
  LIST=$(curl -s -H "Authorization: Bearer $TOKEN" "$REGISTRY_URL/v1/agents?limit=200")
  assert_eq "True" "$(jpython "$LIST" "len(d)>0 and all('system_prompt' not in a and 'runtime_url' not in a and 'hosted' in a for a in d)")"
done

step "T2.28" "The internal agent read refuses no token and a member's token"
assert_eq "401" "$(http_status "$REGISTRY_URL/v1/internal/agents/$SECRET_ID/access")"
assert_eq "401" "$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/internal/agents/$SECRET_ID/access")"

print_summary
