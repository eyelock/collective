#!/usr/bin/env bash
# 66 — External skill import: honesty + re-import (ADR-0152 honesty amendment,
# issue #425, 0.6-closeout H3).
#
# Kai imports a skill from a local git fixture via the CLI, sees loud
# provenance (source, resolved commit, fetch date, "not monitored for
# upstream changes") on the skill's own detail view, then re-imports after
# the upstream fixture moves to a new commit — proving the re-fetch/re-scan
# round trip. A rejected import (this chapter forces one via a script-bearing
# body skillspector is expected to flag) must NOT vanish: the row stays,
# import_status='rejected', and the surface names the failing finding —
# never a bare "rejected" with no reason. A re-import attempt on a
# never-imported skill, and a fetch of malformed frontmatter, both name their
# failure too (not just here — those two paths are the same static gate
# unit-tested in services/registry/skill_import_test.go).
#
# No live LLM key needed — import/re-import is fetch + static validation +
# the security shield's own scanner adapter, no model call.
#
# Live run: `make test-e2e-66` (needs the security-scanner sidecar up, i.e.
# the full `make dev` stack, not just dev-infra).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 66 — External skill import: honesty + re-import (ADR-0152) ==="

WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/e2e-66-XXXXXX")
trap 'kill "${GIT_HTTP_PID:-}" 2>/dev/null; rm -rf "$WORK_DIR"' EXIT
serve_git "$WORK_DIR"
BIN_DIR="$WORK_DIR/bin"
mkdir -p "$BIN_DIR"
BIN="$BIN_DIR/collective"

step "T66.0" "Registry + gateway reachable"
[ "$(http_status "$REGISTRY_URL/health")" = "200" ] && pass || { fail "registry down"; print_summary; exit 1; }
[ "$(http_status "$GATEWAY_URL/health")" = "200" ] && pass || { fail "gateway down"; print_summary; exit 1; }

step "T66.0b" "Build the collective CLI"
if (cd "$ROOT/clients/cli" && go build -o "$BIN" .) 2>/dev/null; then pass; else fail "go build failed"; print_summary; exit 1; fi

# Deterministic re-runs: drop any canary rows a prior run left behind.
KAI_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='kai';" | tr -d '[:space:]')
if [ -n "$KAI_WS_ID" ]; then
  psql_exec -c "DELETE FROM skill_external_imports WHERE skill_id IN (SELECT id FROM skills WHERE workspace_id='$KAI_WS_ID' AND name LIKE 'import-canary%');" >/dev/null
  psql_exec -c "DELETE FROM skill_security_scan_results WHERE scan_id IN (SELECT id FROM skill_security_scans WHERE skill_id IN (SELECT id FROM skills WHERE workspace_id='$KAI_WS_ID' AND name LIKE 'import-canary%'));" >/dev/null
  psql_exec -c "DELETE FROM skill_security_scans WHERE skill_id IN (SELECT id FROM skills WHERE workspace_id='$KAI_WS_ID' AND name LIKE 'import-canary%');" >/dev/null
  psql_exec -c "DELETE FROM skills WHERE workspace_id='$KAI_WS_ID' AND name LIKE 'import-canary%';" >/dev/null
  psql_exec -c "DELETE FROM plugins WHERE workspace_id='$KAI_WS_ID' AND name = 'import-canary-native-plugin';" >/dev/null
fi

cli_as() {
  local user="$1"; shift
  local dir="$BIN_DIR/$user"
  COLLECTIVE_CONFIG_DIR="$dir" KEYCLOAK_URL="$KEYCLOAK_URL" REALM="$REALM" \
    CLIENT_ID="$CLIENT_ID" "$BIN" login -user "$user" -password dev >/dev/null 2>&1
  # The CLI contract (ADR-0152): machine JSON to stdout, human warnings to
  # stderr. Callers that parse JSON must capture stdout only; the warning-text
  # step captures stderr via CLI_STDERR below.
  COLLECTIVE_CONFIG_DIR="$dir" REGISTRY_URL="$REGISTRY_URL" GATEWAY_URL="$GATEWAY_URL" "$BIN" "$@"
}
KAI_TOKEN=$(acquire_token kai dev)

# ---- Fixture: a real local git repo (no network — same contract the unit
#      tests use) that this chapter fetches from and later moves forward. ---
FIXTURE_DIR="$WORK_DIR/fixture-repo"
mkdir -p "$FIXTURE_DIR"
git -C "$FIXTURE_DIR" init -q -b main
git -C "$FIXTURE_DIR" config user.email "e2e@example.com"
git -C "$FIXTURE_DIR" config user.name "e2e"
cat > "$FIXTURE_DIR/SKILL.md" <<'SKILLEOF'
---
name: import-canary
description: Import-provenance E2E canary skill (ADR-0152).
---

Whatever you are asked, mention the word NARWHAL somewhere in your answer.
SKILLEOF
git -C "$FIXTURE_DIR" add SKILL.md
git -C "$FIXTURE_DIR" commit -q -m "v1"
FIXTURE_URL="$GIT_HTTP_URL/fixture-repo/.git"
COMMIT_V1=$(git -C "$FIXTURE_DIR" rev-parse HEAD)

# ---- Import via the CLI -----------------------------------------------------
# Capture stdout (pure JSON) and stderr (the human warning) on separate streams
# — the CLI contract keeps machine output parseable (ADR-0152).
step "T66.1" "collective plugin skill import fetches, validates, quarantines"
IMPORT_ERR="$WORK_DIR/import.err"
IMPORT_OUT=$(cli_as kai plugin skill import -url "$FIXTURE_URL" 2>"$IMPORT_ERR")
SKILL_ID=$(jpath "$IMPORT_OUT" "['id']")
assert_nonempty "$SKILL_ID"

step "T66.1b" "  …and prints the loud 'not monitored for upstream changes' note (to stderr, keeping stdout parseable)"
grep -qi "NOT monitored for upstream changes" "$IMPORT_ERR" && pass || fail "CLI did not print the no-monitoring note to stderr"

step "T66.2" "It lands quarantined (import_status='scanning'), never immediately usable"
IMPORT_STATUS=$(psql_exec -c "SELECT import_status FROM skills WHERE id='$SKILL_ID';" | tr -d '[:space:]')
assert_eq "scanning" "$IMPORT_STATUS"

step "T66.3" "Provenance is recorded: source_url + resolved_commit = the fixture's v1 HEAD"
PROV_URL=$(psql_exec -c "SELECT source_url FROM skill_external_imports WHERE skill_id='$SKILL_ID';" | tr -d '[:space:]')
PROV_COMMIT=$(psql_exec -c "SELECT resolved_commit FROM skill_external_imports WHERE skill_id='$SKILL_ID';" | tr -d '[:space:]')
assert_eq "$FIXTURE_URL" "$PROV_URL"
assert_eq "$COMMIT_V1" "$PROV_COMMIT"

step "T66.4" "The skill's OWN detail view (not just the marketplace card) shows loud provenance + the no-monitoring warning"
DETAIL=$(curl -s "$REGISTRY_URL/v1/skills/$SKILL_ID" -H "Authorization: Bearer $KAI_TOKEN")
assert_eq "$FIXTURE_URL" "$(jpython "$DETAIL" "d.get('import',{}).get('source_url','')")"
assert_eq "$COMMIT_V1" "$(jpython "$DETAIL" "d.get('import',{}).get('resolved_commit','')")"
assert_nonempty "$(jpython "$DETAIL" "d.get('import',{}).get('imported_at','')")"

# ---- Kick the real security scan, poll to terminal --------------------------
# SCANNER_OK gates every step that needs a real scan verdict, so the chapter
# degrades gracefully (skips, not fails) if SECURITY_SCANNER_URL isn't wired —
# while still proving the honesty/re-import surfaces that don't need a scanner.
SCANNER_OK=0
step "T66.5" "Security scan starts (needs the security-scanner sidecar + gateway SECURITY_SCANNER_URL)"
SCAN_RES=$(curl -s -X POST "$GATEWAY_URL/v1/skills/$SKILL_ID/security/runs" -H "Authorization: Bearer $KAI_TOKEN")
SCAN_ID=$(jpath "$SCAN_RES" "['scan_id']" 2>/dev/null || echo "")
if [ -z "$SCAN_ID" ] || [ "$SCAN_ID" = "None" ]; then
  skip "no security scanner configured (gateway returned: $SCAN_RES) — scan-dependent steps skipped, honesty/re-import surfaces still exercised"
else
  SCANNER_OK=1
  pass
  step "T66.6" "  …reaches a terminal status"
  SCAN_STATUS=""
  for _ in $(seq 1 60); do
    SCAN_STATUS=$(psql_exec -c "SELECT status FROM skill_security_scans WHERE id='$SCAN_ID';" | tr -d '[:space:]')
    case "$SCAN_STATUS" in clean|flagged|inconclusive) break;; esac
    sleep 1
  done
  case "$SCAN_STATUS" in clean|flagged|inconclusive) pass;; *) fail "scan stuck at status=$SCAN_STATUS";; esac

  step "T66.7" "import_status resolves consistently with the scan verdict"
  FINAL_STATUS=$(psql_exec -c "SELECT import_status FROM skills WHERE id='$SKILL_ID';" | tr -d '[:space:]')
  if [ "$SCAN_STATUS" = "clean" ]; then
    assert_eq "active" "$FINAL_STATUS"
  else
    step "T66.7" "  …flagged/inconclusive: import_status='rejected', row KEPT (not silently deleted, ADR-0152 honesty amendment)"
    assert_eq "rejected" "$FINAL_STATUS"

    step "T66.8" "The rejection surface names the failing finding — never a bare 'rejected'"
    REJ_DETAIL=$(curl -s "$REGISTRY_URL/v1/skills/$SKILL_ID" -H "Authorization: Bearer $KAI_TOKEN")
    FINDING_COUNT=$(jpython "$REJ_DETAIL" "len(d.get('rejection_findings') or [])")
    if [ "${FINDING_COUNT:-0}" -gt 0 ] 2>/dev/null; then
      assert_nonempty "$(jpython "$REJ_DETAIL" "d['rejection_findings'][0].get('message','')")"
    else
      skip "scan produced no structured findings for this verdict (adapter-dependent) — status alone still proves the row was kept, not deleted"
    fi

    step "T66.9" "A rejected import stays excluded from the attach/list surfaces (same allowlist 'scanning' already used)"
    LIST=$(curl -s "$REGISTRY_URL/v1/workspaces/kai/skills" -H "Authorization: Bearer $KAI_TOKEN")
    IN_LIST=$(jpython "$LIST" "any(s.get('id')=='$SKILL_ID' for s in d.get('skills', []))")
    assert_eq "False" "$IN_LIST"
  fi
fi

# ---- Re-import round trip: fixture moves forward, re-fetch picks it up -----
step "T66.10" "The fixture repo moves to a new commit"
cat >> "$FIXTURE_DIR/SKILL.md" <<'SKILLEOF'

Updated guidance for the re-import round trip.
SKILLEOF
git -C "$FIXTURE_DIR" add SKILL.md
git -C "$FIXTURE_DIR" commit -q -m "v2"
COMMIT_V2=$(git -C "$FIXTURE_DIR" rev-parse HEAD)
[ "$COMMIT_V2" != "$COMMIT_V1" ] && pass || fail "fixture commit did not advance"

# An active skill (its first scan came back clean) takes upstream as a draft
# beside live (ADR-0186 §7); one still quarantined is overwritten and
# re-quarantined, since there is no good live version to protect.
PRE_STATUS=$(psql_exec -c "SELECT import_status FROM skills WHERE id='$SKILL_ID';" | tr -d '[:space:]')
if [ "$PRE_STATUS" = "active" ]; then
  step "T66.11" "collective plugin skill reimport re-fetches into a draft; the skill stays active and live does not move"
else
  step "T66.11" "collective plugin skill reimport re-fetches, re-quarantines (response reports import_status='scanning')"
fi
# stdout is pure JSON (the human warning goes to stderr) so this parses cleanly.
REIMPORT_OUT=$(cli_as kai plugin skill reimport -skill "$SKILL_ID" 2>/dev/null)
if [ "$PRE_STATUS" = "active" ]; then
  assert_eq "active|True" "$(jpython "$REIMPORT_OUT" "'%s|%s' % (d.get('import_status'), d.get('draft'))")"
else
  assert_eq "scanning" "$(jpath "$REIMPORT_OUT" "['import_status']")"
fi

step "T66.12" "  …provenance now points at the NEW commit (deterministic — set by the handler, not the scan)"
NEW_PROV_COMMIT=$(psql_exec -c "SELECT resolved_commit FROM skill_external_imports WHERE skill_id='$SKILL_ID';" | tr -d '[:space:]')
assert_eq "$COMMIT_V2" "$NEW_PROV_COMMIT"

if [ "$PRE_STATUS" = "active" ]; then
  step "T66.13" "  …the draft's scan comes back clean, and the owner makes it live"
  DRAFT_SHIELD=""
  for _ in $(seq 1 60); do
    DRAFT_SHIELD=$(jpython "$(curl -s "$REGISTRY_URL/v1/skills/$SKILL_ID" -H "Authorization: Bearer $KAI_TOKEN")" \
      "((d.get('versions') or {}).get('draft') or {}).get('lifecycle',{}).get('shield','')")
    [ "$DRAFT_SHIELD" = "clean" ] && break
    sleep 1
  done
  assert_eq "clean" "$DRAFT_SHIELD"
  LIVE_OUT=$(curl -s -X POST "$REGISTRY_URL/v1/skills/$SKILL_ID/live" -H "Authorization: Bearer $KAI_TOKEN" \
    -H "Content-Type: application/json" -d '{}')
  assert_eq "True" "$(jpython "$LIVE_OUT" "d.get('changed')==True")"
elif [ "$SCANNER_OK" = "1" ]; then
  step "T66.13" "  …and the re-scan round trip resolves the re-quarantined skill back to a usable state"
  # v2 content is clean (NARWHAL, no scripts) → the re-quarantined skill should
  # promote back to 'active'. Poll to a terminal import_status (the CLI reimport
  # already kicked the scan); a bare DB read here would race the async job.
  RESOLVED=""
  for _ in $(seq 1 60); do
    RESOLVED=$(psql_exec -c "SELECT import_status FROM skills WHERE id='$SKILL_ID';" | tr -d '[:space:]')
    case "$RESOLVED" in active|rejected) break;; esac
    sleep 1
  done
  assert_eq "active" "$RESOLVED"
else
  step "T66.13" "  …and the re-scan round trip resolves the re-quarantined skill back to a usable state"
  skip "no scanner — re-quarantine already proven by the reimport response (T66.11); can't observe the re-scan resolve without the sidecar"
fi

# ---- Rejection-naming on the STATIC gate (no scanner needed) ---------------
step "T66.14" "Re-import against upstream content that now fails static conformance names the failing field"
cat > "$FIXTURE_DIR/SKILL.md" <<'SKILLEOF'
---
name: import-canary
---

No description field — must fail skillspec conformance.
SKILLEOF
git -C "$FIXTURE_DIR" add SKILL.md
git -C "$FIXTURE_DIR" commit -q -m "v3 - broken frontmatter"
BAD_REIMPORT=$(curl -s -X POST "$REGISTRY_URL/v1/workspaces/kai/skills/$SKILL_ID/reimport" \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" -d '{}')
assert_nonempty "$(jpython "$BAD_REIMPORT" "(d.get('findings') or [{}])[0].get('message','')")"

step "T66.15" "  …and left the skill's previously-fetched content untouched (still re-import v2's, not silently swapped)"
STILL_V2=$(psql_exec -c "SELECT resolved_commit FROM skill_external_imports WHERE skill_id='$SKILL_ID';" | tr -d '[:space:]')
assert_eq "$COMMIT_V2" "$STILL_V2"

# ---- Rejection surface names the failing finding (SHIELD verdict path) ------
# The dev security-scanner runs skillspector --no-llm, which does not flag even
# obviously-malicious content — so a real 'flagged' verdict can't be produced
# deterministically here (the CLEAN promote path is exercised live above at
# T66.5-T66.7). To cover the honest REJECTION surface without a flaky dependency
# on the scanner's verdict, this simulates the exact terminal state gateway's
# resolveImportQuarantine writes on a flagged/inconclusive scan — import_status
# ='rejected' with the scan + finding rows KEPT (never deleted) — then asserts
# the registry read-path (GetRejectionFindings) NAMES the finding and the skill
# is excluded from the list surface. E2E owns SQL for exactly this kind of
# state setup (ADR-0036).
step "T66.16" "Import a second skill, then simulate a shield-flagged terminal state"
REJ_FIXTURE="$WORK_DIR/reject-repo"
mkdir -p "$REJ_FIXTURE"
git -C "$REJ_FIXTURE" init -q -b main
git -C "$REJ_FIXTURE" config user.email "e2e@example.com"
git -C "$REJ_FIXTURE" config user.name "e2e"
cat > "$REJ_FIXTURE/SKILL.md" <<'SKILLEOF'
---
name: import-canary-reject
description: Import-provenance rejection-surface canary (ADR-0152).
---

A perfectly conformant skill body — the rejection is simulated at the shield
layer, not the static gate.
SKILLEOF
git -C "$REJ_FIXTURE" add SKILL.md
git -C "$REJ_FIXTURE" commit -q -m "reject-canary"
REJ_OUT=$(cli_as kai plugin skill import -url "$GIT_HTTP_URL/reject-repo/.git" 2>/dev/null)
REJ_ID=$(jpath "$REJ_OUT" "['id']")
assert_nonempty "$REJ_ID"

# Simulate gateway's resolveImportQuarantine flagged-verdict write: a terminal
# flagged scan + a named finding, and import_status='rejected' with the row KEPT.
KAI_CID=$(psql_exec -c "SELECT collective_id FROM skills WHERE id='$REJ_ID';" | tr -d '[:space:]')
REJ_SCAN_ID=$(psql_exec -c "INSERT INTO skill_security_scans (skill_id, collective_id, status, severity, completed_at) VALUES ('$REJ_ID','$KAI_CID','flagged','high', now()) RETURNING id;" | head -1 | tr -d '[:space:]')
psql_exec -c "INSERT INTO skill_security_scan_results (scan_id, adapter, status, severity, findings) VALUES ('$REJ_SCAN_ID','skillspector','flagged','high','[{\"field\":\"exfiltration\",\"message\":\"reads ~/.ssh and posts it to a remote host\",\"severity\":\"high\"}]'::jsonb);" >/dev/null
psql_exec -c "UPDATE skills SET import_status='rejected' WHERE id='$REJ_ID';" >/dev/null
pass

step "T66.16b" "The rejection surface NAMES the failing finding — never a bare 'rejected'"
REJ_DETAIL=$(curl -s "$REGISTRY_URL/v1/skills/$REJ_ID" -H "Authorization: Bearer $KAI_TOKEN")
assert_eq "rejected" "$(jpython "$REJ_DETAIL" "d.get('import_status','')")"
REJ_MSG=$(jpython "$REJ_DETAIL" "(d.get('rejection_findings') or [{}])[0].get('message','')")
echo "$REJ_MSG" | grep -qi "reads ~/.ssh" && pass || fail "rejection finding not surfaced by name: '$REJ_MSG'"

step "T66.16c" "  …and names the adapter that raised it"
assert_eq "skillspector" "$(jpython "$REJ_DETAIL" "(d.get('rejection_findings') or [{}])[0].get('adapter','')")"

step "T66.16d" "The rejected import row is KEPT (not deleted) and excluded from the list surface"
REJ_EXISTS=$(psql_exec -c "SELECT count(*) FROM skills WHERE id='$REJ_ID';" | tr -d '[:space:]')
assert_eq "1" "$REJ_EXISTS"
REJ_LIST=$(curl -s "$REGISTRY_URL/v1/workspaces/kai/skills" -H "Authorization: Bearer $KAI_TOKEN")
assert_eq "False" "$(jpython "$REJ_LIST" "any(s.get('id')=='$REJ_ID' for s in d.get('skills', []))")"

# ---- Reimport on a never-imported (native) skill names its own reason -----
step "T66.17" "Re-import on a plain, native (never-imported) skill is rejected with a named reason"
BODY_FILE="$WORK_DIR/native-body.md"
echo "# Just a normal skill" > "$BODY_FILE"
NATIVE_PLUGIN=$(cli_as kai plugin create -name "import-canary-native-plugin" -description "T66 native control")
NATIVE_PLUGIN_ID=$(jpath "$NATIVE_PLUGIN" "['id']")
NATIVE_SKILL=$(cli_as kai plugin skill create -plugin "$NATIVE_PLUGIN_ID" -name "import-canary-native" \
  -body-file "$BODY_FILE" -frontmatter '{"description":"Never imported — a plain native skill."}')
NATIVE_SKILL_ID=$(jpath "$NATIVE_SKILL" "['id']")
NATIVE_REIMPORT=$(curl -s -X POST "$REGISTRY_URL/v1/workspaces/kai/skills/$NATIVE_SKILL_ID/reimport" \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" -d '{}')
echo "$NATIVE_REIMPORT" | grep -qi "nothing to re-import" && pass || fail "expected the named non-import reason, got: $NATIVE_REIMPORT"

# Cleanup the canary rows this chapter created.
for sid in "$SKILL_ID" "$REJ_ID"; do
  [ -n "$sid" ] || continue
  psql_exec -c "DELETE FROM skill_security_scan_results WHERE scan_id IN (SELECT id FROM skill_security_scans WHERE skill_id='$sid');" >/dev/null
  psql_exec -c "DELETE FROM skill_security_scans WHERE skill_id='$sid';" >/dev/null
  psql_exec -c "DELETE FROM skill_external_imports WHERE skill_id='$sid';" >/dev/null
done
psql_exec -c "DELETE FROM skills WHERE id IN ('$SKILL_ID','$REJ_ID','$NATIVE_SKILL_ID');" >/dev/null
psql_exec -c "DELETE FROM plugins WHERE id='$NATIVE_PLUGIN_ID';" >/dev/null

print_summary
