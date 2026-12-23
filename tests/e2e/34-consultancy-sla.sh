#!/usr/bin/env bash
# 34 — Consultancy SLA enforcement (Phase 3 #2 follow-up, ADR-0052).
#
# Builds on 30-consultancy-level.sh. A provider proposes WITH an enforced
# per-turn response window; once accepted, the party who owes the next turn must
# respond within the window or the notifier's sweep records a breach + notifies
# BOTH parties. Verifies: provider owes the first turn, breach detection,
# correct owing/waiting parties + notifications, idempotency (one breach per
# overdue period), recover-then-rebreach (clock flips on a turn), the detail
# endpoint's breaches array, and that resolving stops the clock.
#
# Requires the notifier running with a short EXPIRY_TICK_INTERVAL (CI sets 2s).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 34 — Consultancy SLA enforcement ====================="

SAM_ID="00000000-0000-0000-0000-000000000003"   # client
KAI_ID="00000000-0000-0000-0000-000000000001"   # provider (owns the joke agent)

SAM_TOKEN=$(acquire_token sam)
KAI_TOKEN=$(acquire_token kai)

# ADR-0095: the fixed-UUID joke row is a collective TEMPLATE now — owner
# semantics (override, inbox routing, approval, withdrawal) live on KAI'S
# OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/acls" > /dev/null

# Predicates over the live DB (the breach log + notifications are in Postgres).
breach_count() { psql_count "consultancy_sla_breaches WHERE engagement_id='$1'"; }
breach_reached() { [ "$(breach_count "$1")" -ge "$2" ] && echo true || echo false; }
latest_owing() { psql_exec -c "SELECT owing_partner FROM consultancy_sla_breaches WHERE engagement_id='$1' ORDER BY detected_at DESC LIMIT 1;" | tr -d ' '; }
breach_notif_count() { # recipient, type, engagement — scoped via subject_id = breach id
  psql_count "notifications WHERE recipient_kind='partner' AND recipient_id='$1' AND notification_type='$2' AND subject_id IN (SELECT id FROM consultancy_sla_breaches WHERE engagement_id='$3')"; }
notif_reached() { [ "$(breach_notif_count "$1" "$2" "$3")" -ge 1 ] && echo true || echo false; }

step "T34.1" "Kai proposes consultancy to Sam WITH an enforced 4s response window"
PROPOSE=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"client_partner\":\"$SAM_ID\",\"topic\":\"T32 SLA\",\"scope\":\"fast-turnaround advisory\",\"sla_response_window\":\"4s\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$PROPOSE" "['status']")"
EID=$(jpath "$PROPOSE" "['engagement_id']")

step "T34.2" "  …the engagement stores a non-null sla_response_window"
sleep 1
WINDOW_SET=$(psql_count "consultancy_engagements WHERE id='$EID' AND sla_response_window IS NOT NULL")
assert_eq "1" "$WINDOW_SET"

step "T34.3" "Sam accepts — the provider (Kai) now owes the first turn, clock from acceptance"
ACCEPT=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/consultancies/$EID/accept")
assert_eq "accepted" "$(jpath "$ACCEPT" "['new_status']")"

step "T34.4" "After the window lapses, the notifier records an SLA breach"
GOT=$(poll_until 30 "true" breach_reached "$EID" 1)
assert_eq "true" "$GOT"

step "T34.5" "  …the first breach: Kai is the owing party (he owed the first turn)"
assert_eq "$KAI_ID" "$(latest_owing "$EID")"

step "T34.6" "Sam (waiting) is notified consultancy_sla_breached"
HAS=$(poll_until 10 "true" notif_reached "$SAM_ID" "consultancy_sla_breached" "$EID")
assert_eq "true" "$HAS"

step "T34.7" "Kai (owing) is notified consultancy_sla_overdue"
[ "$(breach_notif_count "$KAI_ID" "consultancy_sla_overdue" "$EID")" -ge 1 ] && pass || fail "no overdue nudge to Kai"

step "T34.8" "Idempotent — one breach per overdue period (no new rows while inactive)"
C1=$(breach_count "$EID")
sleep 6  # several sweep ticks with last_activity_at unchanged
C2=$(breach_count "$EID")
assert_eq "$C1" "$C2"

step "T34.9" "Kai replies (recovers) — the clock flips to Sam, who then breaches"
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"engagement_id\":\"$EID\",\"text\":\"my first piece of advice\"}}" \
  "$GATEWAY_URL/v1/interactions" > /dev/null
NEXT=$((C1 + 1))
GOT=$(poll_until 30 "true" breach_reached "$EID" "$NEXT")
assert_eq "true" "$GOT"

step "T34.10" "  …the newest breach now has Sam as the owing party"
assert_eq "$SAM_ID" "$(latest_owing "$EID")"

step "T34.11" "GET /v1/consultancies/{id} surfaces the breach history"
DETAIL=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/consultancies/$EID")
NB=$(jpython "$DETAIL" "len(d['breaches'])")
[ "$NB" -ge 2 ] && pass || fail "expected >=2 breaches in detail, got $NB"

step "T34.12" "Resolving stops the clock — no further breaches"
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/consultancies/$EID/resolve" > /dev/null
C3=$(breach_count "$EID")
sleep 6
C4=$(breach_count "$EID")
assert_eq "$C3" "$C4"

# Cleanup — leave seed state intact for other tutorials.
psql_exec -c "DELETE FROM notifications WHERE subject_id IN (SELECT id FROM consultancy_sla_breaches WHERE engagement_id='$EID');" >/dev/null
psql_exec -c "DELETE FROM consultancy_sla_breaches WHERE engagement_id='$EID';" >/dev/null
psql_exec -c "DELETE FROM consultancy_turns WHERE engagement_id='$EID';" >/dev/null
psql_exec -c "DELETE FROM consultancy_engagements WHERE id='$EID';" >/dev/null

print_summary
