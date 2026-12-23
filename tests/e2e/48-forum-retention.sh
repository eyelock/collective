#!/usr/bin/env bash
# 48 — Archived-forum retention sweep (ADR-0090).
#
# Forum archive is a soft delete (the row keeps its audit trail); the logger's
# retention sweep is the real one: forums archived longer than
# FORUM_RETENTION_DAYS are hard-deleted with their discussions, messages,
# members, bindings, and notification-feed projections — and a task spawned
# from a doomed discussion dissolves to standalone (its source pair clears)
# rather than locking forever behind a party check no one can pass.
#
#   1. Seed an AGED archived forum (200d) with a discussion tree + no-FK
#      references, and a FRESH archived forum (now) as the survivor control
#   2. One sweep cycle later the aged tree is gone, the task is standalone
#   3. The fresh archived forum is untouched (window not reached)
#
# Race lesson from T25.1: assert only the FRESH side at seed time — the aged
# rows are sweep-bait the CI sweep (every 5s) may legally delete between
# INSERT and COUNT. The aged-deletion claims own their post-sleep steps.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 48 — Archived-forum retention (ADR-0090)  ============"

C0="0c000000-0000-0000-0000-000000000000"
KAI_ID="00000000-0000-0000-0000-000000000001"
NOOR_ID="00000000-0000-0000-0000-000000000002"

AGED_FORUM="48000000-0000-0000-0000-00000000a9ed"
AGED_DISC="48000000-0000-0000-0000-00000000d15c"
FRESH_FORUM="48000000-0000-0000-0000-00000000f7e5"
TASK_ID="48000000-0000-0000-0000-0000000007a5"

# Deterministic re-runs: clear anything a previous run left behind.
psql_exec -c "
  DELETE FROM tickets WHERE id='$TASK_ID';
  DELETE FROM notifications WHERE subject_id='$AGED_DISC';
  DELETE FROM discussion_message_events WHERE discussion_id='$AGED_DISC';
  DELETE FROM discussion_bindings WHERE scope_id IN ('$AGED_FORUM','$AGED_DISC','$FRESH_FORUM');
  DELETE FROM forums WHERE id IN ('$AGED_FORUM','$FRESH_FORUM');" >/dev/null 2>&1

step "T48.1" "Seed an aged (200d) archived forum tree + a fresh archived survivor"
psql_exec -c "
  INSERT INTO forums (id, collective_id, scope_type, scope_id, slug, name, created_by, archived_at, archived_by)
  VALUES
    ('$AGED_FORUM',  '$C0', 'collective', '$C0', 'e2e-aged-room',  'E2E Aged Room',  '$KAI_ID', now() - interval '200 days', '$KAI_ID'),
    ('$FRESH_FORUM', '$C0', 'collective', '$C0', 'e2e-fresh-room', 'E2E Fresh Room', '$KAI_ID', now(), '$KAI_ID');
  INSERT INTO discussions (id, collective_id, forum_id, topic, started_by)
  VALUES ('$AGED_DISC', '$C0', '$AGED_FORUM', 'E2E doomed discussion', '$KAI_ID');
  INSERT INTO discussion_messages (collective_id, discussion_id, author_partner, body, outbox_id)
  VALUES ('$C0', '$AGED_DISC', '$NOOR_ID', 'personal data that must not outlive the room', gen_random_uuid());
  INSERT INTO discussion_bindings (collective_id, scope_type, scope_id, adapter_type, external_ref)
  VALUES ('$C0', 'forum', '$AGED_FORUM', 'slack', 'C-E2E-AGED'),
         ('$C0', 'discussion', '$AGED_DISC', 'slack', 'C-E2E-AGED:1.1');
  INSERT INTO discussion_message_events (collective_id, outbox_id, discussion_id, message_id, preview, occurred_at)
  VALUES ('$C0', gen_random_uuid(), '$AGED_DISC', gen_random_uuid(), 'preview text', now() - interval '200 days');
  INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
  VALUES ('$C0', 'partner', '$KAI_ID', 'discussion_message', '$AGED_DISC', 'preview text');
  INSERT INTO tickets (id, collective_id, title, body, status, created_by, outbox_id, source_kind, source_id)
  VALUES ('$TASK_ID', '$C0', 'E2E survives the room', 'work outlives the forum', 'todo', '$NOOR_ID', gen_random_uuid(), 'discussion', '$AGED_DISC');" >/dev/null
# Assert only the survivor control here (the aged rows are sweep-bait).
FRESH_SEEDED=$(psql_count "forums WHERE id='$FRESH_FORUM'")
assert_eq "1" "$FRESH_SEEDED"

step "T48.2" "After a sweep cycle, the aged forum and its discussion tree are gone"
sleep 8 # one sweep cycle (dev/CI: FORUM_RETENTION_SWEEP_SECONDS=5)
LEFT=$(psql_count "forums WHERE id='$AGED_FORUM'")
DISC_LEFT=$(psql_count "discussions WHERE id='$AGED_DISC'")
MSG_LEFT=$(psql_count "discussion_messages WHERE discussion_id='$AGED_DISC'")
if [ "$LEFT" = "0" ] && [ "$DISC_LEFT" = "0" ] && [ "$MSG_LEFT" = "0" ]; then pass; else fail "aged tree remains (forum=$LEFT disc=$DISC_LEFT msg=$MSG_LEFT)"; fi

step "T48.3" "  …its no-FK references are swept too (bindings, feed, notifications)"
BIND_LEFT=$(psql_count "discussion_bindings WHERE scope_id IN ('$AGED_FORUM','$AGED_DISC')")
FEED_LEFT=$(psql_count "discussion_message_events WHERE discussion_id='$AGED_DISC'")
NOTIF_LEFT=$(psql_count "notifications WHERE subject_id='$AGED_DISC'")
if [ "$BIND_LEFT" = "0" ] && [ "$FEED_LEFT" = "0" ] && [ "$NOTIF_LEFT" = "0" ]; then pass; else fail "references remain (bind=$BIND_LEFT feed=$FEED_LEFT notif=$NOTIF_LEFT)"; fi

step "T48.4" "  …the discussion-sourced task survives, dissolved to standalone"
TASK_STATE=$(psql_exec -c "SELECT count(*) || ':' || COALESCE(source_kind,'none') FROM tickets WHERE id='$TASK_ID' GROUP BY source_kind;" | tr -d ' ')
assert_eq "1:none" "$TASK_STATE"

step "T48.5" "The freshly archived forum is untouched (inside the window)"
FRESH_LEFT=$(psql_count "forums WHERE id='$FRESH_FORUM'")
assert_eq "1" "$FRESH_LEFT"

# Cleanup — remove what the sweep deliberately left + the survivor.
psql_exec -c "
  DELETE FROM tickets WHERE id='$TASK_ID';
  DELETE FROM forums WHERE id='$FRESH_FORUM';" >/dev/null

print_summary
