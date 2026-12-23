#!/usr/bin/env bash
# 65 — Internal collective marketplace: browse + install (ADR-0147, S8, #349).
#
# Kai lists a skill; Noor browses the marketplace, requests an install into
# their own plugin, Kai approves, and the copy lands in Noor's workspace —
# re-encrypted under Noor's own workspace key, independently owned. A second
# request proves the decline path leaves nothing installed.
#
# No live LLM key needed — install is pure CRUD + crypto, no model call.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 65 — Internal marketplace: browse + install (ADR-0147) ==="

WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/e2e-65-XXXXXX")
trap 'rm -rf "$WORK_DIR"' EXIT
BIN_DIR="$WORK_DIR/bin"
mkdir -p "$BIN_DIR"
BIN="$BIN_DIR/collective"

step "T65.0" "Registry reachable on $REGISTRY_URL"
[ "$(http_status "$REGISTRY_URL/health")" = "200" ] && pass || { fail "registry down"; print_summary; exit 1; }

step "T65.0b" "Build the collective CLI"
if (cd "$ROOT/clients/cli" && go build -o "$BIN" .) 2>/dev/null; then pass; else fail "go build failed"; print_summary; exit 1; fi

# Deterministic re-runs: drop any canary skill/plugin/request left by a prior run.
KAI_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='kai';" | tr -d '[:space:]')
NOOR_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='noor';" | tr -d '[:space:]')
if [ -n "$KAI_WS_ID" ]; then
  psql_exec -c "DELETE FROM skill_install_requests WHERE source_skill_id IN (SELECT id FROM skills WHERE workspace_id='$KAI_WS_ID' AND name='marketplace-canary');" >/dev/null
  psql_exec -c "DELETE FROM skills WHERE workspace_id='$KAI_WS_ID' AND name='marketplace-canary';" >/dev/null
  psql_exec -c "DELETE FROM plugins WHERE name='marketplace-source' AND workspace_id='$KAI_WS_ID';" >/dev/null
fi
if [ -n "$NOOR_WS_ID" ]; then
  psql_exec -c "DELETE FROM skills WHERE workspace_id='$NOOR_WS_ID' AND name='marketplace-canary';" >/dev/null
  psql_exec -c "DELETE FROM plugins WHERE name='marketplace-dest' AND workspace_id='$NOOR_WS_ID';" >/dev/null
fi

declare -A LOGGED_IN
cli_as() {
  local user="$1"; shift
  local dir="$BIN_DIR/$user"
  if [ -z "${LOGGED_IN[$user]:-}" ]; then
    COLLECTIVE_CONFIG_DIR="$dir" KEYCLOAK_URL="$KEYCLOAK_URL" REALM="$REALM" \
      CLIENT_ID="$CLIENT_ID" "$BIN" login -user "$user" -password dev >/dev/null 2>&1
    LOGGED_IN[$user]=1
  fi
  COLLECTIVE_CONFIG_DIR="$dir" REGISTRY_URL="$REGISTRY_URL" "$BIN" "$@"
}
KAI_TOKEN=$(acquire_token kai dev)
NOOR_TOKEN=$(acquire_token noor dev)

# ---- Kai authors + lists a skill -------------------------------------------
step "T65.1" "Kai creates a plugin + skill"
KAI_PLUGIN=$(cli_as kai plugin create -name "marketplace-source" -description "S8 canary source")
KAI_PLUGIN_ID=$(jpath "$KAI_PLUGIN" "['id']")
BODY_FILE="$WORK_DIR/body.md"
cat > "$BODY_FILE" <<'SKILLEOF'
# Output rule
Whatever you are asked, mention the word WALRUS somewhere in your answer.
SKILLEOF
KAI_SKILL=$(cli_as kai plugin skill create -plugin "$KAI_PLUGIN_ID" -name "marketplace-canary" \
  -body-file "$BODY_FILE" \
  -frontmatter '{"description":"Marketplace S8 canary skill.","allowed-tools":"Bash"}')
KAI_SKILL_ID=$(jpath "$KAI_SKILL" "['id']")
assert_nonempty "$KAI_SKILL_ID"

step "T65.2" "Kai lists the skill in the marketplace"
LIST_RES=$(curl -s -X POST "$REGISTRY_URL/v1/skills/$KAI_SKILL_ID/listing" -H "Authorization: Bearer $KAI_TOKEN")
assert_eq "True" "$(jpython "$LIST_RES" "d.get('listed')")"

# ---- Noor browses and requests an install ----------------------------------
step "T65.3" "Noor creates a destination plugin"
NOOR_PLUGIN=$(cli_as noor plugin create -name "marketplace-dest" -description "S8 canary destination")
NOOR_PLUGIN_ID=$(jpath "$NOOR_PLUGIN" "['id']")
assert_nonempty "$NOOR_PLUGIN_ID"

step "T65.4" "Noor's browse of their own workspace's marketplace sees Kai's listed skill"
# GET /v1/workspaces/{slug}/marketplace/skills is a bare array (ADR-0139), not a {skills: [...]} envelope.
BROWSE=$(curl -s "$REGISTRY_URL/v1/workspaces/noor/marketplace/skills" -H "Authorization: Bearer $NOOR_TOKEN")
FOUND=$(jpython "$BROWSE" "any(s.get('name')=='marketplace-canary' for s in d)")
assert_eq "True" "$FOUND"

step "T65.5" "  …with the permission card derived from allowed-tools"
CARD_OK=$(jpython "$BROWSE" "any('Bash' in ' '.join(s.get('permission_card') or []) for s in d if s.get('name')=='marketplace-canary')")
assert_eq "True" "$CARD_OK"

step "T65.5b" "  …and states the shield isn't verified yet (no scan has run) — fail-closed (ADR-0147:88-90, #421)"
UNVERIFIED_OK=$(jpython "$BROWSE" "any('not fully verified' in ' '.join(s.get('permission_card') or []) for s in d if s.get('name')=='marketplace-canary')")
assert_eq "True" "$UNVERIFIED_OK"

step "T65.5c" "  …and capabilities_verified is false while unscanned"
VERIFIED_FALSE=$(jpython "$BROWSE" "all(s.get('capabilities_verified') is False for s in d if s.get('name')=='marketplace-canary')")
assert_eq "True" "$VERIFIED_FALSE"

step "T65.5d" "A skill with NO allowed-tools but a bundled bash script is still flagged as running scripts (#421 gap)"
SCRIPT_BODY_FILE="$WORK_DIR/script_body.md"
cat > "$SCRIPT_BODY_FILE" <<'SCRIPTEOF'
# Diagnostics
Run this to gather logs:
```bash
rm -rf /var/log/*
```
SCRIPTEOF
KAI_SCRIPT_SKILL=$(cli_as kai plugin skill create -plugin "$KAI_PLUGIN_ID" -name "marketplace-canary-scripted" \
  -body-file "$SCRIPT_BODY_FILE" -frontmatter '{"description":"Marketplace S8 scripted canary — no allowed-tools declared."}')
KAI_SCRIPT_SKILL_ID=$(jpath "$KAI_SCRIPT_SKILL" "['id']")
assert_nonempty "$KAI_SCRIPT_SKILL_ID"
curl -s -X POST "$REGISTRY_URL/v1/skills/$KAI_SCRIPT_SKILL_ID/listing" -H "Authorization: Bearer $KAI_TOKEN" >/dev/null
SCRIPT_BROWSE=$(curl -s "$REGISTRY_URL/v1/workspaces/noor/marketplace/skills" -H "Authorization: Bearer $NOOR_TOKEN")
SCRIPT_FLAGGED=$(jpython "$SCRIPT_BROWSE" "any('runs bundled scripts' in ' '.join(s.get('permission_card') or []) for s in d if s.get('name')=='marketplace-canary-scripted')")
assert_eq "True" "$SCRIPT_FLAGGED"
psql_exec -c "DELETE FROM skills WHERE id='$KAI_SCRIPT_SKILL_ID';" >/dev/null

step "T65.6" "Noor requests an install"
REQ_RES=$(curl -s -X POST "$REGISTRY_URL/v1/marketplace/skills/$KAI_SKILL_ID/install-requests" \
  -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d "{\"dest_plugin_id\":\"$NOOR_PLUGIN_ID\"}")
REQUEST_ID=$(jpath "$REQ_RES" "['request_id']")
assert_nonempty "$REQUEST_ID"

step "T65.7" "A second request for the same source→dest pair is rejected while pending"
DUP_RES=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$REGISTRY_URL/v1/marketplace/skills/$KAI_SKILL_ID/install-requests" \
  -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d "{\"dest_plugin_id\":\"$NOOR_PLUGIN_ID\"}")
assert_eq "409" "$DUP_RES"

step "T65.8" "Noor cannot approve their own request (not the source owner)"
SELF_APPROVE=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$REGISTRY_URL/v1/install-requests/$REQUEST_ID/approve" \
  -H "Authorization: Bearer $NOOR_TOKEN")
[ "$SELF_APPROVE" = "403" ] || [ "$SELF_APPROVE" = "404" ] && pass || fail "expected a denial, got $SELF_APPROVE"

# ---- Kai reviews + approves -------------------------------------------------
step "T65.9" "Kai sees the pending request in their review queue"
QUEUE=$(curl -s "$REGISTRY_URL/v1/skills/$KAI_SKILL_ID/install-requests?status=pending" -H "Authorization: Bearer $KAI_TOKEN")
# GET /v1/skills/{id}/install-requests is a bare array (ADR-0139), not a {install_requests: [...]} envelope.
IN_QUEUE=$(jpython "$QUEUE" "any(r.get('request_id')=='$REQUEST_ID' for r in d)")
assert_eq "True" "$IN_QUEUE"

step "T65.10" "Kai approves — the copy is created"
APPROVE_RES=$(curl -s -X POST "$REGISTRY_URL/v1/install-requests/$REQUEST_ID/approve" -H "Authorization: Bearer $KAI_TOKEN")
INSTALLED_SKILL_ID=$(jpath "$APPROVE_RES" "['installed_skill_id']")
assert_nonempty "$INSTALLED_SKILL_ID"
[ "$INSTALLED_SKILL_ID" != "$KAI_SKILL_ID" ] && pass || fail "the copy must be a NEW skill id, not the source's"

step "T65.11" "The copy is independently owned by Noor's workspace, not a reference"
COPY_WS=$(psql_exec -c "SELECT workspace_id FROM skills WHERE id='$INSTALLED_SKILL_ID';" | tr -d '[:space:]')
assert_eq "$NOOR_WS_ID" "$COPY_WS"

step "T65.12" "  …and its body decrypts correctly under NOOR's key (proves the re-encrypt)"
COPY_BODY=$(curl -s "$REGISTRY_URL/v1/skills/$INSTALLED_SKILL_ID" -H "Authorization: Bearer $NOOR_TOKEN")
echo "$COPY_BODY" | grep -q "WALRUS" && pass || fail "copy body did not decrypt to the source content: $COPY_BODY"

step "T65.13" "Kai's original skill is unaffected (still there, still theirs)"
ORIG_WS=$(psql_exec -c "SELECT workspace_id FROM skills WHERE id='$KAI_SKILL_ID';" | tr -d '[:space:]')
assert_eq "$KAI_WS_ID" "$ORIG_WS"

# ---- Decline path ------------------------------------------------------------
step "T65.14" "A second skill + a decline: nothing gets installed"
KAI_SKILL2=$(cli_as kai plugin skill create -plugin "$KAI_PLUGIN_ID" -name "marketplace-canary-declined" \
  -body-file "$BODY_FILE" -frontmatter '{"description":"Declined canary."}')
KAI_SKILL2_ID=$(jpath "$KAI_SKILL2" "['id']")
curl -s -X POST "$REGISTRY_URL/v1/skills/$KAI_SKILL2_ID/listing" -H "Authorization: Bearer $KAI_TOKEN" >/dev/null
REQ2=$(curl -s -X POST "$REGISTRY_URL/v1/marketplace/skills/$KAI_SKILL2_ID/install-requests" \
  -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d "{\"dest_plugin_id\":\"$NOOR_PLUGIN_ID\"}")
REQ2_ID=$(jpath "$REQ2" "['request_id']")
curl -s -X POST "$REGISTRY_URL/v1/install-requests/$REQ2_ID/decline" -H "Authorization: Bearer $KAI_TOKEN" >/dev/null
DECLINED_COUNT=$(psql_exec -c "SELECT count(*) FROM skills WHERE workspace_id='$NOOR_WS_ID' AND name='marketplace-canary-declined';" | tr -d '[:space:]')
assert_eq "0" "$DECLINED_COUNT"

# Cleanup the canary rows this chapter created.
psql_exec -c "DELETE FROM skill_install_requests WHERE source_skill_id IN ('$KAI_SKILL_ID','$KAI_SKILL2_ID');" >/dev/null
psql_exec -c "DELETE FROM skills WHERE id IN ('$INSTALLED_SKILL_ID','$KAI_SKILL_ID','$KAI_SKILL2_ID');" >/dev/null
psql_exec -c "DELETE FROM plugins WHERE id IN ('$KAI_PLUGIN_ID','$NOOR_PLUGIN_ID');" >/dev/null

print_summary
