#!/usr/bin/env bash
# 41 — Skills + YNH Integration (ADR-0062, Track D).
#
# Exercises the full plugin/skill flow:
#   collective plugin create / list
#   collective plugin skill create / list / attach / detach
#   spec conformance (ADR-0081): bad frontmatter 400s, name auto-kebabs,
#     warnings are surfaced, non-conformant export is blocked with 422
#   collective workspace token create / list / revoke
#   git clone via HTTP Basic + PAT
#   bundle content: plugin.json, .agents/harness/plugin.json, AGENTS.md, SKILL.md,
#     CHECKSUMS.sha256, .sig
#   `ynh install` itself, over TLS, with the two ynh versions that
#     tools/dev/install-ynh.sh puts under $E2E_YNH_DIR
#
# Outside CI the ynh and signing steps skip when ynh or the signing key is not
# set up. In CI (CI=true) both are required.
#   runtime stores (ADR-0082 binding, narrowed by ADR-0085): a store bound to the agent
#     is the RUNTIME grain — it does NOT travel in the bundle (no agents/<slug>/references/);
#     packaging moved to the skill grain (asserted in ch47); the binding still unbinds
#   encryption at rest (body_encrypted is not plaintext)
#   expired PAT returns 401

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 41 — Skills + YNH Integration ========================="

# One per-run scratch directory holds the CLI binary, per-user config dirs, the
# skill body file, and the git clone. A single mktemp -d (whose suffix IS the
# trailing randomised component) plus one EXIT trap avoids two foot-guns that
# made this chapter flake when the suite ran repeatedly:
#   1. `mktemp /tmp/skill-XXXXXX.md` does NOT randomise on BSD/macOS — the X's
#      must be the trailing characters, so the literal ".md" suffix makes mktemp
#      emit "skill-XXXXXX.md" once and then fail "File exists" on every later run.
#   2. Multiple `trap ... EXIT` statements clobber each other (only the last
#      survives), so earlier temp paths leaked and accumulated across runs.
WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/e2e-41-XXXXXX")
TLS_PID=""
trap '[ -n "$TLS_PID" ] && kill "$TLS_PID" 2>/dev/null; rm -rf "$WORK_DIR"' EXIT

# For what a developer's machine may lack and CI must not.
required_in_ci() {
  if [ -n "${CI:-}" ]; then fail "$1"; else skip "$1"; fi
}

# Build the CLI once.
BIN_DIR="$WORK_DIR/bin"
mkdir -p "$BIN_DIR"
BIN="$BIN_DIR/collective"

# Kai's tell-me-a-joke COPY, used by the bundle-signature steps. ADR-0095:
# the fixed UUID …0001 is a collective TEMPLATE now; Kai's own copy (fresh
# UUID, backfilled) is what he can publish/sign. Resolved via SQL — this
# chapter has no bearer token in scope at this point.
JOKE_ID=$(psql_exec -c "SELECT a.id FROM agents a JOIN partners p ON p.id = a.owner_partner WHERE p.username = 'kai' AND a.name = 'tell-me-a-joke';" | tr -d '[:space:]')

step "T41.0" "Registry is reachable on $REGISTRY_URL"
if [ "$(http_status "$REGISTRY_URL/health")" = "200" ]; then
  pass
else
  fail "registry not reachable at $REGISTRY_URL — start it via 'make dev' (mprocs proc 'registry')"
  print_summary; exit 1
fi

step "T41.0b" "Build the collective CLI from source"
if (cd "$ROOT/clients/cli" && go build -o "$BIN" .) 2>/dev/null; then
  pass
else
  fail "go build failed"
  print_summary; exit 1
fi

# Idempotency: plugin and skill names are unique within a workspace, so a prior
# run's rows (which survive — skills are workspace-scoped, not plugin-scoped, so
# they do not cascade with the plugin) make `plugin create` / `skill create`
# fail with a duplicate-key 500 on the next run. Clear this chapter's test rows
# in Kai's workspace on entry so repeated suite runs are deterministic.
#   • Detach any agent from the test plugin FIRST: the composite FK
#     agents(collective_id,plugin_id)→plugins is ON DELETE SET NULL, which would
#     try to NULL the NOT NULL collective_id and abort the plugin delete. Nulling
#     plugin_id alone (single column) sidesteps that.
#   • Skills are workspace-scoped (unique on (workspace_id,name)) and do not
#     cascade with the plugin, so delete them explicitly.
#   • PATs are unique on token_hash (not name) — they accumulate harmlessly.
KAI_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='kai';" | tr -d '[:space:]')
if [ -n "$KAI_WS_ID" ]; then
  psql_exec -c "UPDATE agents SET plugin_id=NULL WHERE plugin_id IN (SELECT id FROM plugins WHERE name='property-advisor' AND workspace_id='$KAI_WS_ID');" >/dev/null
  # Conformance-test skills (ADR-0081) are workspace-scoped too; clear any that a
  # failed prior run left behind so name-unique inserts below stay deterministic.
  psql_exec -c "DELETE FROM skills WHERE workspace_id='$KAI_WS_ID' AND name IN ('property-law','property-notes','warns-skill','legacy-broken');" >/dev/null
  psql_exec -c "DELETE FROM plugins WHERE name IN ('property-advisor','e2e41-renamed','e2e41-newer') AND workspace_id='$KAI_WS_ID';" >/dev/null
fi
psql_exec -c "DELETE FROM plugins WHERE name='e2e41-elsewhere';" >/dev/null

# The agents, skills and plugin of the T41.19c steps.
wd_cleanup() {
  psql_exec -c "UPDATE agents SET plugin_id=NULL WHERE name LIKE 'e2e41-wd-%';" >/dev/null
  psql_exec -c "DELETE FROM notifications WHERE notification_type='agent_withdrawn' AND subject_id IN (SELECT id FROM agents WHERE name LIKE 'e2e41-wd-%');" >/dev/null
  psql_exec -c "DELETE FROM agents WHERE name LIKE 'e2e41-wd-%';" >/dev/null
  psql_exec -c "DELETE FROM skills WHERE name LIKE 'e2e41-wd-%';" >/dev/null
  psql_exec -c "DELETE FROM plugins WHERE name='e2e41-wd';" >/dev/null
}
wd_cleanup
if [ -n "$KAI_WS_ID" ]; then
  # ADR-0082 grounding store (+ its items/bindings cascade): clear so a re-run binds fresh.
  psql_exec -c "DELETE FROM stores WHERE name='Grounding Store' AND workspace_id='$KAI_WS_ID';" >/dev/null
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

# ---- Create plugin ----------------------------------------------------------

step "T41.1" "Kai creates a plugin in her workspace"
PLUGIN=$(cli_as kai plugin create -name "property-advisor" -description "Property expertise")
PLUGIN_ID=$(jpath "$PLUGIN" "['id']")
assert_nonempty "$PLUGIN_ID"

step "T41.2" "Plugin list shows the new plugin"
LIST=$(cli_as kai plugin list)
assert_eq "property-advisor" "$(jpython "$LIST" "next(p['name'] for p in d['plugins'] if p['id']=='$PLUGIN_ID')")"

# A second, newer plugin in the same workspace. Every address below names the
# first, older one, and has to give that one.
NEWER=$(cli_as kai plugin create -name "e2e41-newer" -description "The newer plugin")
NEWER_ID=$(jpath "$NEWER" "['id']")
assert_nonempty "$NEWER_ID"

# ---- Create skill -----------------------------------------------------------

step "T41.3" "Kai creates a skill with a body file"
BODY_FILE="$WORK_DIR/skill-body.md"
cat > "$BODY_FILE" <<'SKILLEOF'
Search for and answer questions about New Zealand property law and market conditions.

## Key topics
- LIM reports and title searches
- Auction and tender processes

## Gotchas
- Regulations differ by council; always confirm the relevant territorial authority.
SKILLEOF

FM='{"description":"Property law and market expertise for NZ buyers","license":"Proprietary","compatibility":["claude"],"x-custom-key":"round-tripped"}'
SKILL=$(cli_as kai plugin skill create \
  -plugin "$PLUGIN_ID" \
  -name "property-law" \
  -body-file "$BODY_FILE" \
  -frontmatter "$FM")
SKILL_ID=$(jpath "$SKILL" "['id']")
assert_nonempty "$SKILL_ID"

step "T41.4" "Body is stored encrypted (not plaintext in DB)"
RAW=$(psql_exec -c "SELECT encode(body_encrypted,'escape') FROM skills WHERE id='$SKILL_ID'")
# The encrypted blob should not contain the literal phrase from the body
if echo "$RAW" | grep -q "property law"; then
  fail "body_encrypted appears to contain plaintext"
else
  pass
fi

step "T41.5" "Skill list shows the new skill with frontmatter"
SKILLS=$(cli_as kai plugin skill list -plugin "$PLUGIN_ID")
assert_eq "property-law" "$(jpython "$SKILLS" "next(s['name'] for s in d['skills'] if s['id']=='$SKILL_ID')")"

# Verify unknown key round-trips through frontmatter
assert_eq "round-tripped" "$(jpython "$SKILLS" "next(s['frontmatter'].get('x-custom-key','') for s in d['skills'] if s['id']=='$SKILL_ID')")"

# ---- Spec conformance (ADR-0081) -------------------------------------------
# The registry validates every skill against the agentskills.io conformance set
# on create/update. Errors → 400 with the failing field named; warnings → saved
# but returned; a mechanically-off name is auto-corrected (kebab-cased).

step "T41.5a" "A skill with no description is rejected, naming the field"
BAD_OUT=$(cli_as kai plugin skill create \
  -plugin "$PLUGIN_ID" \
  -name "no-desc" \
  -body-file "$BODY_FILE" \
  -frontmatter '{"license":"MIT"}' 2>&1 || true)
# CLI exits non-zero on 400 and prints the findings envelope; the message must
# name the offending field honestly (no jargon dump).
if echo "$BAD_OUT" | grep -qi "description"; then
  pass
else
  fail "expected a 'description' finding, got: $BAD_OUT"
fi

step "T41.5b" "A non-kebab name is auto-corrected rather than rejected"
KEBAB=$(cli_as kai plugin skill create \
  -plugin "$PLUGIN_ID" \
  -name "Property Notes" \
  -body-file "$BODY_FILE" \
  -frontmatter '{"description":"Short notes on property"}')
KEBAB_ID=$(jpath "$KEBAB" "['id']")
assert_eq "property-notes" "$(jpath "$KEBAB" "['name']")"
# Clean up so re-runs stay idempotent (workspace-scoped unique name).
psql_exec -c "DELETE FROM skills WHERE id='$KEBAB_ID';" >/dev/null

step "T41.5c" "An overlong description saves but returns a warning"
LONG_DESC=$(python3 -c "print('x'*200)")
WARN=$(cli_as kai plugin skill create \
  -plugin "$PLUGIN_ID" \
  -name "warns-skill" \
  -body-file "$BODY_FILE" \
  -frontmatter "{\"description\":\"$LONG_DESC\"}")
WARN_ID=$(jpath "$WARN" "['id']")
assert_nonempty "$WARN_ID"
# The success response surfaces the warning, keyed by field.
if echo "$WARN" | grep -qi "warning\|description"; then
  pass
else
  fail "expected a warning surfaced in the response, got: $WARN"
fi
# Confirm it really persisted (warning is not a rejection), then clean up.
WARN_LIST=$(cli_as kai plugin skill list -plugin "$PLUGIN_ID")
assert_eq "warns-skill" "$(jpython "$WARN_LIST" "next((s['name'] for s in d['skills'] if s['id']=='$WARN_ID'), '')")"
psql_exec -c "DELETE FROM skills WHERE id='$WARN_ID';" >/dev/null

# ---- Get agent ID and assign it to the plugin --------------------------------

AGENT_LIST=$(cli_as kai workspace agent list)
AGENT_ID=$(jpython "$AGENT_LIST" "d['agents'][0]['agent_id']")
assert_nonempty "$AGENT_ID"

# Assign the agent to the plugin so it appears in bundle assembly.
cli_as kai plugin set-agent -plugin "$PLUGIN_ID" -agent "$AGENT_ID" >/dev/null

# ---- Attach / detach skill --------------------------------------------------

step "T41.6" "Attach skill to agent"
ATTACH=$(cli_as kai plugin skill attach -agent "$AGENT_ID" -skill "$SKILL_ID")
assert_eq "ok" "$(jpath "$ATTACH" "['status']")"

step "T41.7" "Attach is idempotent (second attach succeeds)"
ATTACH2=$(cli_as kai plugin skill attach -agent "$AGENT_ID" -skill "$SKILL_ID")
assert_eq "ok" "$(jpath "$ATTACH2" "['status']")"

step "T41.8" "Detach skill from agent"
DETACH=$(cli_as kai plugin skill detach -agent "$AGENT_ID" -skill "$SKILL_ID")
assert_eq "ok" "$(jpath "$DETACH" "['status']")"

step "T41.9" "Detach of already-detached skill returns 404"
if cli_as kai plugin skill detach -agent "$AGENT_ID" -skill "$SKILL_ID" >/dev/null 2>&1; then
  fail "expected non-zero exit for detach of non-attached skill"
else
  pass
fi

# Re-attach so the git bundle has a skill to render.
cli_as kai plugin skill attach -agent "$AGENT_ID" -skill "$SKILL_ID" >/dev/null

# ---- Runtime store (ADR-0082 binding, narrowed by ADR-0085) -----------------
# A store bound to the agent is now the RUNTIME grain: it is available to the agent live
# at runtime and does NOT travel in the bundle download (the packaging grain is the skill,
# ADR-0085). The binding lifecycle still works; the bundle assertions (T41.16b) prove the
# agent bundle no longer carries agents/<slug>/references/.
step "T41.5b" "Kai creates a store, adds a file, and binds it to the agent (runtime grain)"
GC=$(cli_as kai store create -name "Grounding Store")
GC_ID=$(jpath "$GC" "['store_id']")
assert_nonempty "$GC_ID"
GC_BODY="$WORK_DIR/grounding-ref.md"
cat > "$GC_BODY" <<'GROUNDEOF'
# Auckland zoning quick-reference
Single House Zone vs Mixed Housing Urban — what a buyer must check.
GROUNDEOF
cli_as kai store upload -store "$GC_ID" -file "$GC_BODY" >/dev/null
cli_as kai store link   -store "$GC_ID" -url "https://www.aucklandcouncil.govt.nz/unitary-plan" -title "Unitary Plan" >/dev/null
# Bind the store to the agent BY NAME (the -agent flag resolves name -> id; no UUIDs).
AGENT_NAME=$(jpython "$AGENT_LIST" "d['agents'][0]['name']")
BIND_OUT=$(cli_as kai store bind -store "$GC_ID" -agent "$AGENT_NAME")
assert_eq "ok" "$(jpath "$BIND_OUT" "['status']")"

step "T41.5c" "Kai packages the same store WITH THE SKILL (ADR-0085, by name)"
# The packaging grain: the store's items ship in every bundle that carries the skill,
# flat under skills/<name>/references/. -skill resolves name -> id (no UUIDs).
SKILL_BIND=$(cli_as kai store bind -store "$GC_ID" -skill "property-law")
assert_eq "ok" "$(jpath "$SKILL_BIND" "['status']")"

# ---- PAT issuance -----------------------------------------------------------

step "T41.10" "Create a PAT"
PAT_RESP=$(cli_as kai workspace token create -name "ci-clone-token")
PAT_VALUE=$(jpath "$PAT_RESP" "['token']")
PAT_ID=$(jpath "$PAT_RESP" "['id']")
assert_nonempty "$PAT_VALUE"
# Token must begin with the cpt_ prefix
if [[ "$PAT_VALUE" != cpt_* ]]; then
  fail "PAT does not start with cpt_ prefix: $PAT_VALUE"
fi
pass

step "T41.11" "Token list shows the new token (value masked)"
TLIST=$(cli_as kai workspace token list)
assert_nonempty "$(jpython "$TLIST" "next(t['id'] for t in d['tokens'] if t['id']=='$PAT_ID')")"

# ---- Expired PAT returns 401 ------------------------------------------------

# Collective slug is fixed in seed data; workspace slug matches Kai's username.
COLLECTIVE_SLUG="c0"
KAI_WS_SLUG="kai"
# The path under the registry of kai's older plugin.
BUNDLE_PATH="git/$COLLECTIVE_SLUG/$KAI_WS_SLUG/$PLUGIN_ID"

step "T41.12" "Expired PAT is rejected with 401"
PAST="2020-01-01T00:00:00Z"
EXP_RESP=$(cli_as kai workspace token create -name "expired-token" -expires "$PAST")
EXP_VALUE=$(jpath "$EXP_RESP" "['token']")
HTTP_CODE=$(curl -s -o /dev/null -w "%{http_code}" \
  -u "kai:$EXP_VALUE" \
  "$REGISTRY_URL/$BUNDLE_PATH/info/refs?service=git-upload-pack")
assert_eq "401" "$HTTP_CODE"

# ---- Export conformance gate (ADR-0081) -------------------------------------
# A signed bundle must never ship a non-conformant skill. We plant a skill that
# bypasses the create-handler gate (inserted straight into the DB, as a legacy /
# pre-validation row would be) — valid ciphertext copied from property-law but
# frontmatter with no description — attach it, and confirm the export is BLOCKED
# with 422 rather than shipping a broken SKILL.md. Then we remove it so the rest
# of the chapter's clone (conformant skill only) still succeeds.

step "T41.12a" "Export is blocked (422) when a skill is non-conformant"
# Insert without RETURNING (its trailing INSERT command-tag would contaminate a
# -tA capture), then read the id back by its unique name.
# A skill row needs its live version (ADR-0186), and the export reads the live
# version, so both are planted in one statement (the FKs between them defer).
psql_exec -c "WITH src AS (SELECT * FROM skills WHERE id='$SKILL_ID'), ids AS (SELECT gen_random_uuid() AS vid), sk AS (INSERT INTO skills (workspace_id, collective_id, name, frontmatter, body_encrypted, body_iv, live_version_id) SELECT workspace_id, collective_id, 'legacy-broken', '{}'::jsonb, body_encrypted, body_iv, ids.vid FROM src, ids RETURNING id) INSERT INTO skill_versions (id, skill_id, collective_id, seq, name, frontmatter, body_encrypted, body_iv, content_hash) SELECT ids.vid, sk.id, src.collective_id, 1, 'legacy-broken', '{}'::jsonb, src.body_encrypted, src.body_iv, 'unhashed:e2e' FROM src, ids, sk;" >/dev/null
BAD_SKILL_ID=$(psql_exec -c "SELECT id FROM skills WHERE name='legacy-broken' AND workspace_id='$KAI_WS_ID';" | tr -d '[:space:]')
psql_exec -c "INSERT INTO agent_skills (collective_id, agent_id, skill_id, enabled) SELECT collective_id, '$AGENT_ID', id, true FROM skills WHERE id='$BAD_SKILL_ID';" >/dev/null
EXPORT_CODE=$(curl -s -o /dev/null -w "%{http_code}" \
  -u "kai:$PAT_VALUE" \
  "$REGISTRY_URL/$BUNDLE_PATH?format=zip")
assert_eq "422" "$EXPORT_CODE"

step "T41.12b" "The block names the offending skill and field"
EXPORT_BODY=$(curl -s -u "kai:$PAT_VALUE" "$REGISTRY_URL/$BUNDLE_PATH?format=zip")
if echo "$EXPORT_BODY" | grep -qi "legacy-broken" && echo "$EXPORT_BODY" | grep -qi "description"; then
  pass
else
  fail "expected the 422 body to name the skill and the field, got: $EXPORT_BODY"
fi

# Remove the planted skill so the conformant-only bundle clones below.
psql_exec -c "DELETE FROM agent_skills WHERE skill_id='$BAD_SKILL_ID';" >/dev/null
psql_exec -c "DELETE FROM skills WHERE id='$BAD_SKILL_ID';" >/dev/null

# ---- Git clone --------------------------------------------------------------

step "T41.13" "Git clone via HTTP Basic with valid PAT succeeds"
CLONE_DIR="$WORK_DIR/clone"
mkdir -p "$CLONE_DIR"
# Use http.extraHeader to bypass credential-helper interference in CI.
GIT_B64=$(printf 'kai:%s' "$PAT_VALUE" | base64 | tr -d '\n')
GIT_OUT=$(GIT_TERMINAL_PROMPT=0 git \
  -c credential.helper="" \
  -c "http.extraHeader=Authorization: Basic $GIT_B64" \
  clone "http://${REGISTRY_URL#http://}/$BUNDLE_PATH" "$CLONE_DIR/bundle" 2>&1)
if [ -d "$CLONE_DIR/bundle" ] && [ -n "$(ls -A "$CLONE_DIR/bundle" 2>/dev/null)" ]; then
  pass
else
  fail "git clone failed: $GIT_OUT"
  print_summary; exit 1
fi

step "T41.13b" "A shallow clone works too (ynh installs with --depth 1)"
if GIT_OUT=$(GIT_TERMINAL_PROMPT=0 git \
  -c credential.helper="" \
  -c "http.extraHeader=Authorization: Basic $GIT_B64" \
  clone --depth 1 "http://${REGISTRY_URL#http://}/$BUNDLE_PATH" "$CLONE_DIR/shallow" 2>&1) \
  && [ -f "$CLONE_DIR/shallow/plugin.json" ]; then
  pass
else
  fail "git clone --depth 1 failed: $GIT_OUT"
fi

# ---- The address names the plugin -------------------------------------------

# zip_name <path> — the plugin name in the manifest of the ZIP at that address.
zip_name() {
  curl -s -u "kai:$PAT_VALUE" -o "$WORK_DIR/named.zip" "$REGISTRY_URL/$1?format=zip"
  unzip -p "$WORK_DIR/named.zip" .agents/harness/plugin.json 2>/dev/null |
    python3 -c 'import json,sys; print(json.load(sys.stdin)["name"])' 2>/dev/null
}

# clone_name <path> <dir> [git clone args] — the same, from a clone.
clone_name() {
  local path="$1" dir="$2"; shift 2
  GIT_TERMINAL_PROMPT=0 git -c credential.helper="" -c "http.extraHeader=Authorization: Basic $GIT_B64" \
    clone -q "$@" "http://${REGISTRY_URL#http://}/$path" "$dir" >/dev/null 2>&1 &&
    python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["name"])' "$dir/.agents/harness/plugin.json"
}

for pair in "older $PLUGIN_ID property-advisor" "newer $NEWER_ID e2e41-newer"; do
  read -r which id name <<<"$pair"
  path="git/$COLLECTIVE_SLUG/$KAI_WS_SLUG/$id"
  step "T41.13c-$which" "Clone, shallow clone and ZIP at the $which plugin's address give it"
  assert_eq "$name $name $name" \
    "$(clone_name "$path" "$CLONE_DIR/$which") $(clone_name "$path" "$CLONE_DIR/$which-shallow" --depth 1) $(zip_name "$path")"
done

step "T41.13d" "The same address serves the plugin after a rename"
psql_exec -c "UPDATE plugins SET name='e2e41-renamed' WHERE id='$PLUGIN_ID';" >/dev/null
assert_eq "e2e41-renamed" "$(zip_name "$BUNDLE_PATH")"
psql_exec -c "UPDATE plugins SET name='property-advisor' WHERE id='$PLUGIN_ID';" >/dev/null

step "T41.13e" "Another workspace's plugin is not found under a workspace the caller can read"
OTHER_ID=$(psql_exec -c "INSERT INTO plugins (collective_id, workspace_id, name, description, version) SELECT collective_id, id, 'e2e41-elsewhere', '', '0.1.0' FROM workspaces WHERE id <> '$KAI_WS_ID' AND collective_id = (SELECT collective_id FROM workspaces WHERE id = '$KAI_WS_ID') LIMIT 1 RETURNING id;" | head -1 | tr -d '[:space:]')
if [ -z "$OTHER_ID" ]; then
  fail "no second workspace to plant a plugin in"
else
  assert_eq "404 404" "$(for s in "?format=zip" "/info/refs?service=git-upload-pack"; do
    curl -s -o /dev/null -w '%{http_code} ' -u "kai:$PAT_VALUE" "$REGISTRY_URL/git/$COLLECTIVE_SLUG/$KAI_WS_SLUG/$OTHER_ID$s"
  done | sed 's/ $//')"
fi
psql_exec -c "DELETE FROM plugins WHERE name='e2e41-elsewhere';" >/dev/null

step "T41.13f" "A wrong collective in the address is not found"
assert_eq "404" "$(curl -s -o /dev/null -w '%{http_code}' -u "kai:$PAT_VALUE" \
  "$REGISTRY_URL/git/not-$COLLECTIVE_SLUG/$KAI_WS_SLUG/$PLUGIN_ID?format=zip")"

step "T41.13g" "The former address, which names no plugin, says where to get the new one"
OLD="git/$COLLECTIVE_SLUG/$KAI_WS_SLUG"
OLD_ZIP=$(curl -s -w ' %{http_code}' -u "kai:$PAT_VALUE" "$REGISTRY_URL/$OLD?format=zip" | tr -d '\n')
OLD_CLONE=$(clone_name "$OLD" "$CLONE_DIR/old" 2>&1; GIT_TERMINAL_PROMPT=0 git -c credential.helper="" \
  -c "http.extraHeader=Authorization: Basic $GIT_B64" clone "http://${REGISTRY_URL#http://}/$OLD" "$CLONE_DIR/old" 2>&1)
MESSAGE="copy the install address from the plugin's page"
if [[ "$OLD_ZIP" == *"$MESSAGE"*404 && "$OLD_CLONE" == *"$MESSAGE"* ]]; then
  pass
else
  fail "ZIP: $OLD_ZIP / clone: $OLD_CLONE"
fi

# ---- Bundle content ---------------------------------------------------------

step "T41.14" "plugin.json is present and well-formed"
if [ -f "$CLONE_DIR/bundle/plugin.json" ]; then
  python3 -c "import json,sys; json.load(open('$CLONE_DIR/bundle/plugin.json'))"
  pass
else
  fail "plugin.json missing from bundle"
fi

step "T41.14b" ".agents/harness/plugin.json names the plugin for ynh"
assert_eq "property-advisor" "$(jpath "$(cat "$CLONE_DIR/bundle/.agents/harness/plugin.json" 2>/dev/null)" "['name']" 2>/dev/null)"

step "T41.15" "AGENTS.md names an agent"
if [ -f "$CLONE_DIR/bundle/AGENTS.md" ]; then
  if grep -q "agent" "$CLONE_DIR/bundle/AGENTS.md" 2>/dev/null; then
    pass
  else
    fail "AGENTS.md exists but appears empty"
  fi
else
  fail "AGENTS.md missing from bundle"
fi

echo "  [debug] bundle contents: $(find "$CLONE_DIR/bundle" -type f | sort | tr '\n' ' ')"
step "T41.16" "skills/property-law/SKILL.md is present and decrypted"
SKILL_MD="$CLONE_DIR/bundle/skills/property-law/SKILL.md"
if [ -f "$SKILL_MD" ]; then
  if grep -q "property law" "$SKILL_MD"; then
    pass
  else
    fail "SKILL.md does not contain expected plaintext"
  fi
else
  fail "skills/property-law/SKILL.md missing from bundle"
fi

step "T41.17" "SKILL.md frontmatter contains known keys"
if grep -q "description:" "$SKILL_MD" && grep -q "compatibility:" "$SKILL_MD"; then
  pass
else
  fail "SKILL.md missing expected frontmatter keys"
fi

step "T41.18" "Unknown frontmatter key passes through verbatim"
if grep -q "x-custom-key: round-tripped" "$SKILL_MD"; then
  pass
else
  fail "unknown frontmatter key not round-tripped in SKILL.md"
fi

step "T41.15b" "The agent is one file directly in agents/, where ynh reads it"
assert_eq "1 0" "$(find "$CLONE_DIR/bundle/agents" -mindepth 1 -maxdepth 1 -type f -name '*.md' 2>/dev/null | wc -l | tr -d ' ') $(find "$CLONE_DIR/bundle/agents" -mindepth 1 -type d 2>/dev/null | wc -l | tr -d ' ')"

# ---- The agent bundle no longer carries agents/<slug>/references/ (ADR-0085) -
# The store→agent binding is the RUNTIME grain now: nothing travels in the agent's bundle.
# Packaging moved to the skill grain (asserted in ch47). The whole agents/*/references/
# tree must be ABSENT from a fresh clone.
step "T41.16b" "The agent bundle has NO agents/<slug>/references/ (packaging moved to skills)"
if find "$CLONE_DIR/bundle/agents" -path '*/references/*' 2>/dev/null | grep -q .; then
  fail "agents/<slug>/references/ must be GONE — the agent grain no longer materialises in the bundle"
else
  pass
fi

# ---- The skill-packaged store travels FLAT under skills/<name>/references/ (ADR-0085) -
# The store bound to the skill (T41.5c) materialises its file FLAT — skills/property-law/
# references/grounding-ref.md, with NO store-name segment (provenance lives in the binding).
step "T41.16d" "The packaged store's FILE travels as skills/property-law/references/grounding-ref.md (FLAT)"
SKILL_REF="$CLONE_DIR/bundle/skills/property-law/references/grounding-ref.md"
if [ -f "$SKILL_REF" ] && grep -q "Auckland zoning quick-reference" "$SKILL_REF"; then
  pass
else
  fail "skill reference file missing or content not round-tripped at skills/property-law/references/grounding-ref.md"
fi

step "T41.16e" "  …the store name NEVER appears as a path segment under references/"
if find "$CLONE_DIR/bundle/skills/property-law/references" -path '*Grounding Store*' 2>/dev/null | grep -q .; then
  fail "store name leaked into a bundle path — references/ must be flat"
else
  pass
fi

step "T41.16f" "The packaged store's LINK travels as one merged skills/property-law/references/links.md"
SKILL_LINKS="$CLONE_DIR/bundle/skills/property-law/references/links.md"
if [ -f "$SKILL_LINKS" ] && grep -q "unitary-plan" "$SKILL_LINKS"; then
  pass
else
  fail "skill links.md manifest missing or does not list the bound link"
fi

step "T41.19" "CHECKSUMS.sha256 is present"
if [ -f "$CLONE_DIR/bundle/CHECKSUMS.sha256" ]; then
  pass
else
  fail "CHECKSUMS.sha256 missing from bundle"
fi

step "T41.19b" "Every file matches its checksum"
if OUT=$(cd "$CLONE_DIR/bundle" && python3 - <<'PYEOF' 2>&1
import hashlib, pathlib, sys
lines = pathlib.Path("CHECKSUMS.sha256").read_text().splitlines()
bad = [p for d, p in (l.split("  ", 1) for l in lines) if hashlib.sha256(pathlib.Path(p).read_bytes()).hexdigest() != d]
sys.exit(f"mismatch: {bad}" if bad or not lines else 0)
PYEOF
); then
  pass
else
  fail "$OUT"
fi

step "T41.20" "CHECKSUMS.sha256.sig is present (bundle signing, NFR12)"
# Signing is optional for the registry; CI starts it with a throwaway key pair.
PUB_B64=$(curl -sf "$REGISTRY_URL/git/.well-known/signing-key" 2>/dev/null || echo "")
NO_KEY="signing key not configured"
if [ -z "$PUB_B64" ]; then
  required_in_ci "$NO_KEY"
elif [ -f "$CLONE_DIR/bundle/CHECKSUMS.sha256.sig" ]; then
  pass
else
  fail "CHECKSUMS.sha256.sig missing from bundle"
fi

step "T41.21" "Signature verifies against /git/.well-known/signing-key"
if [ -z "$PUB_B64" ]; then
  required_in_ci "$NO_KEY"
else
  cat > "$WORK_DIR/verify.go" <<'GOEOF'
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"strings"
)

func main() {
	data, err1 := os.ReadFile(os.Args[1])
	sigB64, err2 := os.ReadFile(os.Args[2])
	sig, err3 := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB64)))
	pub, err4 := base64.StdEncoding.DecodeString(os.Args[3])
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || !ed25519.Verify(pub, data, sig) {
		os.Exit(1)
	}
}
GOEOF
  if GOWORK=off go run "$WORK_DIR/verify.go" "$CLONE_DIR/bundle/CHECKSUMS.sha256" \
    "$CLONE_DIR/bundle/CHECKSUMS.sha256.sig" "$PUB_B64"; then
    pass
  else
    fail "signature verification failed"
  fi
fi

# ---- Withdrawn and hidden agents are not in the bundle ----------------------
# Three agents in a plugin of their own. The one withdrawn is the primary. Each
# has a skill only it uses; one skill is shared with the kept agent, and one is
# attached to the plugin itself.

KAI_TOKEN=$(acquire_token kai)
WD_PLUGIN_ID=$(jpath "$(cli_as kai plugin create -name "e2e41-wd" -description "Bundle members")" "['id']")
WD_PATH="git/$COLLECTIVE_SLUG/$KAI_WS_SLUG/$WD_PLUGIN_ID"

# wd_agent <name> [<description, escaped for JSON>] — create an agent in kai's
# workspace, in the plugin; print its id.
wd_agent() {
  local id
  id=$(jpath "$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
    -d "{\"name\":\"$1\",\"system_prompt\":\"You are $1.\",\"description\":\"${2:-}\"}" \
    "$REGISTRY_URL/v1/workspaces/$KAI_WS_SLUG/agents?collective_id=$COLLECTIVE_SLUG")" "['agent_id']")
  cli_as kai plugin set-agent -plugin "$WD_PLUGIN_ID" -agent "$id" >/dev/null
  echo "$id"
}

# wd_skill <name> <agent-id>... — a copy of property-law under a new name, attached to those agents.
wd_skill() {
  local name="$1" agent; shift
  # A skill and its live version, in one statement (ADR-0186).
  psql_exec -c "WITH src AS (SELECT * FROM skills WHERE id='$SKILL_ID'), ids AS (SELECT gen_random_uuid() AS vid), sk AS (INSERT INTO skills (workspace_id, collective_id, name, frontmatter, body_encrypted, body_iv, live_version_id) SELECT workspace_id, collective_id, '$name', '{\"description\":\"Bundle member test\"}'::jsonb, body_encrypted, body_iv, ids.vid FROM src, ids RETURNING id) INSERT INTO skill_versions (id, skill_id, collective_id, seq, name, frontmatter, body_encrypted, body_iv, content_hash) SELECT ids.vid, sk.id, src.collective_id, 1, '$name', '{\"description\":\"Bundle member test\"}'::jsonb, src.body_encrypted, src.body_iv, 'unhashed:e2e' FROM src, ids, sk;" >/dev/null
  for agent in "$@"; do
    psql_exec -c "INSERT INTO agent_skills (collective_id, agent_id, skill_id, enabled) SELECT collective_id, '$agent', id, true FROM skills WHERE name='$name' AND workspace_id='$KAI_WS_ID';" >/dev/null
  done
}

# wd_list <dir> — "agents: ...; skills: ..." of an unpacked bundle.
wd_list() {
  (cd "$1" 2>/dev/null && python3 -c 'import pathlib
names = lambda paths: " ".join(sorted(n.removeprefix("e2e41-wd-") for n in paths))
print("agents:", names(p.stem for p in pathlib.Path("agents").glob("*.md")) + ";",
      "skills:", names(p.parent.name for p in pathlib.Path("skills").glob("*/SKILL.md")))')
}

# wd_check <T-id> <label> <expected> — a new ZIP and a new clone both hold exactly that.
wd_check() {
  local dir="$WORK_DIR/wd-$1"
  step "$1-zip" "A new ZIP $2"
  curl -s -u "kai:$PAT_VALUE" -o "$dir.zip" "$REGISTRY_URL/$WD_PATH?format=zip"
  unzip -q "$dir.zip" -d "$dir-zip"
  assert_eq "$3" "$(wd_list "$dir-zip")"
  step "$1-clone" "A new clone $2"
  GIT_TERMINAL_PROMPT=0 git -c credential.helper="" -c "http.extraHeader=Authorization: Basic $GIT_B64" \
    clone -q "http://${REGISTRY_URL#http://}/$WD_PATH" "$dir-clone" >/dev/null 2>&1
  assert_eq "$3" "$(wd_list "$dir-clone")"
}

# wd_post <agent-id> <withdraw|hide|unhide>
wd_post() {
  curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" \
    "$REGISTRY_URL/v1/agents/$1/$2?collective_id=$COLLECTIVE_SLUG"
}

WD_GONE=$(wd_agent e2e41-wd-gone)
WD_HIDDEN=$(wd_agent e2e41-wd-hidden)
WD_KEPT=$(wd_agent e2e41-wd-kept 'Says \"no\": then\n---\nstops')
psql_exec -c "UPDATE plugins SET primary_agent_id='$WD_GONE' WHERE id='$WD_PLUGIN_ID';" >/dev/null
wd_skill e2e41-wd-only-gone "$WD_GONE"
wd_skill e2e41-wd-only-hidden "$WD_HIDDEN"
wd_skill e2e41-wd-shared "$WD_GONE" "$WD_HIDDEN" "$WD_KEPT"
wd_skill e2e41-wd-packaged "$WD_GONE"
psql_exec -c "INSERT INTO plugin_skills (collective_id, plugin_id, skill_id) SELECT collective_id, '$WD_PLUGIN_ID', id FROM skills WHERE name='e2e41-wd-packaged' AND workspace_id='$KAI_WS_ID';" >/dev/null

wd_check T41.19c "holds all three agents and their skills" \
  "agents: gone hidden kept; skills: only-gone only-hidden packaged shared"

wd_post "$WD_GONE" withdraw
wd_post "$WD_HIDDEN" hide
wd_check T41.19d "leaves out the withdrawn and hidden agents, and the skills only they used" \
  "agents: kept; skills: packaged shared"

step "T41.19e" "AGENTS.md names the remaining agent and neither of the others"
AGENTS_MD=$(cat "$WORK_DIR/wd-T41.19d-clone/AGENTS.md")
if [[ "$AGENTS_MD" == *"Primary agent: e2e41-wd-kept"* && "$AGENTS_MD" != *e2e41-wd-gone* && "$AGENTS_MD" != *e2e41-wd-hidden* ]]; then
  pass
else
  fail "AGENTS.md: $AGENTS_MD"
fi

step "T41.19h" "The agent's description is in its file's frontmatter and in AGENTS.md"
AGENT_FILE=$(cat "$WORK_DIR/wd-T41.19d-clone/agents/e2e41-wd-kept.md")
if [[ "$AGENT_FILE" == *'description: "Says \"no\": then\n-\x2D-\nstops"'* && "$AGENTS_MD" == *'Says "no": then --- stops'* ]]; then
  pass
else
  fail "agent file: $AGENT_FILE / AGENTS.md: $AGENTS_MD"
fi

step "T41.19f" "The plugin page's list of agent skills matches the bundle"
AGENT_SKILLS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/plugins/$WD_PLUGIN_ID/agent-skills?collective_id=$COLLECTIVE_SLUG")
assert_eq "e2e41-wd-shared" "$(jpython "$AGENT_SKILLS" "' '.join(s['skill_name'] for s in d['skills'])")"

step "T41.19h" "The agent page's list of bundled agents drops the withdrawn one and marks the hidden one"
MEMBERS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/agents/$WD_KEPT/bundle/members?collective_id=$COLLECTIVE_SLUG")
assert_eq "e2e41-wd-hidden:hidden" "$(jpython "$MEMBERS" "' '.join(a['name'] + (':hidden' if a.get('hidden_at') else '') for a in (d['agents'] or []))")"

wd_post "$WD_HIDDEN" unhide
wd_check T41.19g "holds the unhidden agent and its skill again" \
  "agents: hidden kept; skills: only-hidden packaged shared"
wd_cleanup

# ---- API bundle signature (NFR12 — X-Collective-Signature header) -----------
# Only a published agent has an API bundle.
[ -n "$PUB_B64" ] && cli_as kai publish "$JOKE_ID" >/dev/null

step "T41.22" "GET /v1/agents/{id}/bundle returns X-Collective-Signature when key configured"
if [ -z "$PUB_B64" ]; then
  required_in_ci "$NO_KEY"
else
  SIG_HEADER=$(curl -s -D - -o /dev/null -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/bundle?collective_id=$COLLECTIVE_SLUG" 2>/dev/null \
    | grep -i "^x-collective-signature:" | tr -d '\r\n' | cut -d: -f2- | xargs)
  if [ -n "$SIG_HEADER" ]; then
    pass
  else
    fail "X-Collective-Signature header missing from bundle API response"
  fi
fi

step "T41.23" "collective bundle verify CLI reports OK for signed bundle"
if [ -z "$PUB_B64" ]; then
  required_in_ci "$NO_KEY"
elif VERIFY=$(cli_as kai bundle verify "$JOKE_ID" 2>&1) && [[ "$VERIFY" == "OK "* ]]; then
  pass
else
  fail "bundle verify: $VERIFY"
fi

# ---- ynh install ------------------------------------------------------------
# What the web UI tells a user to run, with the real binaries. ynh refuses
# http://, so a TLS proxy stands in front of the registry. Each install gets its
# own home and ynh home: nothing of the runner's is read or written.

# run_ynh <binary> <home> <args...>
run_ynh() {
  local bin="$1" home="$2"; shift 2
  (
    # A ynh session this suite may itself run inside must not leak in.
    for v in ${!YNH_@}; do unset "$v"; done
    HOME="$home" YNH_HOME="$home/ynh" GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
      GIT_TERMINAL_PROMPT=0 GIT_SSL_CAINFO="$WORK_DIR/tls.crt" "$bin" "$@"
  )
}

# The one installed harness as "name version skills agents", or "none".
installed() {
  jpython "$(run_ynh "$1" "$2" ls --format json)" \
    "' '.join(f\"{h['name']} {h['version_installed']} {h['artifacts']['skills']} {h['artifacts']['agents']}\" for h in d['harnesses']) or 'none'"
}

# ynh_install_steps <T-id> <label> <binary>
ynh_install_steps() {
  local id="$1" label="$2" bin="$3" home out sha path

  step "$id" "ynh ($label) installs the bundle by its git URL"
  home="$WORK_DIR/$label"
  mkdir -p "$home"
  if ! out=$(run_ynh "$bin" "$home" install "$INSTALL_URL" 2>&1); then
    fail "$out"
    return
  fi
  pass

  step "${id}a" "  …as the plugin's name and version, with its skill and its agent"
  assert_eq "property-advisor 0.1.0 1 1" "$(installed "$bin" "$home")"
  path=$(jpython "$(run_ynh "$bin" "$home" ls --format json)" "d['harnesses'][0]['path']")

  step "${id}b" "  …and the skill is property-law"
  if [ -f "$path/skills/property-law/SKILL.md" ]; then
    pass
  else
    fail "skills/property-law/SKILL.md not in the installed harness at $path"
  fi

  step "${id}e" "  …and the skill's stored reference travels with it"
  if [ -f "$path/skills/property-law/references/grounding-ref.md" ]; then
    pass
  else
    fail "skills/property-law/references/grounding-ref.md not in the installed harness at $path"
  fi

  step "${id}c" "ynh ($label) install --ref <full commit SHA> installs that commit"
  home="$WORK_DIR/$label-ref"
  mkdir -p "$home"
  sha=$(git -C "$CLONE_DIR/bundle" rev-parse HEAD)
  if out=$(run_ynh "$bin" "$home" install "$INSTALL_URL" --ref "$sha" 2>&1); then
    assert_eq "$sha" "$(jpython "$(run_ynh "$bin" "$home" ls --format json)" "d['harnesses'][0]['ref_installed']")"
  else
    fail "$out"
  fi

  step "${id}d" "ynh ($label) refuses a SHA the bundle does not have"
  home="$WORK_DIR/$label-wrong-ref"
  mkdir -p "$home"
  if out=$(run_ynh "$bin" "$home" install "$INSTALL_URL" --ref "$(printf '1%.0s' {1..40})" 2>&1); then
    fail "install succeeded: $out"
  else
    assert_eq "none" "$(installed "$bin" "$home")"
  fi
}

YNH_DIR="${E2E_YNH_DIR:-}"
step "T41.26" "Both ynh versions are installed (tools/dev/install-ynh.sh)"
if [ -x "$YNH_DIR/0.18.2/ynh" ] && [ -x "$YNH_DIR/0.19.0/ynh" ]; then
  pass
  openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=127.0.0.1 \
    -addext "subjectAltName=IP:127.0.0.1" \
    -keyout "$WORK_DIR/tls.key" -out "$WORK_DIR/tls.crt" 2>/dev/null
  python3 "$HERE/tls-proxy.py" "$WORK_DIR/tls.crt" "$WORK_DIR/tls.key" \
    "${REGISTRY_URL#http://}" "$WORK_DIR/tls.port" >/dev/null 2>&1 &
  TLS_PID=$!
  for _ in $(seq 1 50); do [ -s "$WORK_DIR/tls.port" ] && break; sleep 0.1; done
  INSTALL_URL="https://kai:$PAT_VALUE@127.0.0.1:$(cat "$WORK_DIR/tls.port")/$BUNDLE_PATH"
  ynh_install_steps "T41.27" "0.18.2" "$YNH_DIR/0.18.2/ynh"
  ynh_install_steps "T41.28" "0.19.0" "$YNH_DIR/0.19.0/ynh"
else
  required_in_ci "ynh not found: set E2E_YNH_DIR to the folder install-ynh.sh filled"
fi

# ---- The runtime binding is listable + unbindable (ADR-0082, narrowed) -------
step "T41.23b" "The store→agent binding is listed (runtime grain) and unbinds cleanly"
GC_BINDING=$(jpython "$(cli_as kai store bindings -store "$GC_ID")" \
  "next(b['binding_id'] for b in d['bindings'] if b['context_kind']=='agent')")
UNBIND=$(cli_as kai store unbind -binding "$GC_BINDING")
assert_eq "ok" "$(jpath "$UNBIND" "['status']")"

# ---- Revoke PAT -------------------------------------------------------------

step "T41.24" "Revoke the PAT"
REV=$(cli_as kai workspace token revoke -id "$PAT_ID")
assert_eq "ok" "$(jpath "$REV" "['status']")"

step "T41.25" "Revoked PAT returns 401 on git clone"
HTTP_CODE=$(curl -s -o /dev/null -w "%{http_code}" \
  -u "kai:$PAT_VALUE" \
  "$REGISTRY_URL/$BUNDLE_PATH/info/refs?service=git-upload-pack")
assert_eq "401" "$HTTP_CODE"

print_summary
