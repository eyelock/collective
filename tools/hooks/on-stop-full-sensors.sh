#!/usr/bin/env bash
# on-stop-full-sensors — Claude Code on_stop hook.
#
# After every turn, runs YNH's full sensor suite and captures the
# results under tools/sensors/.last/. The summary is emitted on stdout
# so it lands in the agent's next-turn context — the agent is expected
# to bring red sensors back to green before the user has to ask.
#
# Inside `ynh agent run` (YNH_AGENT_SESSION is set) the heavy sensors are left
# to the run's own gate, which checks every turn; running them here as well
# only spends the hook's time limit.
#
# Sensors run (in cheap-to-expensive order, capping at ~15s wall clock):
#
#   build        make build              (fast — already done by after-edit hook)
#   lint         ./tools/sensors/lint.sh (fast — golangci-lint, ~8s warm)
#   unit-tests   make test               (medium — per-service go test)
#   coverage     ./tools/sensors/coverage.sh (medium — coverage analysis)
#   web-health   ./tools/sensors/web-health.sh (fast — curl /health if up)
#   e2e-status   tests/e2e/last-run.json (read-only)
#
# Each result is stashed at tools/sensors/.last/<name>.{json,txt}.
# On green it exits 0 (quiet — summary only to the transcript). On a FAILING
# gating sensor it writes the failures to stderr and exits 2, which surfaces
# them to the agent — but only when stop_hook_active is false, so it blocks at
# most once per stuck state and never loops.
set -uo pipefail

# Claude Code passes the hook payload as JSON on stdin. stop_hook_active is true
# when this hook already fired and the agent is continuing because of it — we
# must not block again then. Absent/empty when the script is run manually.
if [ -t 0 ]; then HOOK_INPUT=""; else HOOK_INPUT=$(cat 2>/dev/null || true); fi
STOP_ACTIVE=$(printf '%s' "$HOOK_INPUT" | python3 -c 'import json,sys
try:
    print(str(json.load(sys.stdin).get("stop_hook_active", False)).lower())
except Exception:
    print("false")' 2>/dev/null || echo false)

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
LAST="$ROOT/tools/sensors/.last"
mkdir -p "$LAST"

# Aggregator — collect headline status per sensor.
declare -a results=()
add_result() { results+=("$1|$2|$3"); }   # name|status|detail

cd "$ROOT"

# --- decide whether the heavy sensors (build/lint/unit-tests/coverage) run ---
# They are a pure function of the Go/TS source + build manifests. Two gates, in
# order:
#   1. No UNCOMMITTED code changes (working tree matches HEAD over the code
#      specs) ⇒ skip entirely. A pristine tree was already verified by CI, so a
#      read-only or planning turn — the common case — re-tests nothing. This is
#      the gate that keeps a clean/fresh worktree from rebuilding on a no-edit
#      turn.
#   2. There ARE changes, but the code fingerprint matches the last sweep ⇒
#      replay the cached results instead of spending minutes rebuilding the
#      identical tree.
# The cheap sensors (web-health, e2e-status) still run every time, since they
# can change on a no-edit turn.
FP_SPECS=(services adapters clients libs domain policy \
          Makefile go.work go.work.sum '*go.mod' '*go.sum' package.json pnpm-lock.yaml)
code_fingerprint() {
  { git ls-files -z -- "${FP_SPECS[@]}" 2>/dev/null
    git ls-files -z --others --exclude-standard -- "${FP_SPECS[@]}" 2>/dev/null
  } | xargs -0 shasum -a 256 2>/dev/null | shasum -a 256 | awk '{print $1}'
}
# has_code_changes — true when the working tree carries uncommitted changes to
# the code specs (tracked diffs vs HEAD, or untracked code files). A clean tree
# returns false: HEAD was already green in CI, so there is nothing new to test.
has_code_changes() {
  git diff --quiet HEAD -- "${FP_SPECS[@]}" 2>/dev/null || return 0
  [ -n "$(git ls-files --others --exclude-standard -- "${FP_SPECS[@]}" 2>/dev/null)" ] && return 0
  return 1
}

CUR_FP=$(code_fingerprint)
RUN_HEAVY=true
SKIP_REASON=""
if [ -n "${YNH_AGENT_SESSION:-}" ]; then
  RUN_HEAVY=false
  SKIP_REASON="ynh agent run: its gate runs build/lint/unit-tests/coverage after each turn"
elif ! has_code_changes; then
  RUN_HEAVY=false
  SKIP_REASON="no uncommitted code changes — skipped build/lint/unit-tests/coverage"
elif [ -n "$CUR_FP" ] && [ -f "$LAST/.fingerprint" ] && [ -f "$LAST/.heavy-results" ] \
   && [ "$CUR_FP" = "$(cat "$LAST/.fingerprint" 2>/dev/null)" ]; then
  RUN_HEAVY=false
  SKIP_REASON="code unchanged since last sweep — replayed build/lint/unit-tests/coverage from cache"
fi

if [ "$RUN_HEAVY" = true ]; then
# --- build ---
if make build >"$LAST/build.txt" 2>&1; then
  add_result "build" "OK" ""
else
  add_result "build" "FAIL" "see tools/sensors/.last/build.txt"
fi

# --- lint ---
# Gate through ynh check, which applies the accepted baseline
# (.ynh/baseline/collective-dev/lint.json): the tree carries known findings, so
# a bare lint.sh exit code would report FAIL on every stop. Without ynh, fall
# back to the script's own exit code.
if command -v ynh >/dev/null 2>&1; then
  ynh check "$ROOT" --only lint,suppressions >"$LAST/lint.txt" 2>&1
else
  ./tools/sensors/lint.sh >"$LAST/lint.txt" 2>&1
fi
if [ $? -eq 0 ]; then
  add_result "lint" "OK" ""
else
  add_result "lint" "FAIL" "see tools/sensors/.last/lint.txt"
fi

# --- unit-tests ---
if make test >"$LAST/unit-tests.txt" 2>&1; then
  add_result "unit-tests" "OK" ""
else
  add_result "unit-tests" "FAIL" "see tools/sensors/.last/unit-tests.txt"
fi

# --- coverage ---
prev_pct=""
if [ -f "$LAST/coverage.json" ]; then
  prev_pct=$(python3 -c 'import json; print(json.load(open("'"$LAST"'/coverage.json"))["overall"]["percent"])' 2>/dev/null || true)
fi
# coverage.sh exits non-zero when the total is under its threshold but still
# prints the figure, so read the percentage whatever the exit code says; ERR is
# only for a run that produced no figure.
./tools/sensors/coverage.sh >"$LAST/coverage.json" 2>>"$LAST/coverage.err"
cov_rc=$?
pct=$(python3 -c 'import json; print(json.load(open("'"$LAST"'/coverage.json"))["overall"]["percent"])' 2>/dev/null || echo "?")
if [ "$cov_rc" -eq 0 ] || [ "$pct" != "?" ]; then
  pct=$(python3 -c 'import json; print(json.load(open("'"$LAST"'/coverage.json"))["overall"]["percent"])' 2>/dev/null || echo "?")
  delta=""
  if [ -n "$prev_pct" ] && [ "$pct" != "?" ]; then
    delta=$(python3 -c "p=$prev_pct; n=$pct; d=n-p; print(f'({\"+\" if d>=0 else \"\"}{d:.2f}pp vs last)')" 2>/dev/null || true)
  fi
  [ "$cov_rc" -eq 0 ] || delta="(below threshold) $delta"
  add_result "coverage" "${pct}%" "$delta"
else
  add_result "coverage" "ERR" "see tools/sensors/.last/coverage.err"
fi

# --- diff-coverage (changed-line gate; local mirror of CI #58 / ADR-0036) ---
./tools/sensors/diff-coverage.sh >"$LAST/diff-coverage.txt" 2>&1
dc_rc=$?
dc_head=$(grep -m1 -e 'diff coverage' -e 'no changed' -e 'CANNOT RUN' "$LAST/diff-coverage.txt" 2>/dev/null || true)
if [ "$dc_rc" -eq 0 ]; then
  add_result "diff-cov" "OK" "$dc_head"
elif [ "$dc_rc" -eq 2 ]; then
  add_result "diff-cov" "ERR" "cannot run, see tools/sensors/.last/diff-coverage.txt"
else
  add_result "diff-cov" "FAIL" "see tools/sensors/.last/diff-coverage.txt"
fi

  # Cache the heavy results + the fingerprint they correspond to, so the next
  # no-code-change turn can replay them without rebuilding.
  : >"$LAST/.heavy-results"
  for r in "${results[@]}"; do printf '%s\n' "$r" >>"$LAST/.heavy-results"; done
  printf '%s\n' "$CUR_FP" >"$LAST/.fingerprint"
else
  # Heavy run skipped — replay cached results when we have them (a fresh worktree
  # with no WIP has none, and that is fine: nothing to report but the cheap ones).
  if [ -z "${YNH_AGENT_SESSION:-}" ] && [ -f "$LAST/.heavy-results" ]; then
    while IFS= read -r r; do [ -n "$r" ] && results+=("$r"); done <"$LAST/.heavy-results"
  fi
fi

# --- web-health (best-effort; skip cleanly if services aren't up) ---
if ./tools/sensors/web-health.sh >"$LAST/web-health.json" 2>"$LAST/web-health.err"; then
  unhealthy=$(python3 -c 'import json; d=json.load(open("'"$LAST"'/web-health.json")); print(len([s for s in d.get("services",[]) if s.get("status")!="ok"]))' 2>/dev/null || echo "?")
  if [ "$unhealthy" = "0" ]; then
    add_result "web-health" "OK" "(all services healthy)"
  else
    add_result "web-health" "WARN" "($unhealthy service(s) not ok — stack may not be up)"
  fi
else
  add_result "web-health" "SKIP" "(stack not up — fine if just editing)"
fi

# --- e2e-status (read-only) ---
if [ -f tests/e2e/last-run.json ]; then
  ok=$(python3 -c 'import json; print(json.load(open("tests/e2e/last-run.json")).get("ok"))' 2>/dev/null || echo "?")
  case "$ok" in
    True)  add_result "e2e-status" "OK" "" ;;
    False) add_result "e2e-status" "FAIL" "see tests/e2e/last-run.json failed_ids" ;;
    *)     add_result "e2e-status" "?"   "(no recent run)" ;;
  esac
else
  add_result "e2e-status" "?" "(no run recorded — run make test-e2e)"
fi

# --- summary to stdout (transcript) ---
echo "═══ on-stop sensor sweep ═══"
[ "$RUN_HEAVY" = true ] || echo "  ($SKIP_REASON)"
fail_count=0
fail_detail=""
for r in "${results[@]}"; do
  IFS='|' read -r name status detail <<<"$r"
  if [ "$status" = "FAIL" ]; then
    fail_count=$((fail_count+1))
    fail_detail+="  - ${name}: ${detail}"$'\n'
  fi
  printf "  %-12s %-10s %s\n" "$name" "$status" "$detail"
done
echo
if [ "$fail_count" -gt 0 ]; then
  echo "$fail_count sensor(s) failing — bring back to green before next significant change."
else
  echo "All gating sensors green."
fi

# --- surface failures to the agent: block once (exit 2 → stderr reaches the model),
#     unless we're already continuing from a prior block (stop_hook_active) ---
if [ "$fail_count" -gt 0 ] && [ "$STOP_ACTIVE" != "true" ] && [ "$RUN_HEAVY" = true ]; then
  {
    echo "on-stop sensor sweep: ${fail_count} gating sensor(s) FAILING — fix before ending the turn:"
    printf '%s' "$fail_detail"
    echo "(full output cached under tools/sensors/.last/)"
  } >&2
  exit 2
fi

exit 0
