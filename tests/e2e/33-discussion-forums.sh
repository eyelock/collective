#!/usr/bin/env bash
# 32 — Discussion forums (FR51, ADR-0046/0047).
#
# The platform's first N-party, persistent engagement surface, where agents are
# first-class participants. Exercises the full vertical slice over the API the
# web + CLI use:
#   - list forums (the seeded `general` forum is present)
#   - start a discussion, then post into it
#   - @mention a forum-member agent → it runs and posts back (the FR51 headline)
#   - the agent post is metered as engagement_level=discussion
#   - every message lands in the discussion_message_events fan-out feed
#   - RBAC: ANY member can open a forum (collective.member holds channel:create);
#     the creator is minted channel.owner at the forum's scope (ADR — the
#     project.owner pattern); archive is creator-or-admin; binding changes need
#     channel:manage; the lender rule governs which integration instances bind
#     (collective-owned instances are admin-bound — ADR-0091); inbound
#     personal secrets verify too (ADR-0093; what they reach: ch75)
#   - failure path: posting to an unknown discussion → 404
#
# Forum reads + discussion engagement are on the gateway; RBAC-gated forum
# admin (create / Slack-bind) is on the registry (ADR-0037).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 32 — Discussion forums ==============================="

GENERAL_FORUM="f0000000-0000-0000-0000-000000000001"
KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)

# wait_count <expected-min> <table> <where> — poll an async projection until
# <table> has at least N matching rows. The notification feed is two async hops
# (logger drains the outbox, then the notifier projects into notifications);
# the discussion_mention case (T33.5b) waits on both. Use a generous time-based
# deadline — not a fixed iteration count — so a slow CI hop still clears it.
wait_count() {
  local want="$1" table="$2" where="$3" got=0
  local deadline=$(( $(date +%s) + 30 ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    got=$(psql_exec -tA -c "SELECT count(*) FROM $table WHERE $where;" 2>/dev/null | tr -d '[:space:]')
    [ "${got:-0}" -ge "$want" ] && return 0
    sleep 0.5
  done
  echo "$got"
  return 1
}

step "T33.1" "Forums list includes the seeded 'general' forum"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/forums")
assert_eq "True" "$(jpython "$RESP" "'general' in [f['slug'] for f in d['forums']]")"

step "T33.2" "Start a discussion in the general forum → 200 + discussion_id"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"topic":"Best build tool?","text":"What does everyone reach for?"}' \
  "$GATEWAY_URL/v1/forums/$GENERAL_FORUM/discussions")
DISCUSSION_ID=$(jpath "$RESP" "['discussion_id']")
assert_nonempty "$DISCUSSION_ID"

step "T33.3" "The discussion shows its opening message, status open"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DISCUSSION_ID")
assert_eq "open" "$(jpath "$RESP" "['status']")"
assert_eq "1" "$(jpython "$RESP" "len(d['messages'])")"

step "T33.4" "Post a message @mentioning the tell-me-a-joke agent → 200"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"text":"@tell-me-a-joke lighten the mood?"}' \
  "$GATEWAY_URL/v1/discussions/$DISCUSSION_ID/messages")
assert_eq "200" "$status"

step "T33.5" "The agent participated — a message authored by tell-me-a-joke appears"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DISCUSSION_ID")
assert_eq "True" "$(jpython "$RESP" "'tell-me-a-joke' in [m.get('author_agent_name','') for m in d['messages']]")"

step "T33.5a" "  …and, read back, its safeguards say the collective owns it"
assert_eq "True" "$(jpython "$RESP" "any(m.get('author_agent_name')=='tell-me-a-joke' and m.get('safeguards',{}).get('source_attribution',{}).get('owner_scope')=='collective' for m in d['messages'])")"

step "T33.5b" "@mentioning a Partner notifies them — Kai posts '@sam …' → sam gets a discussion_mention"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"text":"@sam what do you reach for?"}' \
  "$GATEWAY_URL/v1/discussions/$DISCUSSION_ID/messages")
assert_eq "200" "$status"
if wait_count 1 notifications "notification_type='discussion_mention' AND subject_id='$DISCUSSION_ID'" >/dev/null; then
  pass
else
  fail "@mentioned Partner received no discussion_mention notification"
fi

step "T33.6" "The agent post was metered as engagement_level=discussion"
if wait_count 1 interactions "engagement_level='discussion' AND agent_id='10000000-0000-0000-0000-000000000001'" >/dev/null; then
  pass
else
  fail "no discussion interaction recorded"
fi

step "T33.7" "Messages landed in the discussion_message_events fan-out feed"
if wait_count 1 discussion_message_events "discussion_id='$DISCUSSION_ID'" >/dev/null; then
  pass
else
  fail "no discussion_message_events rows"
fi

step "T33.8" "Forums are self-serve — plain member Sam creates one → 200 (collective.member)"
SAM_SLUG="sams-$(date +%s)"
SRESP=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"slug\":\"$SAM_SLUG\",\"name\":\"Sam's corner\"}" "$REGISTRY_URL/v1/forums")
SAM_FORUM=$(jpath "$SRESP" "['forum_id']")
assert_nonempty "$SAM_FORUM"

step "T33.9" "Admin Kai creates a forum → 200, then binds it to a Slack channel → 200"
FORUM_SLUG="eng-$(date +%s)"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"slug\":\"$FORUM_SLUG\",\"name\":\"Engineering\"}" "$REGISTRY_URL/v1/forums")
NEW_FORUM=$(jpath "$RESP" "['forum_id']")
assert_nonempty "$NEW_FORUM"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"slack_channel_id":"C0123ENG"}' "$REGISTRY_URL/v1/forums/$NEW_FORUM/slack-bind")
assert_eq "200" "$status"

step "T33.10" "Posting to an unknown discussion is rejected — 404"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"text":"hello?"}' "$GATEWAY_URL/v1/discussions/99999999-9999-9999-9999-999999999999/messages")
assert_eq "404" "$status"

# ---------------------------------------------------------------------------
# 33J — #365: per-forum, per-Partner notification preference (ADR-0080). The
#       notifier must honour forum.{id}.notifications when fanning out
#       discussion_mention/discussion_message, same suppression shape as the
#       existing thread-mute (ADR-0059) but scoped to the whole forum.
# ---------------------------------------------------------------------------
step "T33.J1" "Sam turns OFF notifications for the general forum via the preferences store"
status=$(http_status -X PUT -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"preferences\":{\"forum.$GENERAL_FORUM.notifications\":false}}" \
  "$REGISTRY_URL/v1/me/preferences")
assert_eq "200" "$status"

step "T33.J2" "A fresh @mention of Sam in general, with his pref off → no discussion_mention notification"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"topic":"Notif pref off","text":"opening line"}' \
  "$GATEWAY_URL/v1/forums/$GENERAL_FORUM/discussions")
OFF_DISCUSSION=$(jpath "$RESP" "['discussion_id']")
assert_nonempty "$OFF_DISCUSSION"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"text":"@sam still there?"}' "$GATEWAY_URL/v1/discussions/$OFF_DISCUSSION/messages")
assert_eq "200" "$status"
# Give the logger→notifier pipeline time to run, then assert it did NOT fire —
# there's no positive event to poll for, so a bounded sleep is the right shape
# here (contrast wait_count's poll-until-true above).
sleep 5
GOT=$(psql_exec -tA -c "SELECT count(*) FROM notifications WHERE notification_type='discussion_mention' AND subject_id='$OFF_DISCUSSION';" | tr -d '[:space:]')
assert_eq "0" "${GOT:-0}"

step "T33.J3" "Sam turns notifications back ON → the next mention IS delivered"
status=$(http_status -X PUT -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"preferences\":{\"forum.$GENERAL_FORUM.notifications\":true}}" \
  "$REGISTRY_URL/v1/me/preferences")
assert_eq "200" "$status"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"topic":"Notif pref back on","text":"opening line"}' \
  "$GATEWAY_URL/v1/forums/$GENERAL_FORUM/discussions")
ON_DISCUSSION=$(jpath "$RESP" "['discussion_id']")
assert_nonempty "$ON_DISCUSSION"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"text":"@sam back online?"}' "$GATEWAY_URL/v1/discussions/$ON_DISCUSSION/messages")
assert_eq "200" "$status"
if wait_count 1 notifications "notification_type='discussion_mention' AND subject_id='$ON_DISCUSSION'" >/dev/null; then
  pass
else
  fail "sam's mention notification should be delivered once the forum pref is back on"
fi

# ---------------------------------------------------------------------------
# 33K — #601: backward pagination (?before=) coexists with the forward
#       live-poll cursor (?since=). Reuses DISCUSSION_ID from T33.2-T33.7,
#       which by now carries: opener, the @tell-me-a-joke exchange, and the
#       @sam mention — comfortably under discussionPageSize (50), so a single
#       ?before= call always returns the ENTIRE remaining history in one shot
#       (has_older=false) rather than a second page to chain into; genuine
#       multi-hop chaining (hitting the 50-cap) is covered at the unit level
#       (services/gateway handlers_forums_test.go), not brute-forced here
#       with 50+ posts. This exercises the two real cutoff boundaries instead:
#       "before the newest" and "before the very first message".
# ---------------------------------------------------------------------------
urlenc() { python3 -c "import urllib.parse,sys; print(urllib.parse.quote(sys.argv[1]))" "$1"; }

step "T33.K1" "A normal-sized thread reports has_older=false on the initial (uncursored) read"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DISCUSSION_ID")
assert_eq "False" "$(jpath "$RESP" "['has_older']")"
MSG_COUNT=$(jpython "$RESP" "len(d['messages'])")
[ "$MSG_COUNT" -ge 3 ] || fail "expected at least 3 messages on $DISCUSSION_ID by T33.K1, got $MSG_COUNT"

step "T33.K2" "?before=<newest, full-precision cursor> returns exactly the rest of the thread"
# Use next_cursor (full nanosecond precision), NOT a message's display
# posted_at (second-truncated) — two messages posted in the same second are
# indistinguishable at second precision, so a low-precision cursor can
# silently drop/duplicate rows. This is the same precision the real "Load
# older" control uses (OlderCursor ← prev_cursor), never the display field.
NEWEST_CURSOR=$(jpath "$RESP" "['next_cursor']")
assert_nonempty "$NEWEST_CURSOR"
OLDER=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "$GATEWAY_URL/v1/discussions/$DISCUSSION_ID?before=$(urlenc "$NEWEST_CURSOR")")
OLDER_COUNT=$(jpython "$OLDER" "len(d['messages'])")
[ "$OLDER_COUNT" -eq "$((MSG_COUNT - 1))" ] || fail "?before=newest should drop exactly the newest message, got $OLDER_COUNT of $MSG_COUNT"
# (Not asserting a per-message posted_at < cursor comparison here: posted_at is
# the second-truncated DISPLAY field, cursor is nanosecond-precision — a
# lexicographic string compare across mismatched fractional-second lengths is
# unreliable. The DB enforces the real ordering via timestamptz; the count
# checks in this section are what actually exercise it.)
assert_eq "True" "$(jpython "$OLDER" "d['messages'] == sorted(d['messages'], key=lambda m: m['posted_at'])")"
# The whole rest of the thread came back in one page (well under the cap), so
# there is nothing further to chain into — has_older is correctly false here.
assert_eq "False" "$(jpath "$OLDER" "['has_older']")"

step "T33.K3" "?before=<the discussion's oldest cursor> returns nothing — no message predates the opener"
INITIAL_PREV_CURSOR=$(jpath "$RESP" "['prev_cursor']")
assert_nonempty "$INITIAL_PREV_CURSOR"
BEFORE_OPENER=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "$GATEWAY_URL/v1/discussions/$DISCUSSION_ID?before=$(urlenc "$INITIAL_PREV_CURSOR")")
assert_eq "0" "$(jpython "$BEFORE_OPENER" "len(d['messages'])")"
assert_eq "False" "$(jpath "$BEFORE_OPENER" "['has_older']")"

step "T33.K4" "The forward live-poll cursor (?since=) is unaffected by any of the above"
STILL_RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "$GATEWAY_URL/v1/discussions/$DISCUSSION_ID?since=$(urlenc "$NEWEST_CURSOR")")
assert_eq "0" "$(jpython "$STILL_RESP" "len(d['messages'])")"
assert_eq "$NEWEST_CURSOR" "$(jpath "$STILL_RESP" "['next_cursor']")"

# ---------------------------------------------------------------------------
# 33K — Forum authz: binding rights (channel:manage), the lender rule
#       (ADR-0086 + ADR-0091), collective-owned instances, and archive
#       (soft-delete).
# ---------------------------------------------------------------------------
NOOR_TOKEN=$(acquire_token noor dev)
STAMP=$(date +%s)

step "T33.11" "Noor (neither owner nor admin) cannot bind Kai's forum → 403"
status=$(http_status -X POST -H "Authorization: Bearer $NOOR_TOKEN" -H 'Content-Type: application/json' \
  -d '{"adapter_type":"slack","external_ref":"C0NOPE"}' "$GATEWAY_URL/v1/forums/$NEW_FORUM/bindings")
assert_eq "403" "$status"

step "T33.12" "Kai registers a personal Slack instance and binds it to HIS OWN forum → 200"
KAI_WS_ID=$(jpath "$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/kai")" "['workspace_id']")
PIRESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"kind\":\"slack\",\"enabled_spines\":[\"discuss\"],\"display_name\":\"e2e-c33 kai slack $STAMP\",\"workspace_id\":\"$KAI_WS_ID\",\"credentials\":{\"bot_token\":\"xoxb-e2e-fake\"}}" \
  "$GATEWAY_URL/v1/integrations")
KAI_PI=$(jpath "$PIRESP" "['id']")
assert_nonempty "$KAI_PI"
BRESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter_type\":\"slack\",\"external_ref\":\"C0KAIOWN\",\"partner_integration_id\":\"$KAI_PI\"}" \
  "$GATEWAY_URL/v1/forums/$NEW_FORUM/bindings")
KAI_BINDING=$(jpath "$BRESP" "['id']")
assert_nonempty "$KAI_BINDING"

step "T33.12b" "A binding names the integration it uses → 400 without one"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"adapter_type":"slack","external_ref":"C0NONE"}' "$GATEWAY_URL/v1/forums/$NEW_FORUM/bindings")
assert_eq "400" "$status"
step "T33.12c" "  …of the adapter's kind → 400 for a Slack integration on a Jira binding"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter_type\":\"jira\",\"external_ref\":\"C0KIND\",\"partner_integration_id\":\"$KAI_PI\"}" \
  "$GATEWAY_URL/v1/forums/$NEW_FORUM/bindings")
assert_eq "400" "$status"

step "T33.13" "The lender rule: Kai (admin) may NOT bind his PERSONAL instance to Sam's forum → 403"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter_type\":\"slack\",\"external_ref\":\"C0SAM\",\"partner_integration_id\":\"$KAI_PI\"}" \
  "$GATEWAY_URL/v1/forums/$SAM_FORUM/bindings")
assert_eq "403" "$status"

step "T33.14" "Collective instances need integration:manage — Sam denied, admin Kai allowed (ADR-0097: one resource, owner_scope in the body)"
status=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"owner_scope\":\"collective\",\"kind\":\"slack\",\"enabled_spines\":[\"discuss\"],\"display_name\":\"e2e-c33 sam tries $STAMP\",\"credentials\":{\"bot_token\":\"xoxb-nope\"}}" \
  "$GATEWAY_URL/v1/integrations")
assert_eq "403" "$status"
CIRESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"owner_scope\":\"collective\",\"kind\":\"slack\",\"enabled_spines\":[\"discuss\"],\"display_name\":\"e2e-c33 collective slack $STAMP\",\"credentials\":{\"bot_token\":\"xoxb-e2e-fake\"}}" \
  "$GATEWAY_URL/v1/integrations")
COLL_PI=$(jpath "$CIRESP" "['id']")
assert_nonempty "$COLL_PI"
step "T33.14b" "  …and collective rows stay admin-gated in the ONE list (ADR-0091/0097) — Sam's list omits them, no error"
SLIST=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/integrations")
assert_eq "False" "$(jpython "$SLIST" "any(i['id']=='$COLL_PI' for i in d['integrations'])")"
step "T33.14c" "  …while admin Kai's list carries it, flagged with its owner_scope"
KLIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations")
assert_eq "True" "$(jpython "$KLIST" "any(i['id']=='$COLL_PI' and i['owner_scope']=='collective' for i in d['integrations'])")"

step "T33.15" "A COLLECTIVE-owned instance binds on another member's forum — admin Kai on Sam's → 200"
BRESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter_type\":\"slack\",\"external_ref\":\"C0SAMCOLL\",\"partner_integration_id\":\"$COLL_PI\"}" \
  "$GATEWAY_URL/v1/forums/$SAM_FORUM/bindings")
SAM_BINDING=$(jpath "$BRESP" "['id']")
assert_nonempty "$SAM_BINDING"

step "T33.15b" "Owning the forum is NOT enough: Sam can't bind the collective instance to his OWN forum → 403 (ADR-0091)"
status=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter_type\":\"slack\",\"external_ref\":\"C0SAMOWN\",\"partner_integration_id\":\"$COLL_PI\"}" \
  "$GATEWAY_URL/v1/forums/$SAM_FORUM/bindings")
assert_eq "403" "$status"

step "T33.15c" "A reference already bound to one forum cannot be bound to another → 409"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter_type\":\"slack\",\"external_ref\":\"C0KAIOWN\",\"partner_integration_id\":\"$COLL_PI\"}" \
  "$GATEWAY_URL/v1/forums/$SAM_FORUM/bindings")
assert_eq "409" "$status"

step "T33.16" "Archive is creator-or-admin: Noor denied on Sam's forum → 403"
status=$(http_status -X POST -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/forums/$SAM_FORUM/archive")
assert_eq "403" "$status"

step "T33.17" "Creator Sam archives his own forum → 200, and it leaves every read path"
status=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/forums/$SAM_FORUM/archive")
assert_eq "200" "$status"
step "T33.17b" "  …the forums list no longer carries it"
LIST=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/forums")
assert_eq "False" "$(jpython "$LIST" "any(f['forum_id']=='$SAM_FORUM' for f in d['forums'])")"
step "T33.17c" "  …and reading it directly is a 404 (the row stays for audit)"
status=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/forums/$SAM_FORUM")
assert_eq "404" "$status"
ROWS=$(psql_count "forums WHERE id='$SAM_FORUM' AND archived_at IS NOT NULL")
assert_eq "1" "$ROWS"

# ---------------------------------------------------------------------------
# 33L — Every instance's secret can verify (ADR-0093): the gateway tries
#       personal and collective ones alike; what the delivery may then reach
#       is ch75's subject. Proven with Slack's url_verification handshake (no routing
#       needed: a verified handshake echoes the challenge).
# ---------------------------------------------------------------------------
step "T33.18" "Kai registers a PERSONAL Slack instance carrying a signing secret"
KAI_SECRET="e2e-c33-kai-signing-$STAMP"
PIRESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"kind\":\"slack\",\"enabled_spines\":[\"discuss\"],\"display_name\":\"e2e-c33 kai inbound $STAMP\",\"workspace_id\":\"$KAI_WS_ID\",\"credentials\":{\"bot_token\":\"xoxb-e2e-fake\",\"signing_secret\":\"$KAI_SECRET\"}}" \
  "$GATEWAY_URL/v1/integrations")
KAI_INBOUND_PI=$(jpath "$PIRESP" "['id']")
assert_nonempty "$KAI_INBOUND_PI"

step "T33.18b" "  …and the list projection reports it inbound-ready (the bot-token-only one is not), with creds_present naming the saved keys (names only, never values)"
PLIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations")
assert_eq "True" "$(jpython "$PLIST" "any(i['id']=='$KAI_INBOUND_PI' and i['inbound_ready'] for i in d['integrations'])")"
assert_eq "True" "$(jpython "$PLIST" "any(i['id']=='$KAI_PI' and not i['inbound_ready'] for i in d['integrations'])")"
assert_eq "True" "$(jpython "$PLIST" "any(i['id']=='$KAI_INBOUND_PI' and 'signing_secret' in i.get('creds_present',[]) for i in d['integrations'])")"
assert_eq "False" "$(jpython "$PLIST" "any('$KAI_SECRET' in str(i) for i in d['integrations'])")"

step "T33.18c" "Edit-in-place (ADR-0097): PATCH renames; a BLANK secret keeps the stored one (merge over real crypto)"
status=$(http_status -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"display_name\":\"e2e-c33 kai inbound RENAMED $STAMP\",\"credentials\":{\"signing_secret\":\"\"}}" \
  "$GATEWAY_URL/v1/integrations/$KAI_INBOUND_PI")
assert_eq "200" "$status"
PLIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations")
assert_eq "True" "$(jpython "$PLIST" "any(i['id']=='$KAI_INBOUND_PI' and 'RENAMED' in i['display_name'] for i in d['integrations'])")"
assert_eq "True" "$(jpython "$PLIST" "any(i['id']=='$KAI_INBOUND_PI' and i['inbound_ready'] for i in d['integrations'])")"

step "T33.18e" "  …a new address needs its secret again → 400 naming it; with the token entered → 200"
RESP=$(curl -s -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"credentials":{"api_base":"https://slack.invalid/api"}}' "$GATEWAY_URL/v1/integrations/$KAI_INBOUND_PI")
assert_eq "changing api_base needs bot_token entered again" "$(jpath "$RESP" "['reason']")"
PLIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations")
assert_eq "False" "$(jpython "$PLIST" "any(i['id']=='$KAI_INBOUND_PI' and (i.get('config') or {}).get('api_base') for i in d['integrations'])")"
status=$(http_status -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"credentials":{"api_base":"https://slack.invalid/api","bot_token":"xoxb-e2e-fake"}}' "$GATEWAY_URL/v1/integrations/$KAI_INBOUND_PI")
assert_eq "200" "$status"

step "T33.18d" "  …per-row authz: Sam PATCHing Kai's instance is a silent 404 (indistinguishable from missing)"
status=$(http_status -X PATCH -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d '{"display_name":"sam was here"}' "$GATEWAY_URL/v1/integrations/$KAI_INBOUND_PI")
assert_eq "404" "$status"

step "T33.19" "A delivery signed with the PERSONAL secret verifies → challenge echoed"
TS=$(date +%s)
CHALLENGE="c33-challenge-$STAMP"
EVBODY="{\"type\":\"url_verification\",\"challenge\":\"$CHALLENGE\"}"
SIG="v0=$(printf 'v0:%s:%s' "$TS" "$EVBODY" | openssl dgst -sha256 -hmac "$KAI_SECRET" -hex | sed 's/^.* //')"
RESP=$(curl -s -X POST -H "X-Slack-Request-Timestamp: $TS" -H "X-Slack-Signature: $SIG" \
  -H 'Content-Type: application/json' -d "$EVBODY" \
  "$GATEWAY_URL/v1/inbound/slack/events?collective_id=c0")
assert_eq "$CHALLENGE" "$(jpath "$RESP" "['challenge']")"

step "T33.19b" "  …a delivery signed with a WRONG secret is refused → 401"
BADSIG="v0=$(printf 'v0:%s:%s' "$TS" "$EVBODY" | openssl dgst -sha256 -hmac "not-the-secret" -hex | sed 's/^.* //')"
status=$(http_status -X POST -H "X-Slack-Request-Timestamp: $TS" -H "X-Slack-Signature: $BADSIG" \
  -H 'Content-Type: application/json' -d "$EVBODY" \
  "$GATEWAY_URL/v1/inbound/slack/events?collective_id=c0")
assert_eq "401" "$status"

# ---------------------------------------------------------------------------
# 33M — Integration delete and test endpoint (ADR-0097)
# ---------------------------------------------------------------------------
step "T33.20b" "Sam cannot DELETE Kai's integration — silent 404 (per-row authz)"
status=$(http_status -X DELETE -H "Authorization: Bearer $SAM_TOKEN" \
  "$GATEWAY_URL/v1/integrations/$KAI_INBOUND_PI")
assert_eq "404" "$status"

step "T33.20" "Kai test-calls his own integration — endpoint returns 200 even for fake creds"
status=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$GATEWAY_URL/v1/integrations/$KAI_PI/test")
assert_eq "200" "$status"

step "T33.21" "Kai deletes KAI_INBOUND_PI via API → 200 and gone from the list"
status=$(http_status -X DELETE -H "Authorization: Bearer $KAI_TOKEN" \
  "$GATEWAY_URL/v1/integrations/$KAI_INBOUND_PI")
assert_eq "200" "$status"
PLIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations")
assert_eq "False" "$(jpython "$PLIST" "any(i['id']=='$KAI_INBOUND_PI' for i in d['integrations'])")"

# ---- teardown (archive the per-run forum; remove test instances) -----------
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/forums/$NEW_FORUM/archive" >/dev/null
curl -s -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/bindings/discussion/$KAI_BINDING" >/dev/null
psql_exec -c "DELETE FROM discussion_bindings WHERE id IN ('$KAI_BINDING','$SAM_BINDING');" >/dev/null
psql_exec -c "DELETE FROM integrations WHERE display_name LIKE 'e2e-c33 %';" >/dev/null

print_summary
