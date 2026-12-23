#!/usr/bin/env bash
# coverage sensor — per-package line-coverage rollup as JSON.
#
# Runs `go test -coverprofile` across every Go module, parses the
# profile, emits one record per package plus an overall summary.
#
# Output (stdout) is JSON. Errors go to stderr; the script always
# emits parseable JSON so a YNH loop driver can ingest it directly.
#
# Exit 0 = overall line coverage is at or above COVERAGE_THRESHOLD.
# Exit 1 = below it, INCLUDING the case where nothing could be measured at
# all (total_statements == 0). A sensor that measured nothing must not
# report green — that is precisely the failure `ynh check --calibrate`
# exists to catch.
#
# ROOT is the WORKING DIRECTORY, not the location of this script. `ynh check`
# runs a sensor from the tree under test, and `ynh check --calibrate` runs it
# from a reference fixture; a sensor that cd'd to its own repository root would
# analyse the repository in both cases and the fixture would prove nothing.
# SELF stays pinned to this checkout for things that belong to the sensor
# rather than to the tree it is examining.
set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT=$PWD
# shellcheck source=tools/sensors/lib.sh
. "$HERE/lib.sh"

# Floor the overall percentage must clear. Mirrors DIFFCOV_THRESHOLD in
# diff-coverage.sh; 70 sits just under the 71.0% measured on develop, so a
# real regression turns the gate red rather than being absorbed silently.
THRESHOLD="${COVERAGE_THRESHOLD:-70}"

PROFILE_DIR=$(mktemp -d)
trap 'rm -rf "$PROFILE_DIR"' EXIT

# Walk every go.mod and run coverage. Concierge (TS) is skipped here —
# its coverage is its own sensor (TODO when we wire vitest --coverage).
modules=()
while IFS= read -r dir; do
  modules+=("$dir")
done < <(go_modules "$ROOT")

declare -a packages_json=()
overall_covered=0
overall_total=0

for mod in "${modules[@]}"; do
  module_name=$(basename "$mod")
  profile="$PROFILE_DIR/${module_name}.out"
  (cd "$mod" && env $(gowork_flag "$ROOT" "$mod") go test -coverprofile="$profile" ./... 2>/dev/null >/dev/null) || true
  [ -f "$profile" ] || continue

  # Parse the profile. Format:
  #   github.com/.../pkg/file.go:start.col,end.col stmts hits
  # Line-coverage approximation: count statements with hits>0 / total statements.
  # Excluded per ADR-0036 (same as diffcov gate): *_store.go and main.go are
  # E2E-tested by design and are never unit-testable.
  #
  # tools/demo-seed is excluded on the same grounds and by the same authority
  # — DIFFCOV_EXCLUDE in diff-coverage.sh has carried `tools/demo-seed/*.go`
  # since #205, on the rationale that it is pure live-API integration code
  # with no unit-testable branch logic short of mocking the whole HTTP layer.
  # It was invisible here until this commit only because the workspace error
  # meant `go test` never produced a profile for it; now that the module is
  # genuinely measured, the gate's declared "same as diffcov" exclusion set
  # has to actually include it. Note this excludes it from the COVERAGE
  # percentage only — the lint sensor still analyses every line of it.
  while IFS= read -r line; do
    case "$line" in mode:*) continue;; esac
    filepath=$(echo "$line" | awk -F':' '{print $1}')
    filename="${filepath##*/}"
    case "$filepath" in */tools/demo-seed/*) continue;; esac
    case "$filename" in *_store.go|main.go) continue;; esac
    stmts=$(echo "$line" | awk '{print $(NF-1)}')
    hits=$(echo "$line" | awk '{print $NF}')
    [ -z "$filepath" ] || [ -z "$stmts" ] && continue
    overall_total=$((overall_total + stmts))
    [ "$hits" -gt 0 ] && overall_covered=$((overall_covered + stmts))
  done < "$profile"
done

if [ "$overall_total" -gt 0 ]; then
  pct=$(awk "BEGIN { printf \"%.2f\", ($overall_covered / $overall_total) * 100 }")
else
  pct="0.00"
fi

if [ "$overall_total" -gt 0 ] && awk "BEGIN { exit !($pct >= $THRESHOLD) }"; then
  status="pass"
  rc=0
else
  status="fail"
  rc=1
fi

cat <<JSON
{
  "schema": "collective.sensors.coverage.v1",
  "overall": {
    "covered_statements": $overall_covered,
    "total_statements":   $overall_total,
    "percent":            $pct
  },
  "threshold": $THRESHOLD,
  "status":    "$status",
  "note": "Per-package breakdown not yet emitted — wire when we have a focus that needs it."
}
JSON

exit "$rc"
