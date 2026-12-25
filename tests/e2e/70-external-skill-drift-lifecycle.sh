#!/usr/bin/env bash
# 70 — External skill import: update lifecycle (ADR-0181, S8b slices 2-4,
# issue #407). Builds on chapter 66 (ADR-0152, slice 1: fetch/quarantine/
# honesty/re-import) — this chapter covers everything ADR-0152 §5 explicitly
# deferred: upstream drift detection, shadow re-scan + zero-downtime
# promotion, and foreign eval-suite interop.
#
# Kai imports a skill from a local git fixture that also ships a
# spec-conformant evals/evals.json (slice 4's easy case — validation, not
# translation). The fixture then moves forward; an on-demand check-update
# call detects the real drift (slice 2). A manual shadow-scan-dispatch tick
# (SHADOW_SCAN_DISPATCH_TOKEN — same forced-tick pattern chapter 64 uses for
# Gold) stages and shield-scans the candidate without touching the live
# skill. Re-import then PROMOTES the clean candidate directly: no re-fetch,
# no re-quarantine, import_status never leaves 'active' (slice 3's headline
# claim). Decay is proven by drifting a second time before promotion — the
# stale shadow scan must never attach. A SHA-pinned import is proven exempt
# from monitoring entirely. A candidate that fails static conformance proves
# the shadow-scan short-circuit (flagged via 'skillspec-static', no shield
# scan spent). Eval interop's near-miss mapping, unrecognized-skip, and
# never-clobber rules round out slice 4.
#
# This chapter is also the regression test for a real bug caught by manual
# live testing during development: RecordDriftCheck's SQL RETURNING clause
# originally read the POST-update row, so isNewDrift could never come back
# true and staging was silently unreachable in production despite every unit
# test passing (a fake store has no RETURNING semantics to get wrong). T70.6
# (candidate_state actually reaches 'staged'/'resolved') is the assertion
# that bug would have failed.
#
# No live LLM key needed — nothing here calls a model. The shield-scan steps
# need the security-scanner sidecar (SECURITY_SCANNER_URL) and gateway's
# SHADOW_SCAN_DISPATCH_TOKEN; both degrade to `skip`, not `fail`, if absent,
# same convention as chapter 66's SCANNER_OK gate.
#
# Live run: `make test-e2e-70` (needs the security-scanner sidecar up, i.e.
# the full `make dev` stack, not just dev-infra).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 70 — External skill import: update lifecycle (ADR-0181) ==="

WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/e2e-70-XXXXXX")
trap 'kill "${GIT_HTTP_PID:-}" 2>/dev/null; rm -rf "$WORK_DIR"' EXIT
serve_git "$WORK_DIR"
BIN_DIR="$WORK_DIR/bin"
mkdir -p "$BIN_DIR"
BIN="$BIN_DIR/collective"
: "${SHADOW_SCAN_DISPATCH_TOKEN:=dev-shadow-scan-dispatch-token}"

step "T70.0" "Registry + gateway reachable"
[ "$(http_status "$REGISTRY_URL/health")" = "200" ] && pass || { fail "registry down"; print_summary; exit 1; }
[ "$(http_status "$GATEWAY_URL/health")" = "200" ] && pass || { fail "gateway down"; print_summary; exit 1; }

step "T70.0b" "Build the collective CLI"
if (cd "$ROOT/clients/cli" && go build -o "$BIN" .) 2>/dev/null; then pass; else fail "go build failed"; print_summary; exit 1; fi

# Deterministic re-runs: drop any canary rows a prior run left behind.
KAI_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='kai';" | tr -d '[:space:]')
cleanup_canaries() {
  [ -n "$KAI_WS_ID" ] || return 0
  psql_exec -c "DELETE FROM skill_security_scan_results WHERE scan_id IN (SELECT id FROM skill_security_scans WHERE skill_id IN (SELECT id FROM skills WHERE workspace_id='$KAI_WS_ID' AND name LIKE 'drift-canary%'));" >/dev/null
  psql_exec -c "DELETE FROM skill_security_scans WHERE skill_id IN (SELECT id FROM skills WHERE workspace_id='$KAI_WS_ID' AND name LIKE 'drift-canary%');" >/dev/null
  psql_exec -c "DELETE FROM skill_external_imports WHERE skill_id IN (SELECT id FROM skills WHERE workspace_id='$KAI_WS_ID' AND name LIKE 'drift-canary%');" >/dev/null
  psql_exec -c "DELETE FROM skills WHERE workspace_id='$KAI_WS_ID' AND name LIKE 'drift-canary%';" >/dev/null
}
cleanup_canaries

cli_as() {
  local user="$1"; shift
  local dir="$BIN_DIR/$user"
  COLLECTIVE_CONFIG_DIR="$dir" KEYCLOAK_URL="$KEYCLOAK_URL" REALM="$REALM" \
    CLIENT_ID="$CLIENT_ID" "$BIN" login -user "$user" -password dev >/dev/null 2>&1
  COLLECTIVE_CONFIG_DIR="$dir" REGISTRY_URL="$REGISTRY_URL" GATEWAY_URL="$GATEWAY_URL" "$BIN" "$@"
}
KAI_TOKEN=$(acquire_token kai dev)

check_update() {
  curl -s -X POST "$REGISTRY_URL/v1/workspaces/kai/skills/$1/check-update" -H "Authorization: Bearer $KAI_TOKEN"
}
# reimport <skill> [json-body]
reimport() {
  local body='{}'
  [ -n "${2:-}" ] && body="$2"
  curl -s -X POST "$REGISTRY_URL/v1/workspaces/kai/skills/$1/reimport" \
    -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" -d "$body"
}
# make_live <skill> — the owner makes the working copy live (ADR-0186 §4).
make_live() {
  curl -s -X POST "$REGISTRY_URL/v1/skills/$1/live" \
    -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" -d '{}'
}
dispatch_now() {
  curl -s -o /dev/null -w "%{http_code}" -X POST "$GATEWAY_URL/v1/internal/shadow-scan-dispatch" \
    -H "Authorization: Bearer $SHADOW_SCAN_DISPATCH_TOKEN"
}
# check_update_until retries check-update a few times until drift_commit
# equals <expected> (observed intermittently needing a second attempt against
# a freshly-mutated local git fixture — a background go-git fetch racing the
# just-completed `git commit` on the same directory, not a product bug; the
# same class of async-timing flakiness poll_until exists elsewhere in this
# suite for). Echoes the last check_update response seen.
check_update_until() {
  local skill="$1" expected="$2" resp=""
  for _ in 1 2 3 4 5; do
    resp=$(check_update "$skill")
    [ "$(drift_commit_of "$skill")" = "$expected" ] && break
    sleep 1
  done
  printf '%s' "$resp"
}
candidate_state_of() { psql_exec -c "SELECT candidate_state FROM skill_external_imports WHERE skill_id='$1';" | tr -d '[:space:]'; }
import_status_of()   { psql_exec -c "SELECT import_status FROM skills WHERE id='$1';" | tr -d '[:space:]'; }
drift_commit_of()    { psql_exec -c "SELECT drift_commit FROM skill_external_imports WHERE skill_id='$1';" | tr -d '[:space:]'; }
shadow_scan_id_of()  { psql_exec -c "SELECT coalesce(shadow_scan_id::text,'') FROM skill_external_imports WHERE skill_id='$1';" | tr -d '[:space:]'; }
resolved_commit_of() { psql_exec -c "SELECT resolved_commit FROM skill_external_imports WHERE skill_id='$1';" | tr -d '[:space:]'; }

# Whether the dispatch/scan pipeline is usable at all this run — mirrors
# chapter 66's SCANNER_OK gate exactly, for the same reason (dev environments
# without the sidecar or without SHADOW_SCAN_DISPATCH_TOKEN set still get the
# non-scan-dependent surfaces exercised, not a hard failure).
PIPELINE_OK=0
if [ "$(dispatch_now)" = "200" ]; then PIPELINE_OK=1; fi

new_fixture() {
  # new_fixture <dir> <skill-name> <body-line> [extra-file-relpath extra-file-content]
  local dir="$1" name="$2" body="$3"
  mkdir -p "$dir"
  git -C "$dir" init -q -b main
  git -C "$dir" config user.email "e2e@example.com"
  git -C "$dir" config user.name "e2e"
  cat > "$dir/SKILL.md" <<EOF
---
name: $name
description: Drift-lifecycle E2E canary skill (ADR-0181).
---

$body
EOF
  git -C "$dir" add SKILL.md
  git -C "$dir" commit -q -m "v1"
}

# =============================================================================
# Slice 4 (easy case) + Slice 2/3 main path: import with a conformant
# evals/evals.json, then drift → detect → stage → shadow-scan → promote.
# =============================================================================
FIXTURE="$WORK_DIR/fixture"
new_fixture "$FIXTURE" "drift-canary" "Version 1 of the drift lifecycle canary."
mkdir -p "$FIXTURE/evals"
cat > "$FIXTURE/evals/evals.json" <<'EOF'
{"evals":[{"id":1,"prompt":"Say hello","assertions":["The response is friendly"]}]}
EOF
git -C "$FIXTURE" add evals/evals.json
git -C "$FIXTURE" commit -q -m "v1 evals"
COMMIT_V1=$(git -C "$FIXTURE" rev-parse HEAD)
FIXTURE_URL="$GIT_HTTP_URL/fixture/.git"

step "T70.1" "Import picks up a spec-conformant evals/evals.json unconditionally (slice 4: nothing to clobber on first import)"
IMPORT_OUT=$(cli_as kai plugin skill import -url "$FIXTURE_URL" 2>/dev/null)
SKILL_ID=$(jpath "$IMPORT_OUT" "['id']")
assert_nonempty "$SKILL_ID"

step "T70.1b" "  …eval_import reports found+usable, not translated (already conformant)"
assert_eq "True" "$(jpython "$IMPORT_OUT" "d.get('eval_import',{}).get('found')==True and d.get('eval_import',{}).get('usable')==True and d.get('eval_import',{}).get('translated')==False")"

step "T70.2" "evals_json actually landed on the skill row"
HAS_EVALS=$(psql_exec -c "SELECT (evals_json IS NOT NULL) FROM skills WHERE id='$SKILL_ID';" | tr -d '[:space:]')
assert_eq "t" "$HAS_EVALS"

step "T70.2b" "Provenance resolved to the real v1 HEAD (not a mock/placeholder value)"
assert_eq "$COMMIT_V1" "$(resolved_commit_of "$SKILL_ID")"

SCANNER_OK=0
step "T70.3" "Initial security scan resolves (needs the security-scanner sidecar)"
SCAN_RES=$(curl -s -X POST "$GATEWAY_URL/v1/skills/$SKILL_ID/security/runs" -H "Authorization: Bearer $KAI_TOKEN")
SCAN_ID=$(jpath "$SCAN_RES" "['scan_id']" 2>/dev/null || echo "")
if [ -z "$SCAN_ID" ] || [ "$SCAN_ID" = "None" ]; then
  skip "no security scanner configured — scan-dependent steps skipped below"
else
  SCANNER_OK=1
  for _ in $(seq 1 60); do
    [ "$(import_status_of "$SKILL_ID")" != "scanning" ] && break
    sleep 1
  done
  [ "$(import_status_of "$SKILL_ID")" = "active" ] && pass || fail "initial scan did not resolve to active"
fi

if [ "$SCANNER_OK" != "1" ] || [ "$PIPELINE_OK" != "1" ]; then
  step "T70.4" "Drift/shadow-scan/promotion pipeline needs both the scanner AND SHADOW_SCAN_DISPATCH_TOKEN"
  skip "SCANNER_OK=$SCANNER_OK PIPELINE_OK=$PIPELINE_OK — see chapter header; honesty/eval-interop surfaces below still run where they don't need the pipeline"
else
  step "T70.4" "Fixture drifts to v2; on-demand check-update detects it for real"
  cat >> "$FIXTURE/SKILL.md" <<'EOF'

Version 2 - drifted content.
EOF
  git -C "$FIXTURE" add SKILL.md
  git -C "$FIXTURE" commit -q -m "v2"
  COMMIT_V2=$(git -C "$FIXTURE" rev-parse HEAD)
  CHECK1=$(check_update_until "$SKILL_ID" "$COMMIT_V2")
  assert_eq "True" "$(jpython "$CHECK1" "d.get('update_available')==True")"

  step "T70.5" "  …drift_commit recorded = the real v2 commit (not a fixture/mock value)"
  assert_eq "$COMMIT_V2" "$(drift_commit_of "$SKILL_ID")"

  step "T70.6" "A forced dispatch tick stages AND shadow-scans the candidate — regression test for the RecordDriftCheck RETURNING bug (isNewDrift was always false, so candidate_state never left '')"
  CAND_STATE=""
  for _ in $(seq 1 60); do
    CAND_STATE=$(candidate_state_of "$SKILL_ID")
    [ "$CAND_STATE" = "resolved" ] && break
    dispatch_now >/dev/null
    sleep 1
  done
  assert_eq "resolved" "$CAND_STATE"

  SHADOW_ID=$(shadow_scan_id_of "$SKILL_ID")
  step "T70.7" "  …the shadow scan is marked is_shadow=true, verdict clean, candidate_commit = v2"
  SHADOW_ROW=$(psql_exec -c "SELECT status||'|'||is_shadow||'|'||candidate_commit FROM skill_security_scans WHERE id='$SHADOW_ID';")
  # is_shadow renders as the full word "true" here (Postgres casts boolean to
  # text via || concatenation, unlike a bare boolean column select which psql
  # prints as 't'/'f' — see T70.12 below for that shape).
  assert_eq "clean|true|$COMMIT_V2" "$(echo "$SHADOW_ROW" | tr -d '[:space:]')"

  step "T70.8" "  …the live skill's shield rollup still reads the ORIGINAL scan, never the shadow one (shadow scans excluded from the rollup)"
  LIVE_SHIELD=$(curl -s "$REGISTRY_URL/v1/skills/$SKILL_ID" -H "Authorization: Bearer $KAI_TOKEN")
  assert_eq "clean" "$(jpython "$LIVE_SHIELD" "d.get('lifecycle',{}).get('shield','')")"

  step "T70.9" "Re-import PROMOTES the clean candidate into a draft — response says promoted:true, draft:true (ADR-0186 §7)"
  PROMO=$(reimport "$SKILL_ID")
  assert_eq "True" "$(jpython "$PROMO" "d.get('promoted')==True and d.get('draft')==True")"

  step "T70.10" "  …resolved_commit now = v2, drift/candidate/shadow_scan_id all cleared"
  assert_eq "$COMMIT_V2|||" "$(psql_exec -c "SELECT resolved_commit||'|'||drift_commit||'|'||candidate_state||'|'||coalesce(shadow_scan_id::text,'') FROM skill_external_imports WHERE skill_id='$SKILL_ID';" | tr -d '[:space:]')"

  step "T70.11" "  …import_status NEVER left 'active' — zero-downtime promotion, not a re-quarantine"
  assert_eq "active" "$(import_status_of "$SKILL_ID")"

  step "T70.12" "  …the promoted scan is re-admitted as scan-of-record: is_shadow flipped to false"
  assert_eq "f" "$(psql_exec -c "SELECT is_shadow FROM skill_security_scans WHERE id='$SHADOW_ID';" | tr -d '[:space:]')"

  step "T70.13" "  …the skill's working copy is the promoted candidate's, byte for byte (no re-fetch at promotion)"
  BODY=$(curl -s "$REGISTRY_URL/v1/skills/$SKILL_ID" -H "Authorization: Bearer $KAI_TOKEN")
  echo "$BODY" | grep -qi "Version 2 - drifted content" && pass || fail "working copy is not the promoted candidate's"

  step "T70.13b" "  …agents still run v1: the update is draft v2, carrying its clean scan, until the owner makes it live"
  assert_eq "1|2|True|clean" "$(jpython "$BODY" "'%s|%s|%s|%s' % (d['versions']['live']['seq'], d['versions']['draft']['seq'], d['versions']['unpublished_changes'], d['versions']['draft']['lifecycle'].get('shield',''))")"

  step "T70.13c" "  …make live: v2 is live and the live shield is the promoted scan's clean verdict"
  assert_eq "2" "$(jpython "$(make_live "$SKILL_ID")" "d.get('live_seq')")"
  BODY=$(curl -s "$REGISTRY_URL/v1/skills/$SKILL_ID" -H "Authorization: Bearer $KAI_TOKEN")
  assert_eq "clean|False" "$(jpython "$BODY" "'%s|%s' % (d.get('lifecycle',{}).get('shield',''), d['versions']['unpublished_changes'])")"

  # ---- Decay: drift twice before acting; the FIRST shadow scan must never
  # attach to the SECOND drift. ---------------------------------------------
  step "T70.14" "Decay: drift to v3, detect, and stage — but drift AGAIN to v4 before dispatching"
  cat >> "$FIXTURE/SKILL.md" <<'EOF'

Version 3 - will be superseded before promotion.
EOF
  git -C "$FIXTURE" add SKILL.md
  git -C "$FIXTURE" commit -q -m "v3"
  COMMIT_V3=$(git -C "$FIXTURE" rev-parse HEAD)
  check_update_until "$SKILL_ID" "$COMMIT_V3" >/dev/null
  assert_eq "$COMMIT_V3" "$(drift_commit_of "$SKILL_ID")"

  cat >> "$FIXTURE/SKILL.md" <<'EOF'

Version 4 - the commit that should actually end up promoted.
EOF
  git -C "$FIXTURE" add SKILL.md
  git -C "$FIXTURE" commit -q -m "v4"
  COMMIT_V4=$(git -C "$FIXTURE" rev-parse HEAD)
  sleep 1.1 # clear the 1s manual-check floor set for this chapter
  check_update_until "$SKILL_ID" "$COMMIT_V4" >/dev/null

  step "T70.15" "  …drift_commit overwritten in place to v4, never v3"
  assert_eq "$COMMIT_V4" "$(drift_commit_of "$SKILL_ID")"

  step "T70.16" "  …dispatch stages+scans v4; promotion installs v4, v3 is never seen live"
  CAND_STATE=""
  for _ in $(seq 1 60); do
    CAND_STATE=$(candidate_state_of "$SKILL_ID")
    [ "$CAND_STATE" = "resolved" ] && break
    dispatch_now >/dev/null
    sleep 1
  done
  assert_eq "resolved" "$CAND_STATE"
  PROMO2=$(reimport "$SKILL_ID")
  assert_eq "True" "$(jpython "$PROMO2" "d.get('promoted')==True")"
  assert_eq "$COMMIT_V4" "$(resolved_commit_of "$SKILL_ID")"
  assert_eq "2" "$(jpython "$(make_live "$SKILL_ID")" "d.get('live_seq')-1")"

  # ---- Static-failure short-circuit: a candidate that can't even pass
  # skillspec never reaches the shield, and never becomes promotable. -------
  step "T70.17" "A drift to content that fails static conformance short-circuits: flagged via 'skillspec-static', no promotable content"
  cat > "$FIXTURE/SKILL.md" <<'EOF'
---
name: drift-canary
---

No description field — must fail skillspec conformance.
EOF
  git -C "$FIXTURE" add SKILL.md
  git -C "$FIXTURE" commit -q -m "v5 - broken frontmatter"
  COMMIT_V5=$(git -C "$FIXTURE" rev-parse HEAD)
  sleep 1.1
  check_update_until "$SKILL_ID" "$COMMIT_V5" >/dev/null
  CAND_STATE=""
  for _ in $(seq 1 60); do
    CAND_STATE=$(candidate_state_of "$SKILL_ID")
    [ "$CAND_STATE" = "resolved" ] && break
    dispatch_now >/dev/null
    sleep 1
  done
  assert_eq "resolved" "$CAND_STATE"

  BAD_SHADOW_ID=$(shadow_scan_id_of "$SKILL_ID")
  step "T70.18" "  …the static failure is recorded as adapter 'skillspec-static', status flagged — no shield scan spent on unparseable content"
  STATIC_ROW=$(psql_exec -c "SELECT sc.status||'|'||r.adapter FROM skill_security_scans sc JOIN skill_security_scan_results r ON r.scan_id=sc.id WHERE sc.id='$BAD_SHADOW_ID';")
  assert_eq "flagged|skillspec-static" "$(echo "$STATIC_ROW" | tr -d '[:space:]')"

  step "T70.19" "  …candidate content is cleared (nothing to promote); reimport falls back rather than promoting garbage"
  CAND_CONTENT_CLEARED=$(psql_exec -c "SELECT (candidate_body_encrypted IS NULL) FROM skill_external_imports WHERE skill_id='$SKILL_ID';" | tr -d '[:space:]')
  assert_eq "t" "$CAND_CONTENT_CLEARED"
fi

# =============================================================================
# Slice 2: SHA-pinned imports are excluded from monitoring by design.
# =============================================================================
PIN_FIXTURE="$WORK_DIR/pin-fixture"
new_fixture "$PIN_FIXTURE" "drift-canary-pinned" "Pinned canary, never monitored."
PIN_COMMIT=$(git -C "$PIN_FIXTURE" rev-parse HEAD)

step "T70.20" "Import pinned at a full commit SHA"
PIN_OUT=$(cli_as kai plugin skill import -url "$GIT_HTTP_URL/pin-fixture/.git" -ref "$PIN_COMMIT" 2>/dev/null)
PIN_ID=$(jpath "$PIN_OUT" "['id']")
assert_nonempty "$PIN_ID"

step "T70.21" "check-update reports pinned/not-monitored instead of checking upstream"
PIN_CHECK=$(check_update "$PIN_ID")
assert_eq "pinned|True" "$(jpython "$PIN_CHECK" "d.get('status','')")|$(jpython "$PIN_CHECK" "d.get('monitored')==False")"

# =============================================================================
# Slice 4: near-miss mapping + unrecognized-skip + never-clobber.
# =============================================================================
NM_FIXTURE="$WORK_DIR/nearmiss-fixture"
new_fixture "$NM_FIXTURE" "drift-canary-nearmiss" "Near-miss eval mapping canary."
mkdir -p "$NM_FIXTURE/evals"
cat > "$NM_FIXTURE/evals/evals.json" <<'EOF'
{"evals":[{"id":1,"input":"Say hello","criteria":["The response is friendly"]}]}
EOF
git -C "$NM_FIXTURE" add evals/evals.json
git -C "$NM_FIXTURE" commit -q -m "near-miss evals"

step "T70.22" "A near-miss eval shape (input/criteria) is translated, not rejected"
NM_OUT=$(cli_as kai plugin skill import -url "$GIT_HTTP_URL/nearmiss-fixture/.git" 2>/dev/null)
NM_ID=$(jpath "$NM_OUT" "['id']")
assert_eq "True|True" "$(jpython "$NM_OUT" "d.get('eval_import',{}).get('usable')==True")|$(jpython "$NM_OUT" "d.get('eval_import',{}).get('translated')==True")"

step "T70.23" "  …the translated evals_json actually uses prompt/expected_output/assertions field names"
NM_EVALS=$(psql_exec -c "SELECT evals_json FROM skills WHERE id='$NM_ID';")
echo "$NM_EVALS" | grep -q '"prompt"' && echo "$NM_EVALS" | grep -q '"assertions"' && pass || fail "translated evals_json missing expected field names: $NM_EVALS"

UNREC_FIXTURE="$WORK_DIR/unrecognized-fixture"
new_fixture "$UNREC_FIXTURE" "drift-canary-unrecognized" "Unrecognized eval format canary."
mkdir -p "$UNREC_FIXTURE/evals"
cat > "$UNREC_FIXTURE/evals/evals.json" <<'EOF'
{"evals":[{"name":"test_one"},{"name":"test_two"}]}
EOF
git -C "$UNREC_FIXTURE" add evals/evals.json
git -C "$UNREC_FIXTURE" commit -q -m "unrecognized evals"

step "T70.24" "An unrecognized eval format is skipped with a named notice — never silently dropped"
UNREC_OUT=$(cli_as kai plugin skill import -url "$GIT_HTTP_URL/unrecognized-fixture/.git" 2>/dev/null)
UNREC_ID=$(jpath "$UNREC_OUT" "['id']")
assert_eq "True|2" "$(jpython "$UNREC_OUT" "d.get('eval_import',{}).get('usable')==False")|$(jpython "$UNREC_OUT" "d.get('eval_import',{}).get('case_count')")"
assert_nonempty "$(jpython "$UNREC_OUT" "d.get('eval_import',{}).get('note','')")"

step "T70.25" "  …and evals_json was NOT written for the unrecognized case"
UNREC_HAS_EVALS=$(psql_exec -c "SELECT (evals_json IS NOT NULL) FROM skills WHERE id='$UNREC_ID';" | tr -d '[:space:]')
assert_eq "f" "$UNREC_HAS_EVALS"

step "T70.26" "Never-clobber: a Partner's own authored evals survive a reimport even when upstream ships different ones"
CLOBBER_FIXTURE="$WORK_DIR/clobber-fixture"
new_fixture "$CLOBBER_FIXTURE" "drift-canary-clobber" "Never-clobber canary v1 (no evals yet)."
CLOBBER_OUT=$(cli_as kai plugin skill import -url "$GIT_HTTP_URL/clobber-fixture/.git" 2>/dev/null)
CLOBBER_ID=$(jpath "$CLOBBER_OUT" "['id']")
assert_nonempty "$CLOBBER_ID"
# Simulate a Partner authoring their own evals through the normal Silver flow
# (ADR-0036: E2E owns this kind of state setup directly).
psql_exec -c "UPDATE skills SET evals_json = '{\"evals\":[{\"id\":99,\"prompt\":\"partner authored this\",\"assertions\":[\"keep me\"]}]}'::jsonb WHERE id='$CLOBBER_ID';" >/dev/null
# Upstream now ships its OWN, different evals.
mkdir -p "$CLOBBER_FIXTURE/evals"
cat > "$CLOBBER_FIXTURE/evals/evals.json" <<'EOF'
{"evals":[{"id":1,"prompt":"upstream's own eval","assertions":["should NOT appear"]}]}
EOF
git -C "$CLOBBER_FIXTURE" add evals/evals.json
git -C "$CLOBBER_FIXTURE" commit -q -m "upstream evals added"
# replace_draft: on an active skill the authored evals are an unpublished edit,
# and this re-import goes ahead over it on purpose — evals still never clobber.
reimport "$CLOBBER_ID" '{"replace_draft":true}' >/dev/null
CLOBBER_FINAL=$(psql_exec -c "SELECT evals_json FROM skills WHERE id='$CLOBBER_ID';")
echo "$CLOBBER_FINAL" | grep -q "partner authored this" && pass || fail "Partner's authored evals were overwritten: $CLOBBER_FINAL"

step "T70.27" "  …upstream's evals were NOT silently adopted"
echo "$CLOBBER_FINAL" | grep -q "should NOT appear" && fail "upstream evals leaked into a Partner-authored evals_json" || pass

# Cleanup.
for sid in "$SKILL_ID" "$PIN_ID" "$NM_ID" "$UNREC_ID" "$CLOBBER_ID"; do
  [ -n "${sid:-}" ] || continue
  psql_exec -c "DELETE FROM skill_security_scan_results WHERE scan_id IN (SELECT id FROM skill_security_scans WHERE skill_id='$sid');" >/dev/null
  psql_exec -c "DELETE FROM skill_security_scans WHERE skill_id='$sid';" >/dev/null
  psql_exec -c "DELETE FROM skill_external_imports WHERE skill_id='$sid';" >/dev/null
done
psql_exec -c "DELETE FROM skills WHERE id IN ('$SKILL_ID','$PIN_ID','$NM_ID','$UNREC_ID','$CLOBBER_ID');" >/dev/null

print_summary
