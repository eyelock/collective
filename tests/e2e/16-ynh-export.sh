#!/usr/bin/env bash
# 16 — YNH export + marketplace.json (Wave 2 C5).
#
# Tests the publish flow end-to-end:
#   - publish an agent — row lands in agent_publications
#   - marketplace.json lists it
#   - per-Partner marketplace.json filters correctly
#   - bundle has the YNH plugin.json shape + collective_agent extension
#     with origin / behaviour / acl_contract
#   - unpublish — marketplace listings no longer include it
#   - bundle 404s when not published
#   - re-publish refreshes published_at without duplicating row
#   - non-owner cannot publish someone else's agent
#
# Idempotent — cleans publications + leaves seed agents alone.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 16 — YNH Export ======================================="

SAM_ID="00000000-0000-0000-0000-000000000003"
KAI_ID="00000000-0000-0000-0000-000000000001"
KAI_TOKEN=$(acquire_token kai) # owner — forwarded to registry for publish/unpublish (ADR-0031)
SAM_TOKEN=$(acquire_token sam) # non-owner — used for the denied-publish test

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)
SECRET_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-secret)

# Reset state for deterministic runs
psql_exec -c "DELETE FROM agent_publications;" >/dev/null

step "T16.1" "Kai publishes tell-me-a-joke"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/publish")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T16.2" "  …agent_publications row landed"
PUB_COUNT=$(psql_count "agent_publications WHERE agent_id = '$JOKE_ID'")
assert_eq "1" "$PUB_COUNT"

step "T16.3" "marketplace.json lists it"
RESP=$(curl -s "$REGISTRY_URL/v1/marketplace.json?collective_id=c0")
COUNT=$(jpython "$RESP" "len([p for p in d['plugins'] if p['name']=='kai/tell-me-a-joke'])")
assert_eq "1" "$COUNT"

step "T16.4" "  …with the bundle URL"
URL=$(jpython "$RESP" "[p['source'] for p in d['plugins'] if p['name']=='kai/tell-me-a-joke'][0]")
echo "$URL" | grep -q "/v1/agents/$JOKE_ID/bundle" && pass || fail "unexpected bundle URL: $URL"

step "T16.5" "Per-Partner marketplace filters to kai"
RESP=$(curl -s "$REGISTRY_URL/v1/partners/kai/marketplace.json?collective_id=c0")
assert_eq "kai" "$(jpath "$RESP" "['name']")"
COUNT=$(jpython "$RESP" "len(d['plugins'])")
assert_eq "1" "$COUNT"

step "T16.6" "  …and sam's marketplace is empty (he hasn't published)"
RESP=$(curl -s "$REGISTRY_URL/v1/partners/sam/marketplace.json?collective_id=c0")
COUNT=$(jpython "$RESP" "len(d['plugins'])")
assert_eq "0" "$COUNT"

step "T16.7" "Bundle shape — name + version + author present"
RESP=$(curl -s "$REGISTRY_URL/v1/agents/$JOKE_ID/bundle?collective_id=c0")
assert_eq "tell-me-a-joke" "$(jpath "$RESP" "['name']")"
[ -n "$(jpath "$RESP" "['version']")" ] && pass || fail "no version"

step "T16.8" "  …\$schema points at the YNH plugin schema"
SCHEMA=$(jpath "$RESP" "['\$schema']")
echo "$SCHEMA" | grep -q "ynh/schema/plugin" && pass || fail "schema: $SCHEMA"

step "T16.9" "  …collective_agent.origin includes agent_id + collective_slug"
assert_eq "$JOKE_ID" "$(jpath "$RESP" "['collective_agent']['origin']['agent_id']")"
assert_eq "c0" "$(jpath "$RESP" "['collective_agent']['origin']['collective_slug']")"
assert_eq "kai" "$(jpath "$RESP" "['collective_agent']['origin']['owner_username']")"

step "T16.10" "  …collective_agent.behaviour includes response_field"
[ -n "$(jpath "$RESP" "['collective_agent']['behaviour']['response_field']")" ] && pass || fail "no response_field"

step "T16.11" "  …acl_contract is present (joke agent has at least one rule)"
ACLS=$(jpython "$RESP" "len(d['collective_agent']['acl_contract'])")
[ "$ACLS" -ge "1" ] && pass || fail "acl_contract empty"

step "T16.12" "Re-publish — row count stays 1, published_at refreshes"
BEFORE=$(psql_exec -c "SELECT EXTRACT(EPOCH FROM published_at)::bigint FROM agent_publications WHERE agent_id = '$JOKE_ID';" | xargs)
sleep 1
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/publish" >/dev/null
PUB_COUNT=$(psql_count "agent_publications WHERE agent_id = '$JOKE_ID'")
assert_eq "1" "$PUB_COUNT"
AFTER=$(psql_exec -c "SELECT EXTRACT(EPOCH FROM published_at)::bigint FROM agent_publications WHERE agent_id = '$JOKE_ID';" | xargs)
[ "$AFTER" -gt "$BEFORE" ] && pass || fail "published_at didn't advance (before=$BEFORE after=$AFTER)"

step "T16.13" "Non-owner (sam) cannot publish kai's agent"
STATUS=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/publish")
assert_eq "403" "$STATUS"

step "T16.14" "Bundle for unpublished agent 404s"
STATUS=$(http_status "$REGISTRY_URL/v1/agents/$SECRET_ID/bundle?collective_id=c0")
assert_eq "404" "$STATUS"

step "T16.15" "Unpublish — marketplace listing drops"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/unpublish")
assert_eq "ok" "$(jpath "$RESP" "['status']")"
RESP=$(curl -s "$REGISTRY_URL/v1/marketplace.json?collective_id=c0")
COUNT=$(jpython "$RESP" "len([p for p in d['plugins'] if p['name']=='kai/tell-me-a-joke'])")
assert_eq "0" "$COUNT"

step "T16.16" "  …and bundle is 404 again"
STATUS=$(http_status "$REGISTRY_URL/v1/agents/$JOKE_ID/bundle?collective_id=c0")
assert_eq "404" "$STATUS"

print_summary
