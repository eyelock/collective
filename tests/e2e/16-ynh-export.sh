#!/usr/bin/env bash
# 16 — YNH export + marketplace.json (Wave 2 C5).
#
# Tests the publish flow end-to-end:
#   - publish an agent — row lands in agent_publications
#   - marketplace.json lists it
#   - per-Partner marketplace.json filters correctly
#   - bundle has the YNH plugin.json shape + collective_agent extension
#     with origin / behaviour and no access list
#   - who is given what: signed-out callers see only public owners, members who
#     cannot edit get no system prompt, hidden agents answer 404 to them
#   - `collective publish -out` writes a harness that released ynh installs
#     (tools/dev/install-ynh.sh, E2E_YNH_DIR), and `bundle verify` passes
#     (skipped outside CI when the registry has no signing key)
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
WORK_DIR=$(mktemp -d)
KAI_VISIBILITY=""
HIDDEN_ID=""
cleanup() {
  rm -rf "$WORK_DIR"
  [ -z "$HIDDEN_ID" ] || psql_exec -c "UPDATE agents SET hidden_at = NULL WHERE id = '$HIDDEN_ID';" >/dev/null
  [ -z "$KAI_VISIBILITY" ] || psql_exec -c "UPDATE partners SET profile_visibility = '$KAI_VISIBILITY' WHERE id = '$KAI_ID';" >/dev/null
}
trap cleanup EXIT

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

set_kai_visibility() {
  curl -s -X PATCH -H 'Content-Type: application/json' -H "Authorization: Bearer $KAI_TOKEN" \
    -d "{\"profile_visibility\":\"$1\"}" "$REGISTRY_URL/v1/partners/kai?collective_id=c0"
}
# listed <listing json>: how many entries are kai's joke agent.
listed() { jpython "$1" "len([p for p in d['plugins'] if p['name']=='kai/tell-me-a-joke'])"; }
# has <json> <object expression> <key>: True when the key is there.
has() { jpython "$1" "'$3' in $2"; }
BUNDLE_URL="$REGISTRY_URL/v1/agents/$JOKE_ID/bundle?collective_id=c0"
KAI_VISIBILITY=$(psql_exec -c "SELECT profile_visibility FROM partners WHERE id = '$KAI_ID';" | xargs)

step "T16.1" "Kai publishes tell-me-a-joke"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/publish")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T16.2" "  …agent_publications row landed"
PUB_COUNT=$(psql_count "agent_publications WHERE agent_id = '$JOKE_ID'")
assert_eq "1" "$PUB_COUNT"

step "T16.2a" "Profile not public: signed out, neither listing has it"
assert_eq "ok" "$(jpath "$(set_kai_visibility collective)" "['status']")"
for path in marketplace.json partners/kai/marketplace.json; do
  step "T16.2b" "  …$path"
  assert_eq "0" "$(listed "$(curl -s "$REGISTRY_URL/v1/$path?collective_id=c0")")"
done

step "T16.2c" "  …and the bundle is 404"
assert_eq "404" "$(http_status "$BUNDLE_URL")"

step "T16.2d" "  …while a member still finds it listed"
assert_eq "1" "$(listed "$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/marketplace.json")")"

step "T16.2e" "Kai makes the profile public"
assert_eq "ok" "$(jpath "$(set_kai_visibility public)" "['status']")"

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

step "T16.11" "Signed out: no system prompt and no access list"
assert_eq "False False" "$(has "$RESP" "d['collective_agent']['behaviour']" system_prompt) $(has "$RESP" "d['collective_agent']" acl_contract)"

step "T16.11f" "A member who cannot edit it: listed, no system prompt"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/partners/kai/marketplace.json")
assert_eq "1" "$(listed "$RESP")"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$BUNDLE_URL")
assert_eq "tell-me-a-joke False" "$(jpath "$RESP" "['name']") $(has "$RESP" "d['collective_agent']['behaviour']" system_prompt)"

step "T16.11g" "The owner: system prompt, still no access list"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$BUNDLE_URL")
assert_eq "True False" "$(has "$RESP" "d['collective_agent']['behaviour']" system_prompt) $(has "$RESP" "d['collective_agent']" acl_contract)"

step "T16.11b" "collective publish -out writes a ynh harness"
BIN="$WORK_DIR/collective"
( cd "$HERE/../../clients/cli" && go build -o "$BIN" . )
cli_kai() {
  COLLECTIVE_CONFIG_DIR="$WORK_DIR/kai" KEYCLOAK_URL="$KEYCLOAK_URL" REALM="$REALM" \
    CLIENT_ID="$CLIENT_ID" REGISTRY_URL="$REGISTRY_URL" "$BIN" "$@"
}
OUT=$(cli_kai login -user kai -password dev 2>&1 && cli_kai publish -out "$WORK_DIR/out" "$JOKE_ID" 2>&1)
HARNESS="$WORK_DIR/out/tell-me-a-joke"
if [ -f "$HARNESS/.agents/harness/plugin.json" ] && [ -s "$HARNESS/AGENTS.md" ] &&
  [ -f "$HARNESS/collective-agent.json" ]; then
  pass
else
  fail "$OUT"
fi

step "T16.11c" "  …and collective bundle verify still passes"
OUT=$(cli_kai bundle verify "$JOKE_ID" 2>&1)
RC=$?
if [ "$RC" -eq 0 ] && grep -q "verified against" <<<"$OUT"; then
  pass
elif [ "$RC" -eq 0 ] && [ -z "${CI:-}" ] && grep -q "^UNSIGNED" <<<"$OUT"; then
  # Signing is optional for the registry; tools/dev/stack.sh starts it without a key.
  skip "signing key not configured"
else
  fail "$OUT"
fi

# Each install gets its own home: nothing of the runner's is read or written.
step "T16.11d" "Released ynh installs it, with the system prompt as instructions"
RELEASES="${E2E_YNH_DIR:-}"
if [ -x "$RELEASES/0.18.2/ynh" ] && [ -x "$RELEASES/0.19.0/ynh" ]; then
  pass
  PROMPT=$(jpath "$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$BUNDLE_URL")" \
    "['collective_agent']['behaviour']['system_prompt']")
  for v in 0.18.2 0.19.0; do
    step "T16.11e" "  …ynh $v"
    # A ynh session this suite may itself run inside must not leak in. ynh uses
    # a local harness in place, so what it installed is what `ls` points at.
    home="$WORK_DIR/ynh-$v"
    mkdir -p "$home"
    if OUT=$(for n in ${!YNH_@}; do unset "$n"; done
      export HOME="$home" YNH_HOME="$home/ynh"
      "$RELEASES/$v/ynh" install "$HARNESS" >/dev/null && "$RELEASES/$v/ynh" ls --format json) &&
      [ "$(jpython "$OUT" "d['harnesses'][0]['name']")" = "tell-me-a-joke" ] &&
      [ "$(cat "$(jpython "$OUT" "d['harnesses'][0]['path']")/AGENTS.md")" = "$PROMPT" ]; then
      pass
    else
      fail "$OUT"
    fi
  done
elif [ -n "${CI:-}" ]; then
  fail "ynh not found: set E2E_YNH_DIR to the folder install-ynh.sh filled"
else
  skip "ynh not found: set E2E_YNH_DIR to the folder install-ynh.sh filled"
fi

step "T16.11h" "Hidden: a member gets 404, the owner still gets the bundle"
HIDDEN_ID="$JOKE_ID"
psql_exec -c "UPDATE agents SET hidden_at = now() WHERE id = '$JOKE_ID';" >/dev/null
assert_eq "404 200" "$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$BUNDLE_URL") $(http_status -H "Authorization: Bearer $KAI_TOKEN" "$BUNDLE_URL")"
step "T16.11i" "  …and no listing has it, the owner's included"
assert_eq "0" "$(listed "$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/marketplace.json")")"
psql_exec -c "UPDATE agents SET hidden_at = NULL WHERE id = '$JOKE_ID';" >/dev/null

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
STATUS=$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$SECRET_ID/bundle")
assert_eq "404" "$STATUS"

step "T16.15" "Unpublish — marketplace listing drops"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/unpublish")
assert_eq "ok" "$(jpath "$RESP" "['status']")"
RESP=$(curl -s "$REGISTRY_URL/v1/marketplace.json?collective_id=c0")
COUNT=$(jpython "$RESP" "len([p for p in d['plugins'] if p['name']=='kai/tell-me-a-joke'])")
assert_eq "0" "$COUNT"

step "T16.16" "  …and bundle is 404 again"
STATUS=$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$BUNDLE_URL")
assert_eq "404" "$STATUS"

print_summary
