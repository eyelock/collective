#!/usr/bin/env bash
# Offline tests for deploy.sh's ADR-0163 S3 guards. No AWS, no Docker: both
# guards fire before any fetch-secrets/render-config/docker action, purely off
# argument parsing and path basenames — so an empty COLLECTIVE_PROD_DIR (no
# compose file, no shims) is enough to prove them, then let the script die at
# the next step (Preflight's "compose file not found") to prove it got PAST
# the guard under test. Run: ./deploy.test.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
DEPLOY="$HERE/deploy.sh"
PASS=0; FAIL=0
ok()    { printf '  ok   %s\n' "$*"; PASS=$((PASS+1)); }
bad()   { printf '  FAIL %s\n' "$*" >&2; FAIL=$((FAIL+1)); }
check() { if eval "$2"; then ok "$1"; else bad "$1 — assertion failed: $2"; fi; }

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# run CHANNEL_ARGS... -- TAG_ARGS... — invokes deploy.sh with the given extra
# env already exported by the caller; captures combined output to $OUT, exit
# code to $RC. COLLECTIVE_PROD_DIR always points at an empty scratch dir (no
# compose file, no shims) so a script that gets past both guards dies
# deterministically at Preflight instead of touching Docker/AWS.
run_deploy() {
  set +e
  # shellcheck disable=SC2034  # OUT is read by callers after run_deploy returns
  OUT="$("$DEPLOY" "$@" 2>&1)"
  RC=$?
  set -e
}

EMPTY_PROD_DIR="$WORK/prod-dir"; mkdir -p "$EMPTY_PROD_DIR"

# =============================================================================
echo "== pre-release guard (ADR-0163 S3 guard #1) =="

# 1. prod + pre-release tag → rejected immediately, never reaches Preflight.
COLLECTIVE_PROD_DIR="$EMPTY_PROD_DIR" COLLECTIVE_ENV_FILE="$WORK/prod.env" \
  run_deploy --channel prod v0.6.0-rc.1
check "prod rejects vX.Y.Z-rc.N"          "[ $RC -ne 0 ]"
check "prod rejection names pre-release"  "printf '%s' \"\$OUT\" | grep -q 'pre-release tag'"
check "prod rejection never reaches Preflight" "! printf '%s' \"\$OUT\" | grep -q 'compose file not found'"

# 2. prod + a plain release tag → passes the guard, dies later (Preflight).
COLLECTIVE_PROD_DIR="$EMPTY_PROD_DIR" COLLECTIVE_ENV_FILE="$WORK/prod.env" \
  run_deploy --channel prod v0.7.0
check "prod accepts vX.Y.Z (no pre-release rejection)" "! printf '%s' \"\$OUT\" | grep -q 'pre-release tag'"
check "prod vX.Y.Z reaches Preflight"                  "printf '%s' \"\$OUT\" | grep -q 'compose file not found'"

# 3. edge + the SAME pre-release tag → accepted (edge has no such restriction).
COLLECTIVE_PROD_DIR="$EMPTY_PROD_DIR" COLLECTIVE_ENV_FILE="$WORK/edge.env" \
  run_deploy --channel edge v0.6.0-rc.1
check "edge accepts vX.Y.Z-rc.N"      "! printf '%s' \"\$OUT\" | grep -q 'pre-release tag'"
check "edge vX.Y.Z-rc.N reaches Preflight" "printf '%s' \"\$OUT\" | grep -q 'compose file not found'"

# 4. legacy (no --channel) + a pre-release tag → unaffected (only prod is gated).
COLLECTIVE_PROD_DIR="$EMPTY_PROD_DIR" COLLECTIVE_ENV_FILE="$WORK/env" \
  run_deploy v0.6.0-rc.1
check "legacy mode accepts vX.Y.Z-rc.N (no channel = no restriction)" \
  "! printf '%s' \"\$OUT\" | grep -q 'pre-release tag'"
check "legacy vX.Y.Z-rc.N reaches Preflight" "printf '%s' \"\$OUT\" | grep -q 'compose file not found'"

# =============================================================================
echo "== channel-agreement assertion (ADR-0163 S3 guard #2/#3) =="

# 5. env-file basename doesn't name the channel.
COLLECTIVE_PROD_DIR="$EMPTY_PROD_DIR" COLLECTIVE_ENV_FILE="$WORK/wrong.env" \
  run_deploy --channel prod v0.7.0
check "mismatched env-file aborts non-zero"   "[ $RC -ne 0 ]"
check "mismatched env-file names the invariant" "printf '%s' \"\$OUT\" | grep -q 'channel-agreement.*env-file'"
check "mismatched env-file never reaches Preflight" "! printf '%s' \"\$OUT\" | grep -q 'compose file not found'"

# 6. compose project overridden to the OTHER channel's project name.
COLLECTIVE_PROD_DIR="$EMPTY_PROD_DIR" COLLECTIVE_ENV_FILE="$WORK/prod.env" \
  COLLECTIVE_COMPOSE_PROJECT="collective-edge" \
  run_deploy --channel prod v0.7.0
check "mismatched compose project aborts non-zero"  "[ $RC -ne 0 ]"
check "mismatched project names the invariant"      "printf '%s' \"\$OUT\" | grep -q 'channel-agreement.*compose project'"

# 7. VERSION marker overridden to the OTHER channel's marker.
COLLECTIVE_PROD_DIR="$EMPTY_PROD_DIR" COLLECTIVE_ENV_FILE="$WORK/prod.env" \
  COLLECTIVE_VERSION_FILE="$EMPTY_PROD_DIR/edge.VERSION" \
  run_deploy --channel prod v0.7.0
check "mismatched VERSION marker aborts non-zero" "[ $RC -ne 0 ]"
check "mismatched marker names the invariant"     "printf '%s' \"\$OUT\" | grep -q 'channel-agreement.*VERSION marker'"

# 8. the mirror case: edge env-file used for a prod deploy.
COLLECTIVE_PROD_DIR="$EMPTY_PROD_DIR" COLLECTIVE_ENV_FILE="$WORK/edge.env" \
  run_deploy --channel prod v0.7.0
check "prod deploy against edge's env-file aborts" "[ $RC -ne 0 ]"
check "names the isolation invariant"              "printf '%s' \"\$OUT\" | grep -q 'ADR-0163 channel isolation'"

# 9. fully-consistent wiring passes the assertion (reaches Preflight instead).
COLLECTIVE_PROD_DIR="$EMPTY_PROD_DIR" COLLECTIVE_ENV_FILE="$WORK/prod.env" \
  run_deploy --channel prod v0.7.0
check "consistent wiring passes channel-agreement" "! printf '%s' \"\$OUT\" | grep -q 'channel-agreement'"
check "consistent wiring reaches Preflight"         "printf '%s' \"\$OUT\" | grep -q 'compose file not found'"

# 10. an unknown channel name is rejected outright.
COLLECTIVE_PROD_DIR="$EMPTY_PROD_DIR" run_deploy --channel staging v0.7.0
check "unknown --channel value is rejected" "[ $RC -ne 0 ] && printf '%s' \"\$OUT\" | grep -q 'unknown channel'"

printf '\n%d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
