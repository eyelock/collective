#!/usr/bin/env bash
# 25 — Demand-signal retention (Phase 3 #7 — ADR-0035).
#
# The logger hard-deletes demand_signals older than the retention window
# (DEMAND_RETENTION_DAYS, default 90) on a slow sweep. In dev + CI the logger
# runs with DEMAND_RETENTION_SWEEP_SECONDS=5 so this is exercisable; if the aged
# row survives, check the logger was launched with that env.
#
# Seeds rows directly (occurred_at in the past vs now), waits one sweep cycle,
# asserts the aged one is gone and the fresh one survives.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 25 — Demand-signal retention  ========================="

C0="0c000000-0000-0000-0000-000000000000"   # default collective
SAM_ID="00000000-0000-0000-0000-000000000003"
AGED="retention-aged-marker"
FRESH="retention-fresh-marker"

# Clean any markers from a prior run.
psql_exec -c "DELETE FROM demand_signals WHERE query_text IN ('$AGED','$FRESH');" >/dev/null

step "T25.1" "Seed one aged (100d) and one fresh demand signal (fresh asserted; aged is sweep-bait)"
psql_exec -c "
  INSERT INTO demand_signals (collective_id, outbox_id, caller_partner, query_text, signal_type, occurred_at)
  VALUES
    ('$C0', gen_random_uuid(), '$SAM_ID', '$AGED',  'discover-empty', now() - interval '100 days'),
    ('$C0', gen_random_uuid(), '$SAM_ID', '$FRESH', 'discover-empty', now());" >/dev/null
# Assert only the FRESH row: the aged one is intentionally sweep-bait, and the
# CI sweep (every 5s) can legally hard-delete it between INSERT and this count —
# T25.2 owns the aged-deletion claim. Counting both was a designed-in race.
SEEDED=$(psql_count "demand_signals WHERE query_text = '$FRESH'")
assert_eq "1" "$SEEDED"

step "T25.2" "After a retention sweep, the aged signal is hard-deleted"
sleep 8  # one sweep cycle (dev/CI: DEMAND_RETENTION_SWEEP_SECONDS=5)
AGED_LEFT=$(psql_count "demand_signals WHERE query_text = '$AGED'")
assert_eq "0" "$AGED_LEFT"

step "T25.3" "  …the fresh signal (within the window) survives"
FRESH_LEFT=$(psql_count "demand_signals WHERE query_text = '$FRESH'")
assert_eq "1" "$FRESH_LEFT"

# Cleanup so re-runs + later scripts start clean.
psql_exec -c "DELETE FROM demand_signals WHERE query_text IN ('$AGED','$FRESH');" >/dev/null

print_summary
