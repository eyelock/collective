#!/usr/bin/env bash
# 77 — Proving an external handle.
#
# A linked handle counts once its member has proven it is theirs: by a code
# Collective sends to it (Slack, email), or by a line the member posts from it as
# a comment (GitHub, JIRA). A proof counts on the integration it was made
# through, holds until the member removes it, and ends when that integration is
# pointed somewhere else.
#
# Slack is a stand-in on loopback, so the gateway needs
# OUTBOUND_ALLOWED_HOSTS=127.0.0.1,localhost, as CI sets it. Email is GreenMail.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 77 — Proving an external handle ====================="

SAM_TOKEN=$(acquire_token sam dev)
KAI_TOKEN=$(acquire_token kai dev)
STAMP="$(date +%s)$$"
C0=$(psql_exec -c "SELECT id FROM collectives WHERE slug='c0';" | xargs)
SAM_ID=$(psql_exec -c "SELECT id FROM partners WHERE username='sam';" | xargs)
assert_nonempty "$C0"

SLACK_ID="U77SAM$STAMP"
MAIL_ADDR="c77-sam-$STAMP@collective.local"
LOGIN="c77-sam-$STAMP"
ACCOUNT="c77-account-$STAMP"
SLACK_SECRET="e2e-c77-slack-$STAMP"
GH_SECRET="e2e-c77-gh-$STAMP"
JIRA_SECRET="e2e-c77-jira-$STAMP"
SMTP_HOST="${SMTP_HOST:-localhost}"
SMTP_PORT="${SMTP_PORT:-1025}"

# Each member may start five proofs an hour, so clear those of an earlier run.
reset_limits() {
  psql_exec -c "DELETE FROM external_identity_challenges WHERE partner_id IN (SELECT id FROM partners WHERE username IN ('sam','kai') AND collective_id='$C0');" >/dev/null
}
reset_limits

SLACK_DIR=$(mktemp -d)
CLI="$SLACK_DIR/collective"
python3 "$HERE/fake-slack-server.py" "$SLACK_DIR/port" "$SLACK_DIR/messages" &
SLACK_PID=$!
trap 'kill "$SLACK_PID" 2>/dev/null; rm -rf "$SLACK_DIR"' EXIT
for _ in $(seq 1 50); do [ -s "$SLACK_DIR/port" ] && break; sleep 0.1; done
SLACK_API="http://127.0.0.1:$(cat "$SLACK_DIR/port")/api"

# new_integration <kind> <spines-json> <credentials-json> — collective-owned
new_integration() {
  jpath "$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
    -d "{\"owner_scope\":\"collective\",\"kind\":\"$1\",\"enabled_spines\":$2,\"display_name\":\"e2e-77 $1 $STAMP\",\"credentials\":$3}" \
    "$GATEWAY_URL/v1/integrations")" "['id']"
}
# link <token> <username> <adapter> <address> [integration-id] → the link's id
link() {
  jpath "$(curl -s -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
    -d "{\"adapter\":\"$3\",\"address\":\"$4\",\"integration_id\":\"${5:-}\"}" \
    "$REGISTRY_URL/v1/partners/$2/identity-links")" "['identity_id']"
}
# state <link-id> → sam's link's state
state() {
  jpython "$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/partners/sam/identity-links")" \
    "next((l['state'] for l in d['identities'] if l['identity_id']=='$1'), 'MISSING')"
}
start() { curl -s -X POST -H "Authorization: Bearer $1" "$GATEWAY_URL/v1/identity-links/$2/proof"; }
# confirm <token> <link-id> <code> → "<status> <body>"
confirm() {
  curl -s -w '\n%{http_code}' -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
    -d "{\"code\":\"$3\"}" "$GATEWAY_URL/v1/identity-links/$2/proof/confirm" | awk 'NR==1{b=$0} END{print $0" "b}'
}
# slack_code [member-id] → the last code sent to it, to $SLACK_ID by default
slack_code() {
  grep "\"channel\": \"${1:-$SLACK_ID}\"" "$SLACK_DIR/messages" | tail -1 | sed -n 's/.*Code: \([A-Z2-9]\{8\}\) .*/\1/p'
}
mail_code() {
  python3 - "$SMTP_HOST" "${GREENMAIL_IMAP_PORT:-3143}" "$MAIL_ADDR" <<'PY'
import email, imaplib, re, sys, time
host, port, address = sys.argv[1:]
for _ in range(30):
    try:
        m = imaplib.IMAP4(host, int(port))
        m.login(address, 'test')
        m.select('INBOX')
        for num in m.search(None, 'ALL')[1][0].split():
            msg = email.message_from_bytes(m.fetch(num, '(RFC822)')[1][0][1])
            found = re.search(r'Code: ([A-Z2-9]{8}) ', msg.get_payload(decode=True).decode())
            if found:
                print(found.group(1))
                sys.exit(0)
        m.logout()
    except imaplib.IMAP4.error:
        pass
    time.sleep(1)
sys.exit(1)
PY
}
sign() { printf '%s' "$2" | openssl dgst -sha256 -hmac "$1" -hex | sed 's/^.* //'; }
# gh_comment <issue-number> <comment-id> <body>
gh_comment() {
  local ev
  ev=$(printf '{"action":"created","repository":{"full_name":"c77/repo%s"},"issue":{"number":%s,"title":"t","state":"open"},"comment":{"id":%s,"body":"%s"},"sender":{"login":"%s"}}' \
    "$STAMP" "$1" "$2" "$3" "$LOGIN")
  http_status -X POST -H "X-Hub-Signature-256: sha256=$(sign "$GH_SECRET" "$ev")" -H "X-GitHub-Event: issue_comment" \
    -H "X-GitHub-Delivery: c77-$2-$STAMP" -H 'Content-Type: application/json' -d "$ev" \
    "$GATEWAY_URL/v1/inbound/github-issues/events?collective_id=c0"
}
# jira_comment <issue-key> <comment-id> <body>
jira_comment() {
  local ev
  ev=$(printf '{"webhookEvent":"comment_created","issue":{"key":"%s"},"comment":{"id":"%s","body":"%s","author":{"accountId":"%s","displayName":"Someone"}}}' \
    "$1" "$2" "$3" "$ACCOUNT")
  http_status -X POST -H "X-Hub-Signature: sha256=$(sign "$JIRA_SECRET" "$ev")" -H 'Content-Type: application/json' \
    -d "$ev" "$GATEWAY_URL/v1/inbound/jira/events?collective_id=c0"
}
# new_ticket <adapter> <external-ref> <integration-id> → the ticket id
new_ticket() {
  local tid
  tid=$(psql_exec -c "SELECT gen_random_uuid();" | xargs)
  psql_exec -c "INSERT INTO tickets (id, collective_id, title, body, created_by, outbox_id) VALUES ('$tid','$C0','c77 ticket','b','$SAM_ID', gen_random_uuid());" >/dev/null
  psql_exec -c "INSERT INTO task_bindings (collective_id, ticket_id, adapter_type, external_ref, partner_integration_id)
                VALUES ('$C0','$tid','$1','$2','$3');" >/dev/null
  echo "$tid"
}
# author_of <ticket-id> <body> → member username the read shows ("" when external)
author_of() {
  jpython "$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/tickets/$1")" \
    "next((c.get('author_username','') for c in d.get('comments') or [] if c['body']=='$2'), 'MISSING')"
}

SLACK_PI=$(new_integration slack '["discuss"]' "{\"bot_token\":\"xoxb-e2e\",\"signing_secret\":\"$SLACK_SECRET\",\"api_base\":\"$SLACK_API\"}")
GH_PI=$(new_integration github '["tasks"]' "{\"token\":\"ghp_e2e\",\"webhook_secret\":\"$GH_SECRET\"}")
JIRA_PI=$(new_integration jira '["tasks"]' "{\"token\":\"jira-e2e\",\"site_url\":\"https://c77.atlassian.invalid\",\"webhook_secret\":\"$JIRA_SECRET\"}")
SENDER_BEFORE=$(psql_exec -c "SELECT id FROM integrations WHERE collective_id='$C0' AND kind='email' AND meta->>'is_notification_sender'='true' LIMIT 1;" | xargs)
MAIL_PI=$(new_integration email '[]' "{\"smtp_host\":\"$SMTP_HOST\",\"smtp_port\":\"$SMTP_PORT\",\"smtp_security\":\"none\",\"from_address\":\"noreply@collective.local\"}")
curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$MAIL_PI/set-notification-sender"

step "T77.0" "Fixtures: Slack, GitHub, JIRA and a notification sender"
assert_nonempty "$SLACK_PI$GH_PI$JIRA_PI$MAIL_PI"

# --- Slack code ------------------------------------------------------------
SLACK_LINK=$(link "$SAM_TOKEN" sam slack "$SLACK_ID" "$SLACK_PI")
step "T77.1" "A new link is not proven"
assert_eq "not_proven" "$(state "$SLACK_LINK")"
CHANNEL_LINK=$(link "$SAM_TOKEN" sam slack "C77$STAMP" "$SLACK_PI")
step "T77.1b" "  …and a channel id is refused a code"
assert_eq "400" "$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/identity-links/$CHANNEL_LINK/proof")"

step "T77.2" "Sam asks for a code, sent to the Slack member id"
RESP=$(start "$SAM_TOKEN" "$SLACK_LINK")
assert_eq "code" "$(jpath "$RESP" "['method']")"
CODE=$(slack_code)
step "T77.2b" "  …which arrives in Slack, and the link waits for it"
assert_eq "8 waiting" "${#CODE} $(state "$SLACK_LINK")"
step "T77.3" "Entering it proves the handle"
assert_eq "200" "$(confirm "$SAM_TOKEN" "$SLACK_LINK" "$CODE" | cut -d' ' -f1)"
assert_eq "proven" "$(state "$SLACK_LINK")"

KAI_LINK=$(link "$KAI_TOKEN" kai slack "$SLACK_ID" "$SLACK_PI")
start "$KAI_TOKEN" "$KAI_LINK" >/dev/null
KAI_ANSWER=$(confirm "$KAI_TOKEN" "$KAI_LINK" "$(slack_code)")
step "T77.4" "Another member who has the code is told it is already proven, and not by whom"
assert_eq '409 {"reason":"already proven by another member","status":"denied"}' "$KAI_ANSWER"

# A Slack message from the proven id, in a bound channel, is credited.
FORUM=$(jpath "$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"slug\":\"c77-$STAMP\",\"name\":\"c77\"}" "$REGISTRY_URL/v1/forums")" "['forum_id']")
CHANNEL="C77F$STAMP"
curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter_type\":\"slack\",\"external_ref\":\"$CHANNEL\",\"partner_integration_id\":\"$SLACK_PI\"}" \
  "$GATEWAY_URL/v1/forums/$FORUM/bindings"
TS=$(date +%s)
EV="{\"type\":\"event_callback\",\"event\":{\"type\":\"message\",\"channel\":\"$CHANNEL\",\"user\":\"$SLACK_ID\",\"text\":\"c77 from slack\",\"ts\":\"$TS.000100\"}}"
curl -s -o /dev/null -X POST -H "X-Slack-Request-Timestamp: $TS" -H "X-Slack-Signature: v0=$(sign "$SLACK_SECRET" "v0:$TS:$EV")" \
  -H 'Content-Type: application/json' -d "$EV" "$GATEWAY_URL/v1/inbound/slack/events?collective_id=c0"
DID=$(psql_exec -c "SELECT id FROM discussions WHERE forum_id='$FORUM' LIMIT 1;" | xargs)
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DID")
step "T77.5" "A Slack message from the proven id is shown as Sam's"
assert_eq "sam|sam" "$(jpython "$RESP" "d.get('started_by_username','')+'|'+d['messages'][0].get('author_username','')")"

# --- Email code ------------------------------------------------------------
MAIL_LINK=$(link "$SAM_TOKEN" sam email "$MAIL_ADDR")
step "T77.6" "An email code goes through the notification sender and proves the address"
start "$SAM_TOKEN" "$MAIL_LINK" >/dev/null
assert_eq "200" "$(confirm "$SAM_TOKEN" "$MAIL_LINK" "$(mail_code)" | cut -d' ' -f1)"
assert_eq "proven" "$(state "$MAIL_LINK")"

# --- GitHub comment --------------------------------------------------------
T_GH=$(new_ticket github-issues "c77/repo$STAMP/1" "$GH_PI")
GH_LINK=$(link "$SAM_TOKEN" sam github "$LOGIN" "$GH_PI")
LINE=$(jpath "$(start "$SAM_TOKEN" "$GH_LINK")" "['line']")
step "T77.7" "For GitHub Sam gets a line to post"
assert_eq "Collective link: member sam, code " "${LINE%????????}"
step "T77.8" "A quoted line proves nothing"
assert_eq "200" "$(gh_comment 9 7701 "> $LINE")"
assert_eq "waiting" "$(state "$GH_LINK")"
step "T77.9" "The line, posted on an issue bound to nothing, proves the handle"
assert_eq "200" "$(gh_comment 9 7702 "$LINE")"
assert_eq "proven" "$(state "$GH_LINK")"
step "T77.9b" "  …posted on a bound issue, it is not copied into the task"
gh_comment 1 7703 "$LINE" >/dev/null
assert_eq "0" "$(psql_count "ticket_comments WHERE ticket_id='$T_GH'")"
step "T77.9c" "  …and Sam's next comment there is shown as Sam's"
gh_comment 1 7704 "c77 from github" >/dev/null
assert_eq "sam" "$(author_of "$T_GH" "c77 from github")"

# --- JIRA comment ----------------------------------------------------------
T_JIRA=$(new_ticket jira "C77J$STAMP-1" "$JIRA_PI")
JIRA_LINK=$(link "$SAM_TOKEN" sam jira "$ACCOUNT" "$JIRA_PI")
LINE=$(jpath "$(start "$SAM_TOKEN" "$JIRA_LINK")" "['line']")
step "T77.10" "The JIRA line, posted on an issue bound to nothing, proves the account"
assert_eq "200" "$(jira_comment "C77X-1" 7705 "$LINE")"
assert_eq "proven" "$(state "$JIRA_LINK")"
step "T77.10b" "  …and Sam's JIRA comment on a bound issue is shown as Sam's"
jira_comment "C77J$STAMP-1" 7706 "c77 from jira" >/dev/null
assert_eq "sam" "$(author_of "$T_JIRA" "c77 from jira")"

# --- The same from the CLI -------------------------------------------------
step "T77.10c" "The collective CLI builds"
if (cd "$HERE/../../clients/cli" && go build -o "$CLI" .); then pass; else fail "go build failed"; fi
# cli <args…> — run the CLI as Sam, with his token in a config dir of its own
mkdir -p "$SLACK_DIR/sam" && printf '%s' "$SAM_TOKEN" >"$SLACK_DIR/sam/token"
cli() {
  COLLECTIVE_CONFIG_DIR="$SLACK_DIR/sam" REGISTRY_URL="$REGISTRY_URL" GATEWAY_URL="$GATEWAY_URL" "$CLI" "$@"
}
CLI_ID="U77CLI$STAMP"
CLI_LINK=$(cli channels link -adapter slack -address "$CLI_ID" -integration "$SLACK_PI" | sed -n 's/^Linked slack identity: //p')
step "T77.10d" "Sam links a Slack id with the CLI"
assert_nonempty "$CLI_LINK"
cli channels prove "$CLI_LINK" >/dev/null
cli channels prove "$CLI_LINK" -code "$(slack_code "$CLI_ID")" >/dev/null
step "T77.10e" "  …proves it by the code, and the list shows it proven"
assert_eq "1" "$(cli channels identities | grep -c "  $CLI_ID  $CLI_LINK  \[proven\]")"

# --- The integration changes -----------------------------------------------
# A comment from a login nobody has proven, stored before the move.
MOVER="c77-mover-$STAMP"
LOGIN=$MOVER gh_comment 1 7707 "c77 before the move" >/dev/null
step "T77.11" "Pointing the GitHub integration elsewhere ends its proofs"
curl -s -o /dev/null -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"credentials":{"api_base":"https://ghe.c77.invalid/api/v3","token":"ghp_e2e_2"}}' "$GATEWAY_URL/v1/integrations/$GH_PI"
assert_eq "MISSING" "$(state "$GH_LINK")"
step "T77.11b" "  …Sam keeps the link, not proven, and is told"
assert_eq "not_proven" "$(jpython "$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/partners/sam/identity-links")" \
  "next((l['state'] for l in d['identities'] if l['address']=='$LOGIN'), 'MISSING')")"
assert_eq "True" "$(jpython "$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/notifications")" \
  "any(n['notification_type']=='external_identity_ended' for n in d)")"
step "T77.11c" "  …while the Slack and email proofs stand"
assert_eq "proven proven" "$(state "$SLACK_LINK") $(state "$MAIL_LINK")"

step "T77.11c1" "The move cleared the webhook secret, so the old server's delivery is refused"
assert_eq "401" "$(LOGIN=$MOVER gh_comment 1 7710 "c77 from the old server")"
assert_eq "MISSING" "$(author_of "$T_GH" "c77 from the old server")"
step "T77.11c2" "  …until Kai sets a new one"
GH_SECRET="e2e-c77-gh-new-$STAMP"
assert_eq "200" "$(http_status -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"credentials\":{\"webhook_secret\":\"$GH_SECRET\"}}" "$GATEWAY_URL/v1/integrations/$GH_PI")"

# Sam proves that login on the new address, past the five proofs an hour.
reset_limits
MOVER_LINK=$(link "$SAM_TOKEN" sam github "$MOVER" "$GH_PI")
LINE=$(jpath "$(start "$SAM_TOKEN" "$MOVER_LINK")" "['line']")
LOGIN=$MOVER gh_comment 9 7708 "$LINE" >/dev/null
LOGIN=$MOVER gh_comment 1 7709 "c77 after the move" >/dev/null
step "T77.11d" "A proof made after the move does not reach back across it"
assert_eq "proven||sam" "$(state "$MOVER_LINK")|$(author_of "$T_GH" "c77 before the move")|$(author_of "$T_GH" "c77 after the move")"

# Cleanup
psql_exec -c "DELETE FROM external_identities WHERE address IN ('$SLACK_ID','C77$STAMP','$CLI_ID','$MAIL_ADDR','$LOGIN','$MOVER','$ACCOUNT');" >/dev/null
psql_exec -c "DELETE FROM notifications WHERE notification_type='external_identity_ended' AND recipient_id='$SAM_ID';" >/dev/null
psql_exec -c "DELETE FROM integration_moves WHERE integration_id='$GH_PI';" >/dev/null
reset_limits
psql_exec -c "DELETE FROM task_bindings WHERE ticket_id IN ('$T_GH','$T_JIRA');" >/dev/null
psql_exec -c "DELETE FROM tickets WHERE id IN ('$T_GH','$T_JIRA');" >/dev/null
psql_exec -c "DELETE FROM discussion_bindings WHERE external_ref LIKE '$CHANNEL%';" >/dev/null
curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/forums/$FORUM/archive"
if [ -n "$SENDER_BEFORE" ]; then
  curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$SENDER_BEFORE/set-notification-sender"
fi
for id in "$SLACK_PI" "$GH_PI" "$JIRA_PI" "$MAIL_PI"; do
  curl -s -o /dev/null -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$id"
done

print_summary
