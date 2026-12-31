#!/usr/bin/env bash
# 28 — Recognition & dashboards (Phase 3 #5 — FR52, FR73).
#
# Generates a known interaction profile for Kai's joke agent — one assistant
# call plus a review thread (the escalation tier) — then exercises both halves
# of the capability:
#   FR73  meter  GET /v1/analytics/agents  — per-agent volume, engagement mix,
#                                             and a non-zero escalation rate.
#   FR52  gw     GET /v1/me/recognition     — caller-scoped recognition signals,
#                                             read here through the Concierge
#                                             proxy the CLI uses.
# Plus the tenant-isolation boundary: both reads reject an unauthenticated call.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 28 — Recognition & dashboards  ======================="


SAM_TOKEN=$(acquire_token sam)
KAI_TOKEN=$(acquire_token kai)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

step "T28.0" "Sam and Kai acquire tokens"
if [ -n "$SAM_TOKEN" ] && [ -n "$KAI_TOKEN" ]; then pass; else fail "token fetch failed"; fi

# Restore baseline ACL so Sam can call the joke agent.
curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/acls" > /dev/null

# --- Generate a known interaction profile ----------------------------------
step "T28.1" "Sam makes an assistant-level call (the non-escalating tier)"
ASSIST=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"text\":\"tell me a joke\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$ASSIST" "['status']")"

step "T28.2" "Sam opens a review thread (the escalation tier)"
OPEN=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"T27 thread\",\"text\":\"opening turn\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$OPEN" "['status']")"
TID=$(jpath "$OPEN" "['thread_id']")

# Two async hops: gateway → logger (outbox drain) → meter (projection),
# each on a 500ms tick. Give them margin before reading the rollup.
sleep 4

# --- FR73: per-agent analytics ---------------------------------------------
step "T28.3" "GET /v1/analytics/agents returns the joke agent with its profile"
ANALYTICS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/analytics/agents")
FOUND=$(jpython "$ANALYTICS" "next((a for a in d['agents'] if a['agent_id']==\"$JOKE_ID\"), None) is not None")
assert_eq "True" "$FOUND"

step "T28.4" "  …both engagement tiers are recorded for the agent"
MIX=$(jpython "$ANALYTICS" "(lambda a: 'assistant' in a['by_engagement'] and 'review' in a['by_engagement'])(next(a for a in d['agents'] if a['agent_id']==\"$JOKE_ID\"))")
assert_eq "True" "$MIX"

step "T28.5" "  …the escalation rate is > 0 (a review escalated)"
ESC=$(jpython "$ANALYTICS" "next(a['escalation_rate'] for a in d['agents'] if a['agent_id']==\"$JOKE_ID\") > 0")
assert_eq "True" "$ESC"

step "T28.6" "  …escalation rate is a fraction in [0,1]"
INRANGE=$(jpython "$ANALYTICS" "(lambda r: 0 <= r <= 1)(next(a['escalation_rate'] for a in d['agents'] if a['agent_id']==\"$JOKE_ID\"))")
assert_eq "True" "$INRANGE"

# --- Who sees it (ADR-0040): Sam called the agent but does not own it -------
step "T28.6b" "  …Sam, not the owner, does not get Kai's agent in analytics"
ANALYTICS=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$METER_URL/v1/analytics/agents")
assert_eq "True" "$(jpython "$ANALYTICS" "all(a['agent_id']!=\"$JOKE_ID\" for a in d['agents'])")"

step "T28.6c" "  …in usage Sam gets only Sam's own calls to that agent"
USAGE=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$METER_URL/v1/usage?agent=$JOKE_ID")
assert_eq "True" "$(jpython "$USAGE" "len(d['results']) > 0 and all(r['caller_username']=='sam' for r in d['results'])")"

# --- FR52: recognition signals (via the Concierge proxy) -------------------
step "T28.7" "GET /v1/me/recognition (Kai) returns the four recognition signals"
RECOG=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$CONCIERGE_URL/v1/me/recognition")
HAS_KEYS=$(jpython "$RECOG" "all(k in d for k in ('onboarding_level','answered_questions','reviews_participated','reviews_resolved'))")
assert_eq "True" "$HAS_KEYS"

step "T28.8" "  …Kai is a review participant (target of Sam's thread)"
PART=$(jpython "$RECOG" "d['reviews_participated'] >= 1")
assert_eq "True" "$PART"

step "T28.9" "  …onboarding level is an integer milestone 0–3"
LVL=$(jpython "$RECOG" "isinstance(d['onboarding_level'], int) and 0 <= d['onboarding_level'] <= 3")
assert_eq "True" "$LVL"

# --- Failure path: the tenant-isolation boundary ---------------------------
step "T28.10" "Unauthenticated analytics read is rejected (meter, ADR-0031)"
STATUS=$(http_status "$METER_URL/v1/analytics/agents")
assert_eq "401" "$STATUS"

step "T28.11" "Unauthenticated recognition read is rejected (Concierge)"
STATUS=$(http_status "$CONCIERGE_URL/v1/me/recognition")
assert_eq "401" "$STATUS"

# Cleanup — leave seed state intact for other tutorials.
psql_exec -c "DELETE FROM review_turns WHERE thread_id='$TID';" >/dev/null
psql_exec -c "DELETE FROM review_threads WHERE id='$TID';" >/dev/null
psql_exec -c "DELETE FROM notifications WHERE subject_id='$TID';" >/dev/null

print_summary
