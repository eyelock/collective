#!/usr/bin/env bash
# 20 — Inbound channels (ADR-0102 §4+§7).
#
# Tests the inbound pipeline end-to-end via real IMAP poll (GreenMail):
#   - Kai (admin) creates a collective email integration pointing to GreenMail
#   - Designates it as notification sender — notifier picks up IMAP creds
#   - Reply email lands in GreenMail SMTP (port 1025)
#   - Notifier polls IMAP, claims it, dispatches to gateway
#   - inbound_messages row records the outcome
#   - Dedupe: same Message-Id a second time is a no-op
#   - Missing X-Collective-Subject-ID → rejected
#   - Unknown sender (an address nobody has proven) → rejected
#   - A mail app's reply finds its thread by the address it is sent to
#   - Unknown subject_id → rejected
#   - An unsigned reply, or one without the reply token → rejected
# A reply is DKIM-signed (tools/dev/sign-mail.sh; the notifier needs
# INBOUND_DKIM_RECORDS_FILE) and carries the token from Kai's notification, in
# a header or in the address it is sent to.
#
# ADR-0071: notifier mints a signed call-token (COLLECTIVE_SIGNING_KEY_PEM
# required on both gateway and notifier); call-token is the sole auth.
# ADR-0102 §6: notifier re-fetches creds every NOTIFIER_CREDS_REFRESH_INTERVAL
# (default 60s; set low in E2E to avoid a long wait).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 20 — Inbound Channels (IMAP) =========================="

KAI_ID="00000000-0000-0000-0000-000000000001"
KAI_TOKEN=$(acquire_token kai)
SAM_ID="00000000-0000-0000-0000-000000000003"

JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)
KAI_EMAIL="kai-inbound-e2e@example.com"
STRANGER_EMAIL="not-enrolled@example.com"
INBOUND_ADDR="noreply@collective.local"

SMTP_HOST="${SMTP_HOST:-localhost}"
SMTP_PORT="${SMTP_PORT:-1025}"
GREENMAIL_IMAP_PORT="${GREENMAIL_IMAP_PORT:-3143}"
# Creds refresh interval must match NOTIFIER_CREDS_REFRESH_INTERVAL in mprocs.yaml
CREDS_REFRESH="${CREDS_REFRESH_INTERVAL:-10}"

# Idempotency — clean prior state
psql_exec -c "DELETE FROM inbound_messages WHERE external_id LIKE 'email:e2e-20-%';" >/dev/null
psql_exec -c "DELETE FROM identity_links WHERE address IN ('$KAI_EMAIL','$STRANGER_EMAIL');" >/dev/null
psql_exec -c "DELETE FROM external_identities WHERE address IN ('$KAI_EMAIL','$STRANGER_EMAIL');" >/dev/null
psql_exec -c "DELETE FROM integrations WHERE display_name LIKE 'e2e-20-%';" >/dev/null

step "T20.1" "Kai creates a collective email integration pointing to GreenMail"
CIRESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"owner_scope\":\"collective\",\"kind\":\"email\",\"display_name\":\"e2e-20-greenmail\",\"credentials\":{\"smtp_host\":\"localhost\",\"smtp_port\":\"$SMTP_PORT\",\"smtp_security\":\"none\",\"from_address\":\"$INBOUND_ADDR\",\"inbound_mode\":\"imap_poll\",\"imap_host\":\"localhost\",\"imap_port\":\"$GREENMAIL_IMAP_PORT\",\"imap_username\":\"$INBOUND_ADDR\",\"imap_password\":\"test\"}}" \
  "$GATEWAY_URL/v1/integrations")
COLL_INT_ID=$(jpath "$CIRESP" "['id']")
assert_nonempty "$COLL_INT_ID"

step "T20.2" "Designate it as notification sender (notifier will pick up IMAP creds)"
DESIG=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$GATEWAY_URL/v1/integrations/$COLL_INT_ID/set-notification-sender")
assert_eq "ok" "$(jpath "$DESIG" "['status']")"

# Wait for the notifier's creds refresh tick, then poll interval margin
sleep $(( CREDS_REFRESH + 4 ))

# Link Kai's email identity so inbound has a known sender (ADR-0122: inbound
# attribution is an identity link, separate from any delivery route).
RESP=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"email\",\"address\":\"$KAI_EMAIL\"}" \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/kai/identity-links")
KAI_CH=$(jpath "$RESP" "['identity_id']")
[ -n "$KAI_CH" ] || { echo "identity setup failed: $RESP"; exit 1; }
# A reply is accepted from a proven address.
prove_handle kai email "$KAI_EMAIL"

# Email Kai's notifications to that address: the reply token arrives in them.
KAI_ROUTE=$(jpath "$(curl -s -X POST -H 'Content-Type: application/json' -H "Authorization: Bearer $KAI_TOKEN" \
  -d "{\"adapter\":\"email\",\"carrier_id\":\"$COLL_INT_ID\",\"address\":\"$KAI_EMAIL\"}" \
  "$REGISTRY_URL/v1/partners/kai/delivery-routes")" "['route_id']")
[ -n "$KAI_ROUTE" ] || { echo "route setup failed"; exit 1; }

# Open a review thread so we have a real subject_id to reference
SAM_TOKEN=$(acquire_token sam dev)
OPEN_RESP=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"T20 thread\",\"text\":\"opening turn\"}}" \
  "$GATEWAY_URL/v1/interactions")
THREAD_ID=$(jpath "$OPEN_RESP" "['thread_id']")
[ -n "$THREAD_ID" ] || { echo "review open failed: $OPEN_RESP"; exit 1; }

TOKEN=$(reply_token "$KAI_EMAIL" "$THREAD_ID") || { echo "no reply token in Kai's notification"; exit 1; }

# send_email <from> <to> <subject-id> <message-id> <body> sends a signed reply
# carrying Kai's token.
send_email() { send_signed_reply "$1" "$2" "$4" "$3" "$TOKEN" "$5"; }

step "T20.3" "Inbound: Kai replies via email with the right Subject-ID"
send_email "$KAI_EMAIL" "$INBOUND_ADDR" \
  "$THREAD_ID" "e2e-20-good-$$" \
  "thanks for the heads up, will look into it"
poll_until 15 "1" psql_count "inbound_messages WHERE external_id = 'email:e2e-20-good-$$' AND status = 'processed'"

step "T20.4" "  …inbound_messages row landed with status=processed"
ROW=$(psql_exec -c "SELECT external_id || '|' || status || '|' || COALESCE(rejection_reason,'') FROM inbound_messages WHERE external_id = 'email:e2e-20-good-$$';" | xargs)
echo "$ROW" | grep -q '|processed|' && pass || fail "row was: $ROW"

step "T20.5" "  …sender_partner attributed to Kai"
ATTRIB=$(psql_exec -c "SELECT sender_partner FROM inbound_messages WHERE external_id = 'email:e2e-20-good-$$';" | xargs)
assert_eq "$KAI_ID" "$ATTRIB"

step "T20.6" "  …subject_id is the review thread"
GOT_SUB=$(psql_exec -c "SELECT subject_id FROM inbound_messages WHERE external_id = 'email:e2e-20-good-$$';" | xargs)
assert_eq "$THREAD_ID" "$GOT_SUB"

step "T20.7" "Dedupe: same Message-Id processed twice = one row"
send_email "$KAI_EMAIL" "$INBOUND_ADDR" \
  "$THREAD_ID" "e2e-20-good-$$" \
  "duplicate"
sleep 2
COUNT=$(psql_count "inbound_messages WHERE external_id = 'email:e2e-20-good-$$'")
assert_eq "1" "$COUNT"

step "T20.8" "Reject: missing X-Collective-Subject-ID header"
exec 3<>/dev/tcp/$SMTP_HOST/$SMTP_PORT
read -r _ <&3
printf "HELO e2e\r\nMAIL FROM:<%s>\r\nRCPT TO:<%s>\r\nDATA\r\n" "$KAI_EMAIL" "$INBOUND_ADDR" >&3
for _ in 1 2 3 4; do read -r _ <&3; done
printf "From: %s\r\nTo: %s\r\nSubject: stray\r\nMessage-Id: <e2e-20-nosubj-$$>\r\n\r\nbody\r\n.\r\nQUIT\r\n" "$KAI_EMAIL" "$INBOUND_ADDR" >&3
read -r _ <&3
exec 3<&- ; exec 3>&-
poll_until 15 "1" psql_count "inbound_messages WHERE external_id = 'email:e2e-20-nosubj-$$' AND status = 'rejected'"
ROW=$(psql_exec -c "SELECT status || '|' || COALESCE(rejection_reason,'') FROM inbound_messages WHERE external_id = 'email:e2e-20-nosubj-$$';" | xargs)
echo "$ROW" | grep -q '^rejected|missing X-Collective-Subject-ID' && pass || fail "row was: $ROW"

step "T20.9" "Reject: nobody has proven the sender's address"
send_email "$STRANGER_EMAIL" "$INBOUND_ADDR" \
  "$THREAD_ID" "e2e-20-stranger-$$" \
  "unsolicited"
poll_until 15 "1" psql_count "inbound_messages WHERE external_id = 'email:e2e-20-stranger-$$' AND status = 'rejected'"
ROW=$(psql_exec -c "SELECT status || '|' || COALESCE(rejection_reason,'') FROM inbound_messages WHERE external_id = 'email:e2e-20-stranger-$$';" | xargs)
echo "$ROW" | grep -q '^rejected|sender not enrolled' && pass || fail "row was: $ROW"

step "T20.10" "Reject: a subject the sender holds no token for"
BOGUS_SUBJECT="ffffffff-ffff-ffff-ffff-ffffffffffff"
send_email "$KAI_EMAIL" "$INBOUND_ADDR" \
  "$BOGUS_SUBJECT" "e2e-20-bogus-$$" \
  "reply"
poll_until 15 "1" psql_count "inbound_messages WHERE external_id = 'email:e2e-20-bogus-$$' AND status = 'rejected'"
ROW=$(psql_exec -c "SELECT status || '|' || COALESCE(rejection_reason,'') FROM inbound_messages WHERE external_id = 'email:e2e-20-bogus-$$';" | xargs)
echo "$ROW" | grep -q '^rejected|missing or invalid reply token' && pass || fail "row was: $ROW"

# rejected <message-id> <reason-prefix> waits for the refusal and checks it.
rejected() {
  poll_until 15 "1" psql_count "inbound_messages WHERE external_id = 'email:$1' AND status = 'rejected'"
  ROW=$(psql_exec -c "SELECT status || '|' || COALESCE(rejection_reason,'') FROM inbound_messages WHERE external_id = 'email:$1';" | xargs)
  echo "$ROW" | grep -q "^rejected|$2" && pass || fail "row was: $ROW"
}

step "T20.11" "Reject: the sending domain did not sign the reply"
printf 'From: %s\r\nTo: %s\r\nSubject: re\r\nMessage-Id: <e2e-20-unsigned-%s>\r\nX-Collective-Subject-ID: %s\r\nX-Collective-Reply-Token: %s\r\n\r\nreply' \
  "$KAI_EMAIL" "$INBOUND_ADDR" "$$" "$THREAD_ID" "$TOKEN" | smtp_send "$KAI_EMAIL" "$INBOUND_ADDR"
rejected "e2e-20-unsigned-$$" "sender not verified"

step "T20.12" "Reject: no reply token"
send_signed_reply "$KAI_EMAIL" "$INBOUND_ADDR" "e2e-20-notoken-$$" "$THREAD_ID" "" "reply"
rejected "e2e-20-notoken-$$" "missing or invalid reply token"

step "T20.13" "A plain and HTML reply posts only the new plain text"
printf 'From: %s\nTo: %s\nSubject: re\nMessage-Id: <e2e-20-multipart-%s>\nX-Collective-Subject-ID: %s\nX-Collective-Reply-Token: %s\nMIME-Version: 1.0\nContent-Type: multipart/alternative; boundary="b"\n\n--b\nContent-Type: text/plain; charset=UTF-8\nContent-Transfer-Encoding: quoted-printable\n\nT20 caf=C3=A9 %s\n\nOn Thu, 24 Dec 2026 at 10:00, Collective <\nnoreply@collective.local> wrote:\n\n> T20 quoted\n--b\nContent-Type: text/html; charset=UTF-8\n\n<div>T20 markup</div>\n--b--\n' \
  "$KAI_EMAIL" "$INBOUND_ADDR" "$$" "$THREAD_ID" "$TOKEN" "$$" |
  "$(dirname "$0")/../../tools/dev/sign-mail.sh" | smtp_send "$KAI_EMAIL" "$INBOUND_ADDR"
poll_until 15 "1" psql_count "inbound_messages WHERE external_id = 'email:e2e-20-multipart-$$' AND status = 'processed'"
GOT=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/reviews/$THREAD_ID")
echo "$GOT" | grep -q "T20 café $$\"" && ! echo "$GOT" | grep -qE "T20 quoted|T20 markup" && pass || fail "thread was: $GOT"

step "T20.14" "A reply to a discussion is posted as the member who sent it"
FORUM_ID=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/forums" |
  python3 -c "import sys,json; print([f['forum_id'] for f in json.load(sys.stdin)['forums'] if f['slug']=='general'][0])")
DISC_RESP=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d '{"topic":"T20 discussion","text":"@kai opening post"}' "$GATEWAY_URL/v1/forums/$FORUM_ID/discussions")
DISC_ID=$(jpath "$DISC_RESP" "['discussion_id']")
DISC_TOKEN=$(reply_token "$KAI_EMAIL" "$DISC_ID") || DISC_TOKEN=""
[ -n "$DISC_TOKEN" ] || fail "no reply token for the discussion: $DISC_RESP"
send_signed_reply "$KAI_EMAIL" "$INBOUND_ADDR" "e2e-20-discussion-$$" "$DISC_ID" "$DISC_TOKEN" "T20 discussion reply $$"
poll_until 15 "1" psql_count "inbound_messages WHERE external_id = 'email:e2e-20-discussion-$$' AND status = 'processed'"
assert_eq "1" "$(psql_count "discussion_messages WHERE discussion_id = '$DISC_ID' AND author_partner = '$KAI_ID' AND body = 'T20 discussion reply $$'")"

step "T20.15" "A mail app's reply, sent to the Reply-To address with no X-Collective header, is posted"
REPLY_TO=$(notification_header "$KAI_EMAIL" "$THREAD_ID" Reply-To) || REPLY_TO=""
SUBJECT=$(notification_header "$KAI_EMAIL" "$THREAD_ID" Subject) || SUBJECT=""
echo "$SUBJECT" | grep -qF "[ref ${THREAD_ID: -12}]" && pass || fail "subject was: $SUBJECT"
# GreenMail has no plus-addressing, so the envelope names the mailbox itself.
printf 'From: %s\nTo: %s\nSubject: Re: %s\nMessage-Id: <e2e-20-mailapp-%s@example.com>\n\nT20 mail app reply %s\n' \
  "$KAI_EMAIL" "$REPLY_TO" "$SUBJECT" "$$" "$$" |
  "$(dirname "$0")/../../tools/dev/sign-mail.sh" | smtp_send "$KAI_EMAIL" "$INBOUND_ADDR"
poll_until 15 "1" psql_count "inbound_messages WHERE external_id = 'email:e2e-20-mailapp-$$@example.com' AND status = 'processed'"
assert_eq "1" "$(psql_count "review_turns WHERE thread_id = '$THREAD_ID' AND body = 'T20 mail app reply $$'")"

# Cleanup
curl -s -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/delivery-routes/$KAI_ROUTE" >/dev/null
curl -s -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/identity-links/$KAI_CH" >/dev/null
psql_exec -c "DELETE FROM external_identities WHERE address='$KAI_EMAIL';" >/dev/null
curl -s -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$COLL_INT_ID" >/dev/null

print_summary
