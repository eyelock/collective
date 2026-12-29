#!/usr/bin/env bash
# 75 — What a verified inbound webhook may reach (ADR-0093, ADR-0135).
#
# A collective-owned integration reaches any binding of its adapter and maps any
# handle proven on it. A personal integration reaches only the bindings recorded
# against it, and maps only its owner's own handle; every other sender stays an
# external author, on every later read too.
#
# Deliveries are real signed webhooks. Tickets and task bindings are seeded in
# the database so each binding names exactly the integration under test.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 75 — Inbound webhook trust =========================="

SAM_TOKEN=$(acquire_token sam dev)
KAI_TOKEN=$(acquire_token kai dev)
STAMP="$(date +%s)$$"
C0=$(psql_exec -c "SELECT id FROM collectives WHERE slug='c0';" | xargs)
SAM_ID=$(psql_exec -c "SELECT id FROM partners WHERE username='sam';" | xargs)
assert_nonempty "$C0"

SAM_SECRET="e2e-c75-sam-$STAMP"
SAM_SLACK_SECRET="e2e-c75-sam-slack-$STAMP"
COLL_SECRET="e2e-c75-coll-$STAMP"
OWNER_LOGIN="c75-sam-$STAMP"
OTHER_LOGIN="c75-kai-$STAMP"
LATE_LOGIN="c75-late-$STAMP"
OTHER_SLACK="U75KAI$STAMP"

SAM_WS=$(jpath "$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam")" "['workspace_id']")

# new_integration <token> <json>
new_integration() {
  jpath "$(curl -s -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "$2" "$GATEWAY_URL/v1/integrations")" "['id']"
}
# new_ticket <issue-number> <integration-id|NULL>  → echoes the ticket id
new_ticket() {
  local tid pi="NULL"
  [ "$2" != "NULL" ] && pi="'$2'"
  tid=$(psql_exec -c "SELECT gen_random_uuid();" | xargs)
  psql_exec -c "INSERT INTO tickets (id, collective_id, title, body, created_by, outbox_id) VALUES ('$tid','$C0','c75 ticket $1','b','$SAM_ID', gen_random_uuid());" >/dev/null
  psql_exec -c "INSERT INTO task_bindings (collective_id, ticket_id, adapter_type, external_ref, partner_integration_id)
                VALUES ('$C0','$tid','github-issues','c75/repo$STAMP/$1',$pi);" >/dev/null
  echo "$tid"
}
# gh_deliver <secret> <event> <json>  → echoes the HTTP status
gh_deliver() {
  local sig
  sig="sha256=$(printf '%s' "$3" | openssl dgst -sha256 -hmac "$1" -hex | sed 's/^.* //')"
  http_status -X POST -H "X-Hub-Signature-256: $sig" -H "X-GitHub-Event: $2" \
    -H "X-GitHub-Delivery: c75-$RANDOM-$RANDOM-$STAMP" -H 'Content-Type: application/json' \
    -d "$3" "$GATEWAY_URL/v1/inbound/github-issues/events?collective_id=c0"
}
# comment_event <action> <issue-number> <comment-id> <login> <body>
comment_event() {
  printf '{"action":"%s","repository":{"full_name":"c75/repo%s"},"issue":{"number":%s,"title":"t","state":"open"},"comment":{"id":%s,"body":"%s","user":{"login":"%s"}},"sender":{"login":"%s"}}' \
    "$1" "$STAMP" "$2" "$3" "$5" "$4" "$4"
}
ticket() { curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/tickets/$1"; }
comment_count() { psql_count "ticket_comments WHERE ticket_id='$1' AND deleted_at IS NULL"; }
# author_of <ticket-id> <body> → member username the read shows ("" when external)
author_of() { jpython "$(ticket "$1")" "next((c.get('author_username','') for c in d.get('comments') or [] if c['body']=='$2'), 'MISSING')"; }
stored_member() { psql_exec -c "SELECT count(author_partner) FROM ticket_comments WHERE ticket_id='$1' AND body='$2';" | xargs; }

SAM_PI=$(new_integration "$SAM_TOKEN" "{\"kind\":\"github\",\"enabled_spines\":[\"tasks\"],\"display_name\":\"c75 sam gh $STAMP\",\"workspace_id\":\"$SAM_WS\",\"credentials\":{\"token\":\"ghp_e2e\",\"webhook_secret\":\"$SAM_SECRET\"}}")
SAM_SLACK_PI=$(new_integration "$SAM_TOKEN" "{\"kind\":\"slack\",\"enabled_spines\":[\"discuss\"],\"display_name\":\"c75 sam slack $STAMP\",\"workspace_id\":\"$SAM_WS\",\"credentials\":{\"bot_token\":\"xoxb-e2e\",\"signing_secret\":\"$SAM_SLACK_SECRET\"}}")
COLL_PI=$(new_integration "$KAI_TOKEN" "{\"owner_scope\":\"collective\",\"kind\":\"github\",\"enabled_spines\":[\"tasks\"],\"display_name\":\"c75 coll gh $STAMP\",\"credentials\":{\"token\":\"ghp_e2e\",\"webhook_secret\":\"$COLL_SECRET\"}}")
step "T75.0" "Fixtures: personal GitHub and Slack integrations, a collective-owned one, proven handles"
assert_nonempty "$SAM_PI$SAM_SLACK_PI$COLL_PI"
# Sam proves the GitHub login as a member does: links it, asks for the line and
# posts it from that login, here on an issue bound to nothing.
psql_exec -c "DELETE FROM external_identity_challenges WHERE partner_id='$SAM_ID';" >/dev/null
OWNER_LINK=$(jpath "$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"github\",\"address\":\"$OWNER_LOGIN\",\"integration_id\":\"$SAM_PI\"}" \
  "$REGISTRY_URL/v1/partners/sam/identity-links")" "['identity_id']")
LINE=$(jpath "$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/identity-links/$OWNER_LINK/proof")" "['line']")
gh_deliver "$SAM_SECRET" issue_comment "$(comment_event created 99 7599 "$OWNER_LOGIN" "$LINE")" >/dev/null
step "T75.0b" "  …sam's GitHub login proven by posting the line"
assert_eq "t" "$(psql_exec -c "SELECT proven_at IS NOT NULL FROM external_identities WHERE id='$OWNER_LINK';" | xargs)"
# Kai's handles are proven on sam's integrations, so that what refuses them
# below is the personal integration's rule and not a missing proof.
prove_handle kai github "$OTHER_LOGIN" "$SAM_PI"
prove_handle kai slack "$OTHER_SLACK" "$SAM_SLACK_PI"

T_COLL=$(new_ticket 1 "$COLL_PI")
T_OWN=$(new_ticket 2 "$SAM_PI")
T_NONE=$(new_ticket 3 NULL)

step "T75.1" "The collective-owned integration adds a comment on its own binding"
assert_eq "200" "$(gh_deliver "$COLL_SECRET" issue_comment "$(comment_event created 1 7501 "$OTHER_LOGIN" via-collective)")"
assert_eq "1" "$(comment_count "$T_COLL")"
step "T75.1b" "  …and a handle proven on another integration credits nobody there"
assert_eq "0" "$(stored_member "$T_COLL" via-collective)"
assert_eq "" "$(author_of "$T_COLL" via-collective)"

step "T75.2" "A personal secret adds no comment to a ticket bound through a collective-owned integration"
assert_eq "200" "$(gh_deliver "$SAM_SECRET" issue_comment "$(comment_event created 1 7502 "$OWNER_LOGIN" via-personal)")"
assert_eq "1" "$(comment_count "$T_COLL")"

step "T75.3" "  …and leaves its status unchanged"
gh_deliver "$SAM_SECRET" issues "{\"action\":\"closed\",\"repository\":{\"full_name\":\"c75/repo$STAMP\"},\"issue\":{\"number\":1,\"title\":\"t\",\"state\":\"closed\"},\"sender\":{\"login\":\"$OWNER_LOGIN\"}}" >/dev/null
assert_eq "todo" "$(psql_exec -c "SELECT status FROM tickets WHERE id='$T_COLL';" | xargs)"

step "T75.4" "A personal secret cannot edit a comment that arrived through another integration"
gh_deliver "$SAM_SECRET" issue_comment "$(comment_event edited 1 7501 "$OWNER_LOGIN" rewritten)" >/dev/null
assert_eq "via-collective" "$(psql_exec -c "SELECT body FROM ticket_comments WHERE ticket_id='$T_COLL' AND external_ref='comment:7501';" | xargs)"

step "T75.5" "  …or delete it, even once the ticket is rebound to the personal integration"
psql_exec -c "UPDATE task_bindings SET partner_integration_id='$SAM_PI' WHERE ticket_id='$T_COLL';" >/dev/null
gh_deliver "$SAM_SECRET" issue_comment "$(comment_event deleted 1 7501 "$OWNER_LOGIN" x)" >/dev/null
gh_deliver "$SAM_SECRET" issue_comment "$(comment_event edited 1 7501 "$OWNER_LOGIN" rewritten)" >/dev/null
assert_eq "via-collective" "$(psql_exec -c "SELECT body FROM ticket_comments WHERE ticket_id='$T_COLL' AND external_ref='comment:7501' AND deleted_at IS NULL;" | xargs)"

step "T75.6" "On the owner's own ticket, another member's login is stored with no member as author"
gh_deliver "$SAM_SECRET" issue_comment "$(comment_event created 2 7503 "$OTHER_LOGIN" named-other)" >/dev/null
assert_eq "0" "$(stored_member "$T_OWN" named-other)"
step "T75.6b" "  …and the read does not show that member"
assert_eq "" "$(author_of "$T_OWN" named-other)"

step "T75.7" "The owner's own login is attributed to the owner"
gh_deliver "$SAM_SECRET" issue_comment "$(comment_event created 2 7504 "$OWNER_LOGIN" named-owner)" >/dev/null
assert_eq "sam" "$(author_of "$T_OWN" named-owner)"

step "T75.7b" "  …and the owner can edit what arrived through their integration"
gh_deliver "$SAM_SECRET" issue_comment "$(comment_event edited 2 7504 "$OWNER_LOGIN" owner-edited)" >/dev/null
assert_eq "sam" "$(author_of "$T_OWN" owner-edited)"

step "T75.8" "It still is not shown after a rebind to the collective-owned integration"
psql_exec -c "UPDATE task_bindings SET partner_integration_id='$COLL_PI' WHERE ticket_id='$T_OWN';" >/dev/null
assert_eq "" "$(author_of "$T_OWN" named-other)"

step "T75.9" "A binding with no integration recorded is not reached by a personal secret"
gh_deliver "$SAM_SECRET" issue_comment "$(comment_event created 3 7505 "$OWNER_LOGIN" no-integration-personal)" >/dev/null
assert_eq "0" "$(comment_count "$T_NONE")"
step "T75.9b" "  …nor by a collective-owned one"
gh_deliver "$COLL_SECRET" issue_comment "$(comment_event created 3 7506 "$OTHER_LOGIN" no-integration-coll)" >/dev/null
assert_eq "0" "$(comment_count "$T_NONE")"

# --- Slack: a personal integration opening a discussion ----------------------
FORUM=$(jpath "$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"slug\":\"c75-$STAMP\",\"name\":\"c75\"}" "$REGISTRY_URL/v1/forums")" "['forum_id']")
CHANNEL="C75$STAMP"
curl -s -o /dev/null -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter_type\":\"slack\",\"external_ref\":\"$CHANNEL\",\"partner_integration_id\":\"$SAM_SLACK_PI\"}" \
  "$GATEWAY_URL/v1/forums/$FORUM/bindings"
TS=$(date +%s)
EV="{\"type\":\"event_callback\",\"event\":{\"type\":\"message\",\"channel\":\"$CHANNEL\",\"user\":\"$OTHER_SLACK\",\"text\":\"c75 from slack\",\"ts\":\"$TS.000100\"}}"
SIG="v0=$(printf 'v0:%s:%s' "$TS" "$EV" | openssl dgst -sha256 -hmac "$SAM_SLACK_SECRET" -hex | sed 's/^.* //')"
curl -s -o /dev/null -X POST -H "X-Slack-Request-Timestamp: $TS" -H "X-Slack-Signature: $SIG" \
  -H 'Content-Type: application/json' -d "$EV" "$GATEWAY_URL/v1/inbound/slack/events?collective_id=c0"
DID=$(psql_exec -c "SELECT id FROM discussions WHERE forum_id='$FORUM' LIMIT 1;" | xargs)
step "T75.10" "A Slack message naming another member's id opens a discussion"
assert_nonempty "$DID"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/discussions/$DID")
step "T75.10b" "  …not shown as started by that member"
assert_eq "$OTHER_SLACK|" "$(jpython "$RESP" "d.get('started_by_external','')+'|'+d.get('started_by_username','')")"
step "T75.10c" "  …nor written by them"
assert_eq "$OTHER_SLACK|" "$(jpython "$RESP" "d['messages'][0].get('author_external','')+'|'+d['messages'][0].get('author_username','')")"

step "T75.11" "Deleting the personal integration changes none of it"
psql_exec -c "UPDATE task_bindings SET partner_integration_id=NULL WHERE partner_integration_id IN ('$SAM_PI');" >/dev/null
psql_exec -c "UPDATE discussion_bindings SET partner_integration_id=NULL WHERE partner_integration_id='$SAM_SLACK_PI';" >/dev/null
curl -s -o /dev/null -X DELETE -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/integrations/$SAM_PI"
curl -s -o /dev/null -X DELETE -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/integrations/$SAM_SLACK_PI"
assert_eq "0" "$(psql_count "integrations WHERE id IN ('$SAM_PI','$SAM_SLACK_PI')")"
step "T75.11b" "  …the comment and the discussion still show no member"
assert_eq "" "$(author_of "$T_OWN" named-other)"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/discussions/$DID")
assert_eq "|" "$(jpython "$RESP" "d.get('started_by_username','')+'|'+d['messages'][0].get('author_username','')")"

step "T75.12" "Through a collective-owned integration, a handle proven afterwards still resolves"
psql_exec -c "UPDATE task_bindings SET partner_integration_id='$COLL_PI' WHERE ticket_id='$T_NONE';" >/dev/null
gh_deliver "$COLL_SECRET" issue_comment "$(comment_event created 3 7507 "$LATE_LOGIN" late-linked)" >/dev/null
# GitHub handles are held under github, whichever GitHub adapter the binding names.
prove_handle sam github "$LATE_LOGIN" "$COLL_PI"
assert_eq "sam" "$(author_of "$T_NONE" late-linked)"

# Cleanup
psql_exec -c "DELETE FROM external_identities WHERE address IN ('$OWNER_LOGIN','$OTHER_LOGIN','$LATE_LOGIN','$OTHER_SLACK');" >/dev/null
psql_exec -c "DELETE FROM external_identity_challenges WHERE partner_id='$SAM_ID';" >/dev/null
psql_exec -c "DELETE FROM task_bindings WHERE ticket_id IN ('$T_COLL','$T_OWN','$T_NONE');" >/dev/null
psql_exec -c "DELETE FROM tickets WHERE id IN ('$T_COLL','$T_OWN','$T_NONE');" >/dev/null
psql_exec -c "DELETE FROM discussion_bindings WHERE external_ref LIKE '$CHANNEL%';" >/dev/null
curl -s -o /dev/null -X POST -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/forums/$FORUM/archive"
curl -s -o /dev/null -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$COLL_PI"

print_summary
