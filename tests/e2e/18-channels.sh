#!/usr/bin/env bash
# 18 — Notification delivery routes (ADR-0030 / ADR-0102 §7 / ADR-0122).
#
# Delivery is one model: a route = (adapter, carrier integration, address) to a
# recipient. The carrier carries the message; the gateway resolves its creds and
# runs the adapter (the notifier holds none). Drives:
#   - Kai registers a collective email carrier (GreenMail catches SMTP on :1025)
#   - adds an email delivery route through that carrier
#   - a bogus carrier is rejected (carrier must be an available integration)
#   - test the route — channel_delivery appears, flips to ok, GreenMail receives
#   - a real notification (a question to Kai's agent) also fans out
#   - disable + re-test: 400, no new delivery
#   - delete: row gone
#   - identity links (inbound attribution) add / list / remove
#
# Depends on GreenMail at localhost:1025 (SMTP) + :3143 (IMAP).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 18 — Delivery routes =================================="

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"
KAI_TOKEN=$(acquire_token kai) # forwarded to registry (ADR-0031)
SAM_TOKEN=$(acquire_token sam) # non-member; used for the denied-path tests

# ADR-0095: the fixed-UUID joke row is a collective TEMPLATE now; owner semantics
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)
KAI_EMAIL="kai-channels-e2e@example.com"
SMTP_PORT="${SMTP_PORT:-1025}"
INBOUND_ADDR="noreply@collective.local"
GREENMAIL_IMAP_PORT="${GREENMAIL_IMAP_PORT:-3143}"
SLACK_ADDR="C18E2E"
FAKE_SLACK_PORT="${FAKE_SLACK_PORT:-7598}"

# Fake Slack chat.postMessage so the Slack-per-partner path (T18.S*) is proven
# without hitting slack.com: the gateway builds the adapter from the ROUTE'S
# carrier creds (api_base → here) and a 200 {"ok":true} flips the delivery to ok.
python3 - "$FAKE_SLACK_PORT" <<'PY' &
import sys, http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get('Content-Length', 0)); self.rfile.read(n)
        self.send_response(200); self.send_header('Content-Type', 'application/json'); self.end_headers()
        self.wfile.write(b'{"ok":true,"ts":"1.2"}')
    def log_message(self, *a): pass
http.server.HTTPServer(('127.0.0.1', int(sys.argv[1])), H).serve_forever()
PY
FAKE_SLACK_PID=$!
trap 'kill $FAKE_SLACK_PID 2>/dev/null' EXIT
sleep 0.5  # let it bind

# Idempotency: clear any prior test routes/carriers for this run.
psql_exec -c "DELETE FROM delivery_routes WHERE address IN ('$KAI_EMAIL','$SLACK_ADDR');" >/dev/null
psql_exec -c "DELETE FROM integrations WHERE display_name IN ('e2e-18-carrier','e2e-18-slack');" >/dev/null

step "T18.1" "Kai registers a collective email carrier (points at GreenMail)"
CIRESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"owner_scope\":\"collective\",\"kind\":\"email\",\"display_name\":\"e2e-18-carrier\",\"credentials\":{\"smtp_host\":\"localhost\",\"smtp_port\":\"$SMTP_PORT\",\"smtp_security\":\"none\",\"from_address\":\"$INBOUND_ADDR\"}}" \
  "$GATEWAY_URL/v1/integrations")
CARRIER_ID=$(jpath "$CIRESP" "['id']")
[ -n "$CARRIER_ID" ] && pass || fail "no carrier id: $CIRESP"

step "T18.2" "It shows up as an email carrier choice"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/kai/carriers?adapter=email")
COUNT=$(jpython "$RESP" "len([c for c in d['carriers'] if c['id']=='$CARRIER_ID'])")
assert_eq "1" "$COUNT"

step "T18.3" "Kai adds an email delivery route through that carrier"
RESP=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"email\",\"carrier_id\":\"$CARRIER_ID\",\"address\":\"$KAI_EMAIL\"}" \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/kai/delivery-routes")
ROUTE_ID=$(jpath "$RESP" "['route_id']")
[ -n "$ROUTE_ID" ] && pass || fail "no route_id: $RESP"

step "T18.4" "Listing shows the new route"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/kai/delivery-routes")
COUNT=$(jpython "$RESP" "len([r for r in d['routes'] if r['route_id']=='$ROUTE_ID'])")
assert_eq "1" "$COUNT"

step "T18.5" "Sam cannot list or add Kai's routes (cross-partner forbidden)"
STATUS=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/partners/kai/delivery-routes")
assert_eq "403" "$STATUS"
STATUS=$(http_status -X POST -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"email\",\"carrier_id\":\"$CARRIER_ID\",\"address\":\"sneaky@example.com\"}" \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/partners/kai/delivery-routes")
assert_eq "403" "$STATUS"

step "T18.6" "A bogus carrier is rejected (carrier must be an available integration)"
STATUS=$(http_status -X POST -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"email\",\"carrier_id\":\"ffffffff-ffff-ffff-ffff-ffffffffffff\",\"address\":\"$KAI_EMAIL\"}" \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/kai/delivery-routes")
assert_eq "400" "$STATUS"

step "T18.7" "Test the route — synthetic notification fires"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/delivery-routes/$ROUTE_ID/test")
assert_eq "ok" "$(jpath "$RESP" "['status']")"
poll_until 15 "1" psql_count "channel_deliveries WHERE route_id = '$ROUTE_ID' AND status = 'ok'"

step "T18.8" "channel_delivery row landed and flipped to ok"
DELIVERED=$(psql_count "channel_deliveries WHERE route_id = '$ROUTE_ID' AND status = 'ok'")
[ "$DELIVERED" -ge "1" ] && pass || fail "no ok delivery found; have $(psql_count "channel_deliveries WHERE route_id = '$ROUTE_ID'")"

step "T18.9" "GreenMail received the message (IMAP inbox check)"
MAIL_COUNT=$(python3 -c "
import imaplib, sys
try:
    m = imaplib.IMAP4('localhost', $GREENMAIL_IMAP_PORT)
    m.login('$KAI_EMAIL', 'test')
    m.select('INBOX')
    _, ids = m.search(None, 'ALL')
    print(len(ids[0].split()) if ids[0] else 0)
    m.logout()
except Exception:
    print(0)
" 2>/dev/null || echo 0)
[ "${MAIL_COUNT:-0}" -ge "1" ] && pass || fail "GreenMail had no messages for $KAI_EMAIL"

step "T18.10" "Real notification flow also fans out — Sam asks Kai's agent a question"
SAM_TOKEN=$(acquire_token sam dev)
curl -s -o /dev/null -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"question\",\"payload\":{\"question\":\"channels e2e test\"}}" \
  "$GATEWAY_URL/v1/interactions"
poll_until 15 "2" psql_count "channel_deliveries WHERE route_id = '$ROUTE_ID' AND status = 'ok'"
NEW_DELIVERIES=$(psql_count "channel_deliveries WHERE route_id = '$ROUTE_ID' AND status = 'ok'")
[ "$NEW_DELIVERIES" -ge "2" ] && pass || fail "expected >=2 deliveries, got $NEW_DELIVERIES"

step "T18.11" "Disable route — test is refused, no new deliveries land"
curl -s -X PATCH -H 'Content-Type: application/json' -d '{"enabled":false}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/delivery-routes/$ROUTE_ID" >/dev/null
BEFORE=$(psql_count "channel_deliveries WHERE route_id = '$ROUTE_ID'")
STATUS=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/delivery-routes/$ROUTE_ID/test")
assert_eq "400" "$STATUS"
AFTER=$(psql_count "channel_deliveries WHERE route_id = '$ROUTE_ID'")
assert_eq "$BEFORE" "$AFTER"

step "T18.12" "Delete route"
STATUS=$(http_status -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/delivery-routes/$ROUTE_ID")
assert_eq "200" "$STATUS"
GONE=$(psql_count "delivery_routes WHERE id = '$ROUTE_ID'")
assert_eq "0" "$GONE"

step "T18.S1" "Slack-per-partner: register a Slack carrier (per-route creds, not a global token)"
SCRESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"owner_scope\":\"collective\",\"kind\":\"slack\",\"enabled_spines\":[\"discuss\"],\"display_name\":\"e2e-18-slack\",\"credentials\":{\"api_base\":\"http://localhost:$FAKE_SLACK_PORT\",\"bot_token\":\"xoxb-e2e\"}}" \
  "$GATEWAY_URL/v1/integrations")
SLACK_CARRIER=$(jpath "$SCRESP" "['id']")
[ -n "$SLACK_CARRIER" ] && pass || fail "no slack carrier id: $SCRESP"

step "T18.S2" "Add a Slack delivery route through that carrier"
SRRESP=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"slack\",\"carrier_id\":\"$SLACK_CARRIER\",\"address\":\"$SLACK_ADDR\"}" \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/kai/delivery-routes")
SLACK_ROUTE=$(jpath "$SRRESP" "['route_id']")
[ -n "$SLACK_ROUTE" ] && pass || fail "no slack route id: $SRRESP"

step "T18.S3" "Test it — the gateway resolves the ROUTE'S Slack creds and posts (SLACK_BOT_TOKEN is gone)"
curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/delivery-routes/$SLACK_ROUTE/test"
poll_until 15 "1" psql_count "channel_deliveries WHERE route_id = '$SLACK_ROUTE' AND status = 'ok'"
SLACK_OK=$(psql_count "channel_deliveries WHERE route_id = '$SLACK_ROUTE' AND status = 'ok'")
[ "$SLACK_OK" -ge "1" ] && pass || fail "slack delivery did not reach ok (per-route carrier creds path)"

step "T18.13" "Identity links: a Slack link names its integration; add it, list it not proven, remove it"
STATUS=$(http_status -X POST -H 'Content-Type: application/json' -d '{"adapter":"slack","address":"U18E2E"}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/kai/identity-links")
assert_eq "400" "$STATUS"
RESP=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"slack\",\"address\":\"U18E2E\",\"integration_id\":\"$SLACK_CARRIER\"}" \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/kai/identity-links")
IDENT_ID=$(jpath "$RESP" "['identity_id']")
[ -n "$IDENT_ID" ] && pass || fail "no identity_id: $RESP"
LIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/kai/identity-links")
assert_eq "not_proven|" "$(jpython "$LIST" "next(i['state']+'|'+i.get('proven_at','') for i in d['identities'] if i['identity_id']=='$IDENT_ID')")"
STATUS=$(http_status -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/identity-links/$IDENT_ID")
assert_eq "200" "$STATUS"
assert_eq "0" "$(psql_count "external_identities WHERE id='$IDENT_ID'")"

# Tidy the Slack carrier (its route cascades).
curl -s -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$SLACK_CARRIER" >/dev/null

# Tidy the carrier
curl -s -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$CARRIER_ID" >/dev/null

print_summary
