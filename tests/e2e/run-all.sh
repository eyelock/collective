#!/usr/bin/env bash
# Runs every numbered E2E script in order, aggregates results into
# tests/e2e/last-run.json (sensor-friendly), exits non-zero if any failed.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
RUNS_DIR="$HERE/.runs"
LAST_RUN_JSON="$HERE/last-run.json"

# --- iron rule: e2e never incurs real LLM spend (0.6-closeout S5, #432) -----
#
# Every chapter that touches an LLM-configured agent branches on the presence
# of a real vendor key and stays on a canned/deterministic path without one —
# that's a per-chapter convention (see 10-llm-agents.sh, 40-concierge-tool-use.sh,
# 60-63, etc.), not something the runner enforces. This is the runner-level
# backstop: refuse to even start the suite if a real vendor key is sitting in
# the environment, so a stray export can't turn a routine `make test-e2e` (or
# the CI/nightly job) into a live, paid run.
#
# Deliberate live/eval runs are opt-in and go through a single named escape
# hatch (E2E_ALLOW_LIVE_SPEND=1), not by unsetting this check.
REAL_VENDOR_KEY_VARS="ANTHROPIC_API_KEY OPENAI_API_KEY GOOGLE_API_KEY GEMINI_API_KEY"
if [ "${E2E_ALLOW_LIVE_SPEND:-0}" != "1" ]; then
  live_keys=""
  for var in $REAL_VENDOR_KEY_VARS; do
    val="${!var:-}"
    [ -n "$val" ] && live_keys="$live_keys $var"
  done
  if [ -n "$live_keys" ]; then
    echo "############################################################" >&2
    echo "REFUSING TO RUN: real vendor key(s) present in the environment:$live_keys" >&2
    echo "The e2e suite must never incur real LLM spend. Unset the key(s) above" >&2
    echo "before running 'make test-e2e', or set E2E_ALLOW_LIVE_SPEND=1 if this is" >&2
    echo "a deliberate, opt-in live run (real vendor spend WILL occur)." >&2
    echo "############################################################" >&2
    exit 1
  fi
fi

# Schema is owned by goose migrations (ADR-0053) — the postgres image no longer
# loads init.sql. Apply pending migrations before any script runs so the suite
# is self-sufficient against a freshly-booted (or just-migrated) database.
# Idempotent: re-applying the recorded baseline is a no-op.
REPO_ROOT=$(cd "$HERE/../.." && pwd)
echo "Applying database migrations (goose)..."
(cd "$REPO_ROOT/tools/migrate" && go run . up) || {
  echo "migrate up failed — is Postgres up? (make dev-infra)" >&2
  exit 1
}

# No migration grants the platform model-admin role (ADR-0150); chapter 57
# needs kai to hold it.
"$REPO_ROOT/tools/dev/seed-platform-admin.sh" || {
  echo "platform admin seed failed" >&2
  exit 1
}

# Clear previous per-script summaries so stale results don't leak in.
rm -rf "$RUNS_DIR"
mkdir -p "$RUNS_DIR"

TOTAL_PASS=0
TOTAL_FAIL=0
FAILED_SCRIPTS=()
CRASHED_SCRIPTS=()
SPEND_VIOLATIONS=()
EXPECTED_NAMES=""
SUITE_START=$(date +%s)

# --- meter canary (0.6-closeout S5, #432) -----------------------------------
# llm_usage.computed_cost is append-only (never truncated by reset.sh — it's
# the billing ledger, ADR-0117) and prices WHATEVER tokens were reported,
# real or synthetic — a few chapters deliberately POST synthetic usage to
# prove the pricing math (no live model involved). So "any nonzero cost"
# isn't itself the signal; a nonzero cost delta from a chapter OTHER than the
# ones that are supposed to produce one is. That's exactly what would happen
# if a real vendor call ever slipped past the key-guard above.
# 74-routing-candidates.sh INSERTs synthetic llm_usage rows (no model call) to
# make a skill "hot" for the ADR-0159 candidate trigger math.
COST_CANARY_ALLOWLIST="56-cost-metering.sh 57-multi-vendor-byok.sh 58-true-cost-distribution.sh 74-routing-candidates.sh"
llm_usage_cost_total() {
  docker compose exec -T postgres psql -U collective -d collective -tA \
    -c "SELECT COALESCE(SUM(computed_cost),0) FROM llm_usage;" 2>/dev/null | tr -d ' \r\n'
}

shopt -s nullglob
# Run wave scripts (W0, W1, …) before numbered tutorial scripts — they
# validate the foundations the tutorials build on.
script_list=()
for script in "$HERE"/W[0-9]*.sh; do script_list+=("$script"); done
for script in "$HERE"/[0-9][0-9]-*.sh; do script_list+=("$script"); done
for script in "${script_list[@]}"; do
  echo
  name="$(basename "$script")"
  cost_before=$(llm_usage_cost_total)
  output=$("$script" 2>&1)
  rc=$?
  cost_after=$(llm_usage_cost_total)
  echo "$output"
  EXPECTED_NAMES+="${name%.sh}"$'\n'
  p=$(echo "$output" | awk '/^  Pass:/ {print $2}')
  f=$(echo "$output" | awk '/^  Fail:/ {print $2}')
  TOTAL_PASS=$((TOTAL_PASS + ${p:-0}))
  TOTAL_FAIL=$((TOTAL_FAIL + ${f:-0}))
  # Trust the child's exit code, not its stdout. A chapter that crashes before
  # print_summary emits no "  Fail:" line, so scraping alone counts it 0/0 and
  # the suite stays green. rc != 0 is always a failure; when no countable
  # failure was parsed (a crash) synthesize one so TOTAL_FAIL turns the suite red.
  if [ "$rc" -ne 0 ]; then
    FAILED_SCRIPTS+=("$name")
    if [ "${f:-0}" -eq 0 ]; then
      TOTAL_FAIL=$((TOTAL_FAIL + 1))
      CRASHED_SCRIPTS+=("$name")
    fi
  fi
  # Meter canary: a chapter outside the allowlist moved computed_cost — treat
  # as a suite failure regardless of its own pass/fail count, and regardless
  # of whether the key-guard above should have prevented it.
  #
  # Compare NUMERICALLY, not as strings: SUM(computed_cost) formats an empty
  # table as "0" but a table carrying a zero-cost row as "0.000000", so a string
  # "!=" false-trips (0 vs 0.000000) on chapters that legitimately write a
  # zero-cost llm_usage row under the mock runtime (e.g. 27-partner-runtime).
  # computed_cost is append-only + non-negative, so REAL spend == a positive
  # delta; awk exits 0 iff cost_after strictly exceeds cost_before.
  if [ -n "$cost_before" ] && [ -n "$cost_after" ] \
     && awk "BEGIN{exit !(($cost_after) > ($cost_before))}"; then
    case " $COST_CANARY_ALLOWLIST " in
      *" $name "*) ;; # expected synthetic-cost chapter
      *)
        echo "  !! METER CANARY TRIPPED: $name moved llm_usage computed_cost ($cost_before -> $cost_after)" >&2
        SPEND_VIOLATIONS+=("$name: $cost_before -> $cost_after")
        if [[ ! " ${FAILED_SCRIPTS[*]:-} " == *" $name "* ]]; then
          FAILED_SCRIPTS+=("$name")
        fi
        TOTAL_FAIL=$((TOTAL_FAIL + 1))
        ;;
    esac
  fi
  if [ "$rc" -eq 0 ] && [ "${f:-0}" -ne 0 ]; then
    FAILED_SCRIPTS+=("$name")
  fi
done

SUITE_END=$(date +%s)

# Aggregate per-script JSON into one summary file. Reconcile against the list
# of chapters that actually ran: one that crashed before print_summary never
# wrote its .runs JSON, so without this it would vanish from the aggregate
# instead of counting as a failure. Each missing chapter becomes a synthetic
# crash failure so the aggregate verdict (ok) goes red too.
RUNS_DIR="$RUNS_DIR" SUITE_START="$SUITE_START" SUITE_END="$SUITE_END" \
  EXPECTED_NAMES="$EXPECTED_NAMES" \
  python3 -c '
import json, os, glob, datetime
runs_dir = os.environ["RUNS_DIR"]
suite_start = int(os.environ["SUITE_START"])
suite_end = int(os.environ["SUITE_END"])
expected = [n for n in os.environ.get("EXPECTED_NAMES", "").split("\n") if n]

scripts = []
for f in sorted(glob.glob(os.path.join(runs_dir, "*.json"))):
    with open(f) as fh:
        scripts.append(json.load(fh))

# A chapter that crashed before print_summary wrote no JSON — synthesize a
# failed entry so the crash surfaces in the aggregate instead of being dropped.
present = {s["name"] for s in scripts}
for name in expected:
    if name not in present:
        scripts.append({
            "name": name, "pass": 0, "fail": 1, "skip": 0,
            "failed_ids": [name + ":crashed"], "crashed": True,
            "duration_seconds": 0,
        })
scripts.sort(key=lambda s: s["name"])

total = {"pass": 0, "fail": 0, "skip": 0}
failed_ids = []
for s in scripts:
    total["pass"] += s["pass"]
    total["fail"] += s["fail"]
    total["skip"] += s["skip"]
    failed_ids.extend(s["failed_ids"])

agg = {
  "schema_version": 1,
  "started_at": datetime.datetime.fromtimestamp(suite_start, datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
  "ended_at":   datetime.datetime.fromtimestamp(suite_end, datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
  "duration_seconds": suite_end - suite_start,
  "ok": total["fail"] == 0,
  "totals": total,
  "failed_ids": failed_ids,
  "scripts": [
    {
      "name": s["name"],
      "pass": s["pass"],
      "fail": s["fail"],
      "skip": s["skip"],
      "failed_ids": s["failed_ids"],
      "crashed": s.get("crashed", False),
      "duration_seconds": s.get("duration_seconds", 0),
    }
    for s in scripts
  ],
}
print(json.dumps(agg, indent=2))
' > "$LAST_RUN_JSON"

echo
echo "###############################################################"
echo "#  Collective E2E summary"
echo "###############################################################"
printf "  Pass:      %d\n" "$TOTAL_PASS"
printf "  Fail:      %d\n" "$TOTAL_FAIL"
if [ "${#CRASHED_SCRIPTS[@]}" -gt 0 ]; then
  echo "  CRASHED (no summary, counted as failures): ${CRASHED_SCRIPTS[*]}"
fi
if [ "${#FAILED_SCRIPTS[@]}" -gt 0 ]; then
  echo "  Failures: ${FAILED_SCRIPTS[*]}"
fi
if [ "${#SPEND_VIOLATIONS[@]}" -gt 0 ]; then
  echo "  METER CANARY TRIPPED (real spend suspected): ${SPEND_VIOLATIONS[*]}"
fi
echo "  Summary:   $LAST_RUN_JSON"
echo "###############################################################"

[ "$TOTAL_FAIL" -eq 0 ]
