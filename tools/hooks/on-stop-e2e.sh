#!/usr/bin/env bash
# on-stop-e2e — strict-profile session-end check.
# Runs the full E2E suite. Non-blocking (the session is already over) — the
# point is to make sure the agent doesn't leave the codebase in a broken
# state without knowing about it. The next session reads tests/e2e/last-run.json.
set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
cd "$ROOT"

echo "=== Strict profile: running E2E suite on session end ==="
make test-e2e 2>&1 | tail -5
