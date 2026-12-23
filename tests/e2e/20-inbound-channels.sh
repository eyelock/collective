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
#   - Unknown sender (no identity link) → rejected
#   - Unknown subject_id → rejected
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

# Open a review thread so we have a real subject_id to reference
SAM_TOKEN=$(acquire_token sam dev)
OPEN_RESP=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"T20 thread\",\"text\":\"opening turn\"}}" \
  "$GATEWAY_URL/v1/interactions")
THREAD_ID=$(jpath "$OPEN_RESP" "['thread_id']")
[ -n "$THREAD_ID" ] || { echo "review open failed: $OPEN_RESP"; exit 1; }

# Helper: post a synthetic email directly to GreenMail SMTP via raw socket.
send_email() {
  local from="$1" to="$2" subject="$3" subject_id="$4" message_id="$5" body="$6"
  exec 3<>/dev/tcp/$SMTP_HOST/$SMTP_PORT
  read -r _ <&3
  printf "HELO e2e\r\n" >&3 ; read -r _ <&3
  printf "MAIL FROM:<%s>\r\n" "$from" >&3 ; read -r _ <&3
  printf "RCPT TO:<%s>\r\n" "$to" >&3 ; read -r _ <&3
  printf "DATA\r\n" >&3 ; read -r _ <&3
  printf "From: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-Id: <%s>\r\nX-Collective-Subject-ID: %s\r\n\r\n%s\r\n.\r\n" \
    "$from" "$to" "$subject" "$message_id" "$subject_id" "$body" >&3
  read -r _ <&3
  printf "QUIT\r\n" >&3 ; read -r _ <&3
  exec 3<&- ; exec 3>&-
}

step "T20.3" "Inbound: Kai replies via email with the right Subject-ID"
send_email "$KAI_EMAIL" "$INBOUND_ADDR" \
  "[Collective] New reply on your review thread" \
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
  "[Collective] dup" \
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

step "T20.9" "Reject: sender has no identity link"
send_email "$STRANGER_EMAIL" "$INBOUND_ADDR" \
  "stray reply" \
  "$THREAD_ID" "e2e-20-stranger-$$" \
  "unsolicited"
poll_until 15 "1" psql_count "inbound_messages WHERE external_id = 'email:e2e-20-stranger-$$' AND status = 'rejected'"
ROW=$(psql_exec -c "SELECT status || '|' || COALESCE(rejection_reason,'') FROM inbound_messages WHERE external_id = 'email:e2e-20-stranger-$$';" | xargs)
echo "$ROW" | grep -q '^rejected|sender not enrolled' && pass || fail "row was: $ROW"

step "T20.10" "Reject: subject_id is not a known thread or question"
BOGUS_SUBJECT="ffffffff-ffff-ffff-ffff-ffffffffffff"
send_email "$KAI_EMAIL" "$INBOUND_ADDR" \
  "wrong subject" \
  "$BOGUS_SUBJECT" "e2e-20-bogus-$$" \
  "reply"
poll_until 15 "1" psql_count "inbound_messages WHERE external_id = 'email:e2e-20-bogus-$$' AND status = 'rejected'"
ROW=$(psql_exec -c "SELECT status || '|' || COALESCE(rejection_reason,'') FROM inbound_messages WHERE external_id = 'email:e2e-20-bogus-$$';" | xargs)
echo "$ROW" | grep -q '^rejected|subject_id not found' && pass || fail "row was: $ROW"

# Cleanup
curl -s -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/identity-links/$KAI_CH" >/dev/null
curl -s -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$COLL_INT_ID" >/dev/null

print_summary
