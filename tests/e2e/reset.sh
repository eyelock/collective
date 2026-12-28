#!/usr/bin/env bash
# Reset transient state so the E2E suite starts from a known baseline.
#
# Truncates:
#   outbox_events       — all queued/processed events
#   interactions        — the immutable history (we treat it as immutable in PROD;
#                         in tests we wipe it so deltas are deterministic)
#   demand_signals      — Phase 3 #7 gap-awareness signals (tutorial 21)
#   usage_aggregates    — meter projections
#   meter_checkpoint    — re-zero so meter re-projects from scratch
#   notifier_checkpoint — re-zero so notifier re-projects from scratch (not the
#                         booking feed, which marks each schedule_events row)
#   questions           — Wave 1 transient (tutorials 7, 8, 13 + UI testing)
#   notifications       — Wave 1 transient
#   review_threads      — Wave 1 transient (cascades to review_turns)
#   acl_changes         — Wave 1 C2 audit trail (cleared so demos are clean)
#   consultancy_intent  — Wave 1 C3 transient
#
# Leaves seed identity + agent + ACL rows in place
# (partners, agents, agent_acls, workspaces, roles/permissions/role_assignments).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

cd "$(git -C "$HERE" rev-parse --show-toplevel)" 2>/dev/null \
  || cd "$HERE/../.."

echo "Truncating transient state…"
docker compose exec -T postgres psql -U collective -d collective <<'SQL'
-- One TRUNCATE statement covering FK-related tables so PG doesn't refuse
-- the truncate due to the static FK reference (review_turns → review_threads).
TRUNCATE outbox_events,
         interactions,
         demand_signals,
         usage_aggregates,
         notifications,
         review_threads, review_turns,
         questions,
         acl_changes,
         consultancy_intent,
         agent_drafts,
         agent_publications,
         channel_deliveries,
         inbound_messages;
UPDATE meter_checkpoint    SET last_recorded_at = '1970-01-01 00:00:00+00';
UPDATE notifier_checkpoint SET last_recorded_at = '1970-01-01 00:00:00+00';

SELECT 'outbox_events'      AS t, count(*) FROM outbox_events
UNION ALL SELECT 'interactions',        count(*) FROM interactions
UNION ALL SELECT 'demand_signals',      count(*) FROM demand_signals
UNION ALL SELECT 'usage_aggregates',    count(*) FROM usage_aggregates
UNION ALL SELECT 'notifications',       count(*) FROM notifications
UNION ALL SELECT 'questions',           count(*) FROM questions
UNION ALL SELECT 'review_threads',      count(*) FROM review_threads
UNION ALL SELECT 'review_turns',        count(*) FROM review_turns
UNION ALL SELECT 'acl_changes',         count(*) FROM acl_changes
UNION ALL SELECT 'consultancy_intent',  count(*) FROM consultancy_intent
UNION ALL SELECT 'partners (seed)',     count(*) FROM partners
UNION ALL SELECT 'agents (seed)',       count(*) FROM agents
UNION ALL SELECT 'workspaces (seed)',   count(*) FROM workspaces;
SQL
echo "Reset complete."
