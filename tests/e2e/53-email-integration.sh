#!/usr/bin/env bash
# 52 — Email integration lifecycle (ADR-0102).
#
# Tests the full email integration path:
#   1. Kai (admin) creates a collective-scoped email integration
#   2. Tests the credentials (SMTP probe)
#   3. Designates it as the notification sender
#   4. Verifies is_notification_sender appears in the list
#   5. Verifies a second designation displaces the first (last-writer-wins)
#   6. Cleanup
#
# Inbound IMAP pipeline tested separately in 20-inbound-channels.sh.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 53 — Email integration lifecycle (ADR-0102) ==========="

KAI_TOKEN=$(acquire_token kai)
SAM_TOKEN=$(acquire_token sam dev)

SMTP_HOST="${SMTP_HOST:-localhost}"
SMTP_PORT="${SMTP_PORT:-1025}"
GREENMAIL_IMAP_PORT="${GREENMAIL_IMAP_PORT:-3143}"

# Idempotency — remove any leftover rows from a prior run
psql_exec -c "DELETE FROM integrations WHERE display_name LIKE 'e2e-52-%';" >/dev/null

step "T52.1" "Kai creates a collective-scoped email integration"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"owner_scope\":\"collective\",\"kind\":\"email\",\"display_name\":\"e2e-52-primary\",\"credentials\":{\"smtp_host\":\"$SMTP_HOST\",\"smtp_port\":\"$SMTP_PORT\",\"smtp_security\":\"none\",\"from_address\":\"noreply@collective.local\",\"inbound_mode\":\"imap_poll\",\"imap_host\":\"$SMTP_HOST\",\"imap_port\":\"$GREENMAIL_IMAP_PORT\",\"imap_username\":\"noreply@collective.local\",\"imap_password\":\"test\"}}" \
  "$GATEWAY_URL/v1/integrations")
INT_ID=$(jpath "$RESP" "['id']")
assert_nonempty "$INT_ID"

step "T52.2" "List integrations — new row is owner_scope=collective and kind=email"
LIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations")
SCOPE=$(jpython "$LIST" "next((r.get('owner_scope') for r in d.get('integrations',[]) if r.get('id')=='$INT_ID'), 'MISSING')")
assert_eq "collective" "$SCOPE"
ATYPE=$(jpython "$LIST" "next((r.get('kind') for r in d.get('integrations',[]) if r.get('id')=='$INT_ID'), 'MISSING')")
assert_eq "email" "$ATYPE"

step "T52.3" "Test credentials — SMTP probe returns ok (GreenMail is up)"
TEST_RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$GATEWAY_URL/v1/integrations/$INT_ID/test")
TEST_STATUS=$(jpath "$TEST_RESP" "['status']")
assert_eq "ok" "$TEST_STATUS"

step "T52.4" "Sam (non-admin) cannot set the notification sender"
SAM_RESP=$(curl -s -o /dev/null -w "%{http_code}" -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  "$GATEWAY_URL/v1/integrations/$INT_ID/set-notification-sender")
assert_eq "403" "$SAM_RESP"

step "T52.5" "Kai designates it as the notification sender"
DESIG=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$GATEWAY_URL/v1/integrations/$INT_ID/set-notification-sender")
assert_eq "ok" "$(jpath "$DESIG" "['status']")"

step "T52.6" "Integration list now shows is_notification_sender=true on the row"
LIST2=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations")
IS_SENDER=$(jpython "$LIST2" "json.dumps(next((r.get('meta',{}).get('is_notification_sender',False) for r in d.get('integrations',[]) if r.get('id')=='$INT_ID'), 'MISSING'))")
assert_eq "true" "$IS_SENDER"

step "T52.7" "A second email integration can displace the first (last-writer-wins)"
RESP2=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"owner_scope\":\"collective\",\"kind\":\"email\",\"display_name\":\"e2e-52-secondary\",\"credentials\":{\"smtp_host\":\"$SMTP_HOST\",\"smtp_port\":\"$SMTP_PORT\",\"smtp_security\":\"none\",\"from_address\":\"alt@collective.local\"}}" \
  "$GATEWAY_URL/v1/integrations")
INT_ID2=$(jpath "$RESP2" "['id']")
assert_nonempty "$INT_ID2"
DESIG2=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$GATEWAY_URL/v1/integrations/$INT_ID2/set-notification-sender")
assert_eq "ok" "$(jpath "$DESIG2" "['status']")"

# First row should now NOT be the sender; second should be
LIST3=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations")
FIRST_SENDER=$(jpython "$LIST3" "json.dumps(next((r.get('meta',{}).get('is_notification_sender',False) for r in d.get('integrations',[]) if r.get('id')=='$INT_ID'), False))")
SECOND_SENDER=$(jpython "$LIST3" "json.dumps(next((r.get('meta',{}).get('is_notification_sender',False) for r in d.get('integrations',[]) if r.get('id')=='$INT_ID2'), 'MISSING'))")
assert_eq "false" "$FIRST_SENDER"
assert_eq "true" "$SECOND_SENDER"

# Cleanup
curl -s -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$INT_ID" >/dev/null
curl -s -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$INT_ID2" >/dev/null

print_summary
