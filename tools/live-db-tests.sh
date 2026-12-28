#!/usr/bin/env bash
# live-db-tests — run every Go test that reads DEMO_SEED_DSN against a real,
# freshly migrated Postgres, and fail if any of them skips or does not run (#41).
# A plain `go test` skips them without a database and still reports success.
#
# The tests are found by grep, so a new one is picked up with no list to edit.
# Packages run one at a time: they share the database, and some change rows
# (platform model admins) that others read. Run with no services up — the
# notifier tests need a database that no notifier is projecting from.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
export DEMO_SEED_DSN="${DEMO_SEED_DSN-postgres://collective:dev@localhost:5432/collective?sslmode=disable}"

files=$(git grep -l 'os\.Getenv("DEMO_SEED_DSN")' -- '*_test.go') || {
  echo "live-db-tests: no test reads DEMO_SEED_DSN — the search is broken" >&2
  exit 1
}

log=$(mktemp)
trap 'rm -f "$log"' EXIT
failed=0

for dir in $(printf '%s\n' "$files" | xargs -n1 dirname | sort -u); do
  # Every test function in this package's live-database files.
  names=$(printf '%s\n' "$files" | while read -r f; do
    [ "$(dirname "$f")" = "$dir" ] && sed -nE 's/^func (Test[A-Za-z0-9_]*)\(.*\*testing\.T\).*/\1/p' "$f"
    true
  done)
  echo "=== $dir"
  (cd "$dir" && go test -count=1 -v -run "^($(echo "$names" | paste -sd '|' -))\$" .) 2>&1 | tee "$log" || failed=1
  if grep -qE '^ *--- SKIP:' "$log"; then
    echo "live-db-tests: a test in $dir was skipped" >&2
    failed=1
  fi
  for name in $names; do
    grep -qE "^--- PASS: $name " "$log" || {
      echo "live-db-tests: $dir $name did not pass" >&2
      failed=1
    }
  done
done

exit "$failed"
