#!/usr/bin/env bash
# 01 — First Interaction (happy path).
# Mirrors docs/tutorial/01-first-interaction.md step-for-step.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 1 — First Interaction  ================================="

KAI_ID="00000000-0000-0000-0000-000000000001"
JOKE_ID="10000000-0000-0000-0000-000000000001"

step "T1.1" "acquire Kai's token via password grant"
KAI_TOKEN=$(acquire_token kai dev)
assert_nonempty "$KAI_TOKEN"

step "T1.2" "JWT payload includes partner_id matching Kai's UUID"
CLAIMS=$(decode_jwt "$KAI_TOKEN")
assert_eq "$KAI_ID" "$(jpath "$CLAIMS" "['partner_id']")"

step "T1.3" "JWT issuer is the collective realm"
# EXPECTED_ISSUER overrides when the issuer is pinned (containerized acceptance
# mints via the published port but Keycloak stamps the in-network hostname).
assert_eq "${EXPECTED_ISSUER:-$KEYCLOAK_URL/realms/$REALM}" "$(jpath "$CLAIMS" "['iss']")"

step "T1.4" "JWT audience is the collective-platform client"
assert_eq "collective-platform" "$(jpath "$CLAIMS" "['aud']")"

step "T1.5" "GET /v1/concierge/discover returns at least the two original seed agents"
# Wave 3 C8 added a third seed agent (onboarding-guide). Count grows
# with seeded agents over time — assert the original two by name
# instead of pinning the count.
DISCOVER=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$CONCIERGE_URL/v1/concierge/discover")
HAS_BOTH=$(jpython "$DISCOVER" "all(name in [r['name'] for r in d['results']] for name in ['tell-me-a-joke','tell-me-a-secret'])")
assert_eq "True" "$HAS_BOTH"

step "T1.6" "GET /v1/concierge/discover identifies caller as Kai"
assert_eq "$KAI_ID" "$(jpath "$DISCOVER" "['caller']")"

step "T1.7" "GET /v1/concierge/discover?q=joke returns only joke agents"
# ADR-0095: every partner holds their OWN tell-me-a-joke copy, so the count
# is one-per-partner (and grows with the cast) — assert the result SET is
# all-joke and non-empty rather than pinning the count. The template itself
# is filtered from discover (it's the mould, not a cast).
FILTERED=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$CONCIERGE_URL/v1/concierge/discover?q=joke")
ALL_JOKE=$(jpython "$FILTERED" "len(d['results']) >= 1 and all(r['name']=='tell-me-a-joke' for r in d['results'])")
assert_eq "True" "$ALL_JOKE"

step "T1.7b" "  …and none of them is the collective template"
NO_TEMPLATE=$(jpython "$FILTERED" "all(r['agent_id'] != '10000000-0000-0000-0000-000000000001' for r in d['results'])")
assert_eq "True" "$NO_TEMPLATE"

step "T1.8" "POST /v1/concierge/broker for joke returns HTTP 200"
BROKER_BODY=$(mktemp)
HTTP_CODE=$(curl -s -o "$BROKER_BODY" -w "%{http_code}" -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -d "{\"agent_id\":\"$JOKE_ID\"}")
assert_eq "200" "$HTTP_CODE"

step "T1.9" "broker response status field is 'ok'"
RESP=$(cat "$BROKER_BODY")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T1.10" "broker response carries an interaction_id (UUID-shaped)"
IID=$(jpath "$RESP" "['interaction_id']")
echo "$IID" | grep -Eq '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' && pass || fail "got '$IID'"

step "T1.11" "broker response carries the joke text"
JOKE=$(jpath "$RESP" "['result']['joke']")
assert_nonempty "$JOKE"

poll_until 15 "1" psql_count "interactions WHERE interaction_id = '$IID'"

step "T1.12" "outbox event exists for this interaction"
assert_eq "1" "$(psql_count "outbox_events WHERE id = '$IID'")"

step "T1.13" "interaction was drained from outbox"
assert_eq "1" "$(psql_count "interactions WHERE outbox_id = '$IID'")"

step "T1.14" "the new interaction row reflects Kai as caller and 'ok' status"
LATEST_CALLER=$(psql_exec -c "
  SELECT (SELECT username FROM partners WHERE id = caller_partner) || ':' || status
  FROM interactions ORDER BY recorded_at DESC LIMIT 1;")
assert_eq "kai:ok" "$LATEST_CALLER"

rm -f "$BROKER_BODY"
print_summary
