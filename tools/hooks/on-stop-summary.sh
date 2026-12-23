#!/usr/bin/env bash
# on-stop-summary — runs at the end of every agent session.
# Quick health glance: git status, branch, recent commits, sensor highlights.
set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
cd "$ROOT"

echo "=== Session summary ==="
echo "Branch:  $(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo '(no git)')"
echo "Status:  $(git status --short 2>/dev/null | wc -l | tr -d ' ') uncommitted change(s)"
echo "Recent:  $(git log --oneline -3 2>/dev/null | sed 's/^/         /')"

if [ -f tests/e2e/last-run.json ]; then
  echo "E2E:     $(python3 -c "import json; d=json.load(open('tests/e2e/last-run.json')); print(f\"{d['totals']['pass']}/{d['totals']['pass']+d['totals']['fail']} passing (last run)\")" 2>/dev/null || echo 'unknown')"
fi
