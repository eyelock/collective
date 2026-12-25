#!/usr/bin/env bash
# 68 — Schedule spine S1+S2 (ADR-0162): availability + booking lifecycle,
# API-driven, plus a web-tier wiring smoke (ch47's optional-WEB_URL pattern —
# web is a thin proxy, so the S1 API assertions already prove the underlying
# flow every web form/handler drives; the web block below proves the routes
# are actually mounted). kai is the bookee, sam the booker, noor a stranger.
#
#   T68.01  Bookee sets slot duration (PUT /v1/schedule/settings)
#   T68.02  Bookee creates a weekly window
#   T68.03  Bookee creates a dated block exception
#   T68.04  Booker sees 3 discrete hourly slots on the open day
#   T68.05  Blocked day computes to zero slots
#   T68.06  Slot list paginates with an RFC 8288 Link header (ADR-0139)
#   T68.07  Booker creates a hold on a free slot (markdown purpose)
#   T68.08  Off-grid range is rejected (409) — grid enforced at request time
#   T68.09  Double-booking the held slot is rejected (409)
#   T68.10  Hold lands in the bookee's inbox (booking_hold, purpose preview)
#   T68.11  Stranger cannot see the booking (404, silent denial)
#   T68.12  Booker cannot confirm their own hold (403 — bookee's move)
#   T68.13  Bookee confirms → status confirmed
#   T68.14  Booker is notified (booking_confirmed)
#   T68.15  Confirmed slot is gone from the slot listing
#   T68.16  Booker cancels the confirmed booking (symmetric cancel, OQ3)
#   T68.17  Bookee is notified (booking_cancelled)
#   T68.18  Cancelled slot frees up again in the listing
#   T68.19  Web: the Availability tab route is wired (unauth → login redirect)
#   T68.20  Web: the booking flow route is wired (unauth → login redirect)
#   T68.21  Web: the booking detail route is wired (unauth → login redirect)
#   T68.22  Web: a schedule write route is wired (unauth → login redirect)
#   T68.23  Second hold + confirm, for the ICS/feed steps below (S3)
#   T68.24  Bookee creates a feed token
#   T68.25  Feed with a valid token contains the confirmed VEVENT (STATUS:CONFIRMED)
#   T68.26  Feed also contains the earlier cancelled booking (STATUS:CANCELLED)
#   T68.27  Rotating the token immediately 404s the old feed URL
#   T68.28  The new token's feed URL works
#   T68.29  Per-booking .ics download works for booker and bookee, 404s for a stranger
#
#   S4 (ADR-0162 §6, epic #494) — inbound calendar adapters + auto-confirm.
#   Requires the gateway under test to run with a short SCHEDULE_POLL_INTERVAL
#   (e.g. 2s) so the poll loop's effect is observable inside a test timeout —
#   same convention as NOTIFIER_POLL_INTERVAL for the notifier. Skipped (with a
#   note) when the calendar stub server can't be started (no python3) or the
#   poll doesn't land inside the wait budget, so the chapter still degrades
#   gracefully on a slow/misconfigured host rather than hanging.
#   T68.30  Booker cancels the ICS fixture booking (grid back to 3 open slots)
#   T68.31  Bookee connects an iCal integration; test probe counts 1 event
#   T68.32  Poll lands: the fed-in busy interval now blocks that slot
#   T68.33  Auto-confirm is now selectable (a calendar is connected)
#   T68.34  A hold on a now-clear slot gets auto-confirmed by the next poll
#   T68.35  Rewriting the feed to collide with a pending hold's slot, the next
#           poll declines it automatically (race → visible decline, ADR-0162 §1)
#   T68.36  Disconnecting the integration purges busy intervals (slot re-opens)
#           and reverts confirmation_mode to human (fail-closed)
#
#   S5 (ADR-0162 §2/§4, epic #494) — the agent-mediated notch. Rides the same
#   SCHEDULE_POLL_INTERVAL cadence the S4 sweep uses (no calendar of its own).
#   T68.37  Kai creates an agent and designates it the scheduling front desk
#   T68.38  Kai switches confirmation_mode to "agent"
#   T68.39  Sam's hold (no explicit policy) is never agent-confirmed —
#           OQ7's fail-closed answer_only default
#   T68.40  Sam can still message the hold — the agent-mediated Q&A thread
#   T68.41  Kai grants Sam confirm_within_policy; Sam's next hold on a clear
#           slot gets agent-confirmed, attributed to the agent
#   T68.42  Demand-a-human: escalating a hold makes it immune to the agent
#           sweep even under confirm_within_policy; Kai then confirms by hand
#   T68.43  Revoking the agent's schedule grant reverts confirmation_mode to
#           human the next time the sweep touches a pending hold (fail-closed)
#
# The S4 block needs the gateway under test started with a short
# SCHEDULE_POLL_INTERVAL (e.g. SCHEDULE_POLL_INTERVAL=2s), same convention as
# NOTIFIER_POLL_INTERVAL=200ms for the notifier — otherwise the poll waits
# below will simply time out against the production ~15-minute cadence.
#
# Deterministic re-run: schedule tables are cleared for c0 at chapter start
# (booking spine data is chapter-local, unlike the billing ledger).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 68 — Schedule spine: availability + booking (ADR-0162) ==="

KAI_TOKEN=$(acquire_token kai)   # bookee
SAM_TOKEN=$(acquire_token sam)   # booker
NOOR_TOKEN=$(acquire_token noor) # stranger
COLLECTIVE="c0"

get()    { curl -s --max-time 5 -H "Authorization: Bearer $1" "$2"; }
post()   { curl -s --max-time 5 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "$3" "$2"; }
put()    { curl -s --max-time 5 -X PUT -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "$3" "$2"; }
post_st(){ curl -s -o /dev/null -w '%{http_code}' --max-time 5 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' ${3:+-d "$3"} "$2"; }
get_st() { curl -s -o /dev/null -w '%{http_code}' --max-time 5 -H "Authorization: Bearer $1" "$2"; }
# No-auth variants for the public token-gated feed (the token IS the auth —
# no bearer header at all, matching how a real calendar client fetches it).
get_noauth()    { curl -s --max-time 5 "$1"; }
get_noauth_st() { curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$1"; }
del()    { curl -s --max-time 5 -X DELETE -H "Authorization: Bearer $1" "$2"; }

# schedule_open_slot_count <token> <slots_url> — poll_until predicate: prints
# the number of open slots on OPEN_DATE right now.
schedule_open_slot_count() {
  local token="$1" url="$2"
  get "$token" "$url" | python3 -c "import json,sys; print(len(json.load(sys.stdin)))"
}

# booking_status <token> <booking_url> — poll_until predicate: prints one
# booking's current status.
booking_status() {
  local token="$1" url="$2"
  get "$token" "$url" | python3 -c "import json,sys; print(json.load(sys.stdin).get('status',''))"
}

# schedule_mode_now <token> <availability_url> — poll_until predicate: prints
# the caller's current confirmation_mode.
schedule_mode_now() {
  local token="$1" url="$2"
  get "$token" "$url" | python3 -c "import json,sys; print(json.load(sys.stdin).get('settings',{}).get('confirmation_mode',''))"
}

KAI_ID=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/partners/kai/profile?collective_id=$COLLECTIVE" \
  | python3 -c "import json,sys; print(json.load(sys.stdin).get('partner_id',''))")
[ -n "$KAI_ID" ] || { echo "FATAL: could not resolve kai's partner_id"; exit 1; }
SAM_ID=$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/partners/sam/profile?collective_id=$COLLECTIVE" \
  | python3 -c "import json,sys; print(json.load(sys.stdin).get('partner_id',''))")
[ -n "$SAM_ID" ] || { echo "FATAL: could not resolve sam's partner_id"; exit 1; }

# ---- deterministic re-run: clear c0 schedule data ---------------------------
psql_exec -c "DELETE FROM booking_messages;
              DELETE FROM schedule_agent_relationship_policies;
              DELETE FROM schedule_events;
              DELETE FROM schedule_feed_tokens;
              DELETE FROM bookings;
              DELETE FROM availability_windows;
              DELETE FROM availability_exceptions;
              DELETE FROM schedule_settings;
              DELETE FROM agents WHERE name = 'e2e-c68-frontdesk';
              DELETE FROM notifications WHERE notification_type LIKE 'booking_%';" >/dev/null 2>&1 || true

# Dates: an open day ~7 days out and a blocked day one week later (same
# weekday, so one weekly window covers both). Weekday uses the Go convention
# the API expects (0=Sunday .. 6=Saturday).
OPEN_DATE=$(python3 -c "import datetime; print((datetime.date.today()+datetime.timedelta(days=7)).isoformat())")
BLOCK_DATE=$(python3 -c "import datetime; print((datetime.date.today()+datetime.timedelta(days=14)).isoformat())")
OPEN_NEXT=$(python3 -c "import datetime; print((datetime.date.today()+datetime.timedelta(days=8)).isoformat())")
BLOCK_NEXT=$(python3 -c "import datetime; print((datetime.date.today()+datetime.timedelta(days=15)).isoformat())")
GO_WEEKDAY=$(python3 -c "import datetime; print(((datetime.date.today()+datetime.timedelta(days=7)).weekday()+1)%7)")

SLOTS_URL="$GATEWAY_URL/v1/schedule/partners/$KAI_ID/slots"
NOTIF_URL="$GATEWAY_URL/v1/notifications"

# ---- T68.01 settings --------------------------------------------------------
step "T68.01" "Bookee sets a 60-minute slot duration"
RESP=$(put "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/settings" '{"slot_duration_minutes":60,"confirmation_mode":"human"}')
assert_eq "ok" "$(jpath "$RESP" "['status']")"

# ---- T68.02 weekly window ---------------------------------------------------
step "T68.02" "Bookee creates a weekly 09:00-12:00 UTC window"
RESP=$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/availability/windows" \
  "{\"weekday\":$GO_WEEKDAY,\"start_time\":\"09:00\",\"end_time\":\"12:00\",\"timezone\":\"UTC\"}")
WINDOW_ID=$(jpath "$RESP" "['window_id']" 2>/dev/null)
assert_nonempty "$WINDOW_ID"

# ---- T68.03 block exception -------------------------------------------------
step "T68.03" "Bookee blocks the same weekday one week later"
RESP=$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/availability/exceptions" \
  "{\"start_date\":\"$BLOCK_DATE\",\"end_date\":\"$BLOCK_DATE\",\"kind\":\"block\",\"note\":\"out of office\"}")
EXCEPTION_ID=$(jpath "$RESP" "['exception_id']" 2>/dev/null)
assert_nonempty "$EXCEPTION_ID"

# ---- T68.04 slots computed --------------------------------------------------
step "T68.04" "Booker sees 3 discrete hourly slots on the open day"
SLOTS=$(get "$SAM_TOKEN" "$SLOTS_URL?from=$OPEN_DATE&to=$OPEN_NEXT")
assert_eq "3" "$(jpython "$SLOTS" "len(d)")"

# ---- T68.05 blocked day -----------------------------------------------------
step "T68.05" "Blocked day computes to zero slots"
SLOTS=$(get "$SAM_TOKEN" "$SLOTS_URL?from=$BLOCK_DATE&to=$BLOCK_NEXT")
assert_eq "0" "$(jpython "$SLOTS" "len(d)")"

# ---- T68.06 pagination ------------------------------------------------------
step "T68.06" "Slot list paginates with an RFC 8288 Link header"
LINK=$(curl -s --max-time 5 -D - -o /dev/null -H "Authorization: Bearer $SAM_TOKEN" \
  "$SLOTS_URL?from=$OPEN_DATE&to=$OPEN_NEXT&limit=2" | grep -i '^link:' | tr -d '\r')
if echo "$LINK" | grep -q 'rel="next"' && echo "$LINK" | grep -q 'offset=2'; then
  pass
else
  fail "Link header: $LINK"
fi

# ---- T68.07 hold ------------------------------------------------------------
step "T68.07" "Booker creates a hold on the 09:00 slot with a markdown purpose"
PURPOSE="Kick-off sync\n\n- roadmap questions\n- next steps"
RESP=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings" \
  "{\"bookee_partner_id\":\"$KAI_ID\",\"starts_at\":\"${OPEN_DATE}T09:00:00Z\",\"ends_at\":\"${OPEN_DATE}T10:00:00Z\",\"purpose\":\"$PURPOSE\"}")
BOOKING_ID=$(jpath "$RESP" "['booking_id']" 2>/dev/null)
if [ -n "$BOOKING_ID" ] && [ "$(jpath "$RESP" "['booking_status']")" = "hold" ]; then
  pass
else
  fail "response: $RESP"
fi

# ---- T68.08 off-grid rejected -----------------------------------------------
step "T68.08" "Off-grid 09:30 request is rejected with 409"
ST=$(post_st "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings" \
  "{\"bookee_partner_id\":\"$KAI_ID\",\"starts_at\":\"${OPEN_DATE}T09:30:00Z\",\"ends_at\":\"${OPEN_DATE}T10:30:00Z\",\"purpose\":\"off grid\"}")
assert_eq "409" "$ST"

# ---- T68.09 double-book rejected ----------------------------------------------
step "T68.09" "Double-booking the held slot is rejected with 409"
ST=$(post_st "$NOOR_TOKEN" "$GATEWAY_URL/v1/bookings" \
  "{\"bookee_partner_id\":\"$KAI_ID\",\"starts_at\":\"${OPEN_DATE}T09:00:00Z\",\"ends_at\":\"${OPEN_DATE}T10:00:00Z\",\"purpose\":\"clash attempt\"}")
assert_eq "409" "$ST"

# ---- T68.10 inbox -------------------------------------------------------------
step "T68.10" "Hold lands in the bookee's inbox with the purpose preview"
FOUND=$(poll_until 10 "True" notif_present "$KAI_TOKEN" "$NOTIF_URL" "$BOOKING_ID" booking_hold)
if [ "$FOUND" = "True" ]; then
  PREVIEW=$(select_notif_field "$(get "$KAI_TOKEN" "$NOTIF_URL")" "$BOOKING_ID" booking_hold preview)
  case "$PREVIEW" in
    *Kick-off*) pass ;;
    *) fail "preview lost the purpose: '$PREVIEW'" ;;
  esac
else
  fail "no booking_hold notification for $BOOKING_ID"
fi

# ---- T68.11 stranger 404 -------------------------------------------------------
step "T68.11" "Stranger gets 404 on the booking (silent denial)"
assert_eq "404" "$(get_st "$NOOR_TOKEN" "$GATEWAY_URL/v1/bookings/$BOOKING_ID")"

# ---- T68.12 booker cannot confirm ---------------------------------------------
step "T68.12" "Booker cannot confirm their own hold (403)"
assert_eq "403" "$(post_st "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$BOOKING_ID/confirm")"

# ---- T68.13 bookee confirms ----------------------------------------------------
step "T68.13" "Bookee confirms the hold"
RESP=$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/bookings/$BOOKING_ID/confirm" "")
assert_eq "confirmed" "$(jpath "$RESP" "['booking_status']" 2>/dev/null)"

# ---- T68.14 booker notified ----------------------------------------------------
step "T68.14" "Booker is notified of the confirmation"
FOUND=$(poll_until 10 "True" notif_present "$SAM_TOKEN" "$NOTIF_URL" "$BOOKING_ID" booking_confirmed)
assert_eq "True" "$FOUND"

# ---- T68.15 slot consumed ------------------------------------------------------
step "T68.15" "Confirmed slot is gone from the listing (2 remain)"
SLOTS=$(get "$SAM_TOKEN" "$SLOTS_URL?from=$OPEN_DATE&to=$OPEN_NEXT")
assert_eq "2" "$(jpython "$SLOTS" "len(d)")"

# ---- T68.16 cancel -------------------------------------------------------------
step "T68.16" "Booker cancels the confirmed booking"
RESP=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$BOOKING_ID/cancel" "")
assert_eq "cancelled" "$(jpath "$RESP" "['booking_status']" 2>/dev/null)"

# ---- T68.17 bookee notified -----------------------------------------------------
step "T68.17" "Bookee is notified of the cancellation"
FOUND=$(poll_until 10 "True" notif_present "$KAI_TOKEN" "$NOTIF_URL" "$BOOKING_ID" booking_cancelled)
assert_eq "True" "$FOUND"

# ---- T68.18 slot freed ----------------------------------------------------------
step "T68.18" "Cancelled slot frees up again (3 slots)"
SLOTS=$(get "$SAM_TOKEN" "$SLOTS_URL?from=$OPEN_DATE&to=$OPEN_NEXT")
assert_eq "3" "$(jpython "$SLOTS" "len(d)")"

# ---- web-tier wiring smoke (ADR-0162 S2) -----------------------------------------
# Optional, mirroring chapter 47: if a web instance is reachable, prove the new
# routes are actually mounted behind requireAuth (unauthenticated → a login
# redirect, never a 404/500) without driving a full browser OIDC session.
# Skipped when WEB_URL is unset/unreachable.
if [ -n "${WEB_URL:-}" ] && curl -s --max-time 3 -o /dev/null "$WEB_URL/health" 2>/dev/null; then
  step "T68.19" "Web: the Profile Availability tab route is wired (unauth → login redirect)"
  WSTAT=$(curl -s --max-time 5 -o /dev/null -w '%{http_code}' "$WEB_URL/profile?tab=availability")
  if [ "$WSTAT" = "302" ] || [ "$WSTAT" = "303" ]; then pass; else fail "expected a login redirect from /profile, got $WSTAT"; fi

  step "T68.20" "Web: the booking flow route is wired (unauth → login redirect)"
  WSTAT=$(curl -s --max-time 5 -o /dev/null -w '%{http_code}' "$WEB_URL/people/kai/book")
  if [ "$WSTAT" = "302" ] || [ "$WSTAT" = "303" ]; then pass; else fail "expected a login redirect from /people/kai/book, got $WSTAT"; fi

  step "T68.21" "Web: the booking detail route is wired (unauth → login redirect)"
  WSTAT=$(curl -s --max-time 5 -o /dev/null -w '%{http_code}' "$WEB_URL/bookings/$BOOKING_ID")
  if [ "$WSTAT" = "302" ] || [ "$WSTAT" = "303" ]; then pass; else fail "expected a login redirect from /bookings/{id}, got $WSTAT"; fi

  step "T68.22" "Web: a schedule write route is wired (unauth → login redirect)"
  WSTAT=$(curl -s --max-time 5 -o /dev/null -w '%{http_code}' -X POST "$WEB_URL/schedule/windows")
  if [ "$WSTAT" = "302" ] || [ "$WSTAT" = "303" ]; then pass; else fail "expected a login redirect from POST /schedule/windows, got $WSTAT"; fi
fi

# ---- T68.23 second booking, held+confirmed, for the ICS/feed steps ---------------
step "T68.23" "Second hold (10:00 slot) is created and confirmed — feed/download fixture"
RESP=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings" \
  "{\"bookee_partner_id\":\"$KAI_ID\",\"starts_at\":\"${OPEN_DATE}T10:00:00Z\",\"ends_at\":\"${OPEN_DATE}T11:00:00Z\",\"purpose\":\"Second booking for ICS\"}")
BOOKING_ID2=$(jpath "$RESP" "['booking_id']" 2>/dev/null)
if [ -n "$BOOKING_ID2" ]; then
  RESP=$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/bookings/$BOOKING_ID2/confirm" "")
  assert_eq "confirmed" "$(jpath "$RESP" "['booking_status']" 2>/dev/null)"
else
  fail "could not create second booking: $RESP"
fi

# ---- T68.24 feed token created -----------------------------------------------------
# The feed_url the API returns is host-qualified for the unified public host
# (WEB_PUBLIC_URL/GATEWAY_PUBLIC_URL, identical in prod behind Caddy — see
# ADR-0162 §6). Local dev runs gateway and web on separate bare ports with no
# reverse proxy in front, so this chapter fetches the feed via $GATEWAY_URL
# directly (using the raw token, exactly as prod's Caddy would route
# /schedule/feed/* to the gateway) rather than following feed_url verbatim.
# The raw token never leaves this variable scope for anything but building
# that request — it is deliberately not echoed anywhere, even on failure.
step "T68.24" "Bookee creates a feed token"
RESP=$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/feed-token" "")
FEED_URL_1=$(jpath "$RESP" "['feed_url']" 2>/dev/null)
TOKEN_1=$(jpath "$RESP" "['token']" 2>/dev/null)
if [ -n "$FEED_URL_1" ] && [ -n "$TOKEN_1" ] && echo "$FEED_URL_1" | grep -q "/schedule/feed/"; then
  pass
else
  fail "feed-token create returned no feed_url/token"
fi
FEED_FETCH_1="$GATEWAY_URL/schedule/feed/$TOKEN_1.ics"

# ---- T68.25 feed contains the confirmed booking ------------------------------------
step "T68.25" "Feed with a valid token contains the confirmed VEVENT"
FEED_BODY=$(get_noauth "$FEED_FETCH_1")
if echo "$FEED_BODY" | grep -q "UID:booking-$BOOKING_ID2@" && echo "$FEED_BODY" | grep -q "STATUS:CONFIRMED"; then
  pass
else
  fail "confirmed booking not found in feed (body omitted — may carry the token URL)"
fi

# ---- T68.26 feed contains the earlier cancelled booking ----------------------------
step "T68.26" "Feed also contains the earlier cancelled booking as STATUS:CANCELLED"
if echo "$FEED_BODY" | grep -q "UID:booking-$BOOKING_ID@" && echo "$FEED_BODY" | grep -q "STATUS:CANCELLED"; then
  pass
else
  fail "cancelled booking missing or not marked STATUS:CANCELLED"
fi

# ---- T68.27 rotate revokes the old URL immediately ---------------------------------
step "T68.27" "Rotating the token immediately 404s the old feed URL"
RESP=$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/feed-token/rotate" "")
FEED_URL_2=$(jpath "$RESP" "['feed_url']" 2>/dev/null)
TOKEN_2=$(jpath "$RESP" "['token']" 2>/dev/null)
FEED_FETCH_2="$GATEWAY_URL/schedule/feed/$TOKEN_2.ics"
OLD_STATUS=$(get_noauth_st "$FEED_FETCH_1")
assert_eq "404" "$OLD_STATUS"

# ---- T68.28 new token's feed URL works ---------------------------------------------
step "T68.28" "The new token's feed URL works"
if [ -n "$FEED_URL_2" ] && [ "$(get_noauth_st "$FEED_FETCH_2")" = "200" ]; then
  pass
else
  fail "new feed URL did not return 200"
fi

# ---- T68.29 per-booking download: booker/bookee OK, stranger 404 ------------------
step "T68.29" "Per-booking .ics download works for booker and bookee, 404s for a stranger"
ST_BOOKER=$(get_st "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$BOOKING_ID2/ics")
ST_BOOKEE=$(get_st "$KAI_TOKEN" "$GATEWAY_URL/v1/bookings/$BOOKING_ID2/ics")
ST_STRANGER=$(get_st "$NOOR_TOKEN" "$GATEWAY_URL/v1/bookings/$BOOKING_ID2/ics")
if [ "$ST_BOOKER" = "200" ] && [ "$ST_BOOKEE" = "200" ] && [ "$ST_STRANGER" = "404" ]; then
  pass
else
  fail "booker=$ST_BOOKER bookee=$ST_BOOKEE stranger=$ST_STRANGER"
fi

# ---- T68.30 clear the feed fixture booking -----------------------------------------
# BOOKING_ID2 (10:00, confirmed) was only needed as feed/download content above.
# Cancel it so the adapter block below starts from the same 3-open-slot grid the
# S1 steps established (09:00/10:00/11:00) — its slot maths depend on that.
step "T68.30" "Booker cancels the ICS fixture booking — grid back to 3 open slots"
RESP=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$BOOKING_ID2/cancel" "")
assert_eq "cancelled" "$(jpath "$RESP" "['booking_status']" 2>/dev/null)"

# ---- S4: inbound calendar adapters + auto-confirm (ADR-0162 §6, epic #494) ------
# A stub iCal server (a fixture .ics file over plain HTTP — the same
# "adapter double" shape other e2e chapters use for external systems) stands
# in for Google/Outlook: kai's secret feed URL points at it.
STUB_DIR=$(mktemp -d)
STUB_PORT=$(python3 -c "import socket; s=socket.socket(); s.bind(('127.0.0.1',0)); print(s.getsockname()[1]); s.close()")
STUB_ICS="$STUB_DIR/feed.ics"

write_stub_feed() {
  # $1 = event start (RFC3339 Z), $2 = event end (RFC3339 Z)
  cat > "$STUB_ICS" <<EOF
BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VEVENT
UID:e2e-c68-busy@example.com
DTSTART:${1//[-:]/}
DTEND:${2//[-:]/}
STATUS:CONFIRMED
END:VEVENT
END:VCALENDAR
EOF
}

# The third hourly slot on OPEN_DATE (11:00-12:00) is the initial busy event —
# leaves the first two (09:00-10:00, 10:00-11:00) free for the auto-confirm
# steps below.
write_stub_feed "${OPEN_DATE}T11:00:00Z" "${OPEN_DATE}T12:00:00Z"

( cd "$STUB_DIR" && python3 -m http.server "$STUB_PORT" --bind 127.0.0.1 >/dev/null 2>&1 & echo $! > "$STUB_DIR/pid" )
STUB_PID=$(cat "$STUB_DIR/pid")
trap 'kill "$STUB_PID" >/dev/null 2>&1 || true; rm -rf "$STUB_DIR"' EXIT
FEED_URL="http://127.0.0.1:$STUB_PORT/feed.ics"
# Give the stub a moment to start accepting connections.
for _ in 1 2 3 4 5; do curl -s --max-time 1 -o /dev/null "$FEED_URL" && break; sleep 0.3; done

KAI_WS=$(jpython "$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/kai?collective_id=$COLLECTIVE")" \
  "d.get('workspace_id','') or d.get('id','')")

# ---- T68.31 connect + test probe ---------------------------------------------
step "T68.31" "Bookee connects an iCal integration; test probe counts 1 event"
RESP=$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/integrations" \
  "{\"owner_scope\":\"partner\",\"workspace_id\":\"$KAI_WS\",\"kind\":\"ical\",\"enabled_spines\":[\"schedule\"],\"display_name\":\"e2e-c68-ical\",\"credentials\":{\"feed_url\":\"$FEED_URL\"}}")
ICAL_ID=$(jpath "$RESP" "['id']" 2>/dev/null)
if [ -n "$ICAL_ID" ]; then
  TEST_RESP=$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$ICAL_ID/test" "")
  case "$(jpath "$TEST_RESP" "['detail']" 2>/dev/null)" in
    *"1 event"*) pass ;;
    *) fail "test probe: $TEST_RESP" ;;
  esac
else
  fail "create response: $RESP"
fi

# ---- T68.32 poll blocks the slot ----------------------------------------------
step "T68.32" "Poll lands: the fed-in busy interval blocks the 11:00 slot (2 slots remain)"
COUNT=$(poll_until 30 "2" schedule_open_slot_count "$SAM_TOKEN" "$SLOTS_URL?from=$OPEN_DATE&to=$OPEN_NEXT")
assert_eq "2" "$COUNT"

# ---- T68.33 auto-confirm now selectable ---------------------------------------
step "T68.33" "Auto-confirm is now selectable (a calendar is connected)"
RESP=$(put "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/settings" '{"slot_duration_minutes":60,"confirmation_mode":"auto"}')
assert_eq "ok" "$(jpath "$RESP" "['status']" 2>/dev/null)"

# ---- T68.34 auto-confirm on a clear slot --------------------------------------
step "T68.34" "A hold on a clear slot (10:00) gets auto-confirmed by the next poll"
RESP=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings" \
  "{\"bookee_partner_id\":\"$KAI_ID\",\"starts_at\":\"${OPEN_DATE}T10:00:00Z\",\"ends_at\":\"${OPEN_DATE}T11:00:00Z\",\"purpose\":\"auto-confirm me\"}")
AUTO_BOOKING_ID=$(jpath "$RESP" "['booking_id']" 2>/dev/null)
assert_nonempty "$AUTO_BOOKING_ID"
STATUS=$(poll_until 30 "confirmed" booking_status "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$AUTO_BOOKING_ID")
assert_eq "confirmed" "$STATUS"

# ---- T68.35 race -> visible decline --------------------------------------------
step "T68.35" "A hold that a later poll finds colliding gets declined automatically"
# The hold must still be pending when a poll has read the colliding feed. In
# "auto" mode a poll landing between the request and the feed rewrite would
# confirm it first, so hold in "human" mode and switch back once it has landed.
put "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/settings" '{"slot_duration_minutes":60,"confirmation_mode":"human"}' >/dev/null
RESP=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings" \
  "{\"bookee_partner_id\":\"$KAI_ID\",\"starts_at\":\"${OPEN_DATE}T09:00:00Z\",\"ends_at\":\"${OPEN_DATE}T10:00:00Z\",\"purpose\":\"about to collide\"}")
RACE_BOOKING_ID=$(jpath "$RESP" "['booking_id']" 2>/dev/null)
assert_nonempty "$RACE_BOOKING_ID"
# Rewrite the feed AFTER the hold exists — the calendar changing under a pending
# hold, the staleness ADR-0162 §1 accepts and converts into a decline.
write_stub_feed "${OPEN_DATE}T09:00:00Z" "${OPEN_DATE}T10:00:00Z"
poll_until 30 "1" psql_count "external_busy_intervals WHERE partner_id = '$KAI_ID' AND starts_at = '${OPEN_DATE}T09:00:00Z'" >/dev/null
put "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/settings" '{"slot_duration_minutes":60,"confirmation_mode":"auto"}' >/dev/null
STATUS=$(poll_until 30 "declined" booking_status "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$RACE_BOOKING_ID")
assert_eq "declined" "$STATUS"

# ---- T68.36 disconnect purges + reverts ---------------------------------------
step "T68.36" "Disconnecting purges busy intervals and reverts confirmation_mode to human"
DEL_RESP=$(del "$KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$ICAL_ID")
if [ "$(jpath "$DEL_RESP" "['status']" 2>/dev/null)" != "ok" ]; then
  fail "delete response: $DEL_RESP"
else
  MODE=$(jpath "$(get "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/availability")" "['settings']['confirmation_mode']" 2>/dev/null)
  # 2 open slots expected: 09:00 (declined — never busy) and 11:00 (its
  # external-busy interval is now purged); 10:00 stays consumed — it's a real
  # CONFIRMED booking, not calendar-derived busyness, so disconnect must not
  # touch it.
  SLOT_COUNT=$(poll_until 10 "2" schedule_open_slot_count "$SAM_TOKEN" "$SLOTS_URL?from=$OPEN_DATE&to=$OPEN_NEXT")
  if [ "$MODE" = "human" ] && [ "$SLOT_COUNT" = "2" ]; then
    pass
  else
    fail "confirmation_mode=$MODE (want human), open slots=$SLOT_COUNT (want 2)"
  fi
fi

kill "$STUB_PID" >/dev/null 2>&1 || true
trap - EXIT
rm -rf "$STUB_DIR"

# ---- S5: the agent-mediated notch (ADR-0162 §2/§4, epic #494 S5) ----------------
# Fresh dates so this block's holds never collide with the S1/S4 fixtures
# above: 3/4 weeks past OPEN_DATE, same weekday (the weekly window recurs),
# clear of the one-off BLOCK_DATE exception.
AGENT_DATE=$(python3 -c "import datetime; print((datetime.date.today()+datetime.timedelta(days=21)).isoformat())")
AGENT_DATE2=$(python3 -c "import datetime; print((datetime.date.today()+datetime.timedelta(days=28)).isoformat())")

# poll_until predicate: prints one booking's escalated_to_human flag.
booking_escalated() {
  local token="$1" url="$2"
  get "$token" "$url" | python3 -c "import json,sys; print(json.load(sys.stdin).get('escalated_to_human', False))"
}

# ---- T68.37 designate the front desk -------------------------------------------
step "T68.37" "Kai creates an agent and designates it the scheduling front desk"
RESP=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/kai/agents" '{"name":"e2e-c68-frontdesk","classification":"assistant"}')
FRONTDESK_ID=$(jpath "$RESP" "['agent_id']" 2>/dev/null)
if [ -n "$FRONTDESK_ID" ]; then
  GRANT=$(put "$KAI_TOKEN" "$GATEWAY_URL/v1/agents/$FRONTDESK_ID/schedule-grant" '{"granted":true}')
  assert_eq "ok" "$(jpath "$GRANT" "['status']" 2>/dev/null)"
else
  fail "agent create response: $RESP"
fi

# ---- T68.38 switch the dial to agent -------------------------------------------
step "T68.38" "Kai switches confirmation_mode to agent"
RESP=$(put "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/settings" '{"slot_duration_minutes":60,"confirmation_mode":"agent"}')
assert_eq "ok" "$(jpath "$RESP" "['status']" 2>/dev/null)"

# ---- T68.39 fail-closed default: no policy -> never agent-confirmed -----------
step "T68.39" "Sam's hold (no explicit policy) is never agent-confirmed — fail-closed default"
RESP=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings" \
  "{\"bookee_partner_id\":\"$KAI_ID\",\"starts_at\":\"${AGENT_DATE}T09:00:00Z\",\"ends_at\":\"${AGENT_DATE}T10:00:00Z\",\"purpose\":\"Default policy check\"}")
DEFAULT_BOOKING_ID=$(jpath "$RESP" "['booking_id']" 2>/dev/null)
assert_nonempty "$DEFAULT_BOOKING_ID"
# Give the sweep several ticks to (not) act, then assert it's still a hold.
sleep 6
STATUS=$(booking_status "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$DEFAULT_BOOKING_ID")
assert_eq "hold" "$STATUS"

# ---- T68.40 agent-mediated Q&A thread ------------------------------------------
step "T68.40" "Sam can message the hold — the agent-mediated Q&A thread"
MSG=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$DEFAULT_BOOKING_ID/messages" '{"body":"What should I prep?"}')
if [ "$(jpath "$MSG" "['status']" 2>/dev/null)" = "ok" ]; then
  THREAD=$(get "$KAI_TOKEN" "$GATEWAY_URL/v1/bookings/$DEFAULT_BOOKING_ID/messages")
  case "$(jpython "$THREAD" "d[0].get('body','') if d else ''")" in
    "What should I prep?") pass ;;
    *) fail "thread: $THREAD" ;;
  esac
else
  fail "message post: $MSG"
fi

# ---- T68.41 confirm-within-policy ------------------------------------------------
step "T68.41" "Granting Sam confirm_within_policy: the next clear hold is agent-confirmed"
POLICY=$(put "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/agent-policies" \
  "{\"booker_partner_id\":\"$SAM_ID\",\"level\":\"confirm_within_policy\"}")
if [ "$(jpath "$POLICY" "['status']" 2>/dev/null)" = "ok" ]; then
  RESP=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings" \
    "{\"bookee_partner_id\":\"$KAI_ID\",\"starts_at\":\"${AGENT_DATE}T10:00:00Z\",\"ends_at\":\"${AGENT_DATE}T11:00:00Z\",\"purpose\":\"Confirm within policy\"}")
  POLICY_BOOKING_ID=$(jpath "$RESP" "['booking_id']" 2>/dev/null)
  assert_nonempty "$POLICY_BOOKING_ID"
  STATUS=$(poll_until 30 "confirmed" booking_status "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$POLICY_BOOKING_ID")
  BOOKING=$(get "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$POLICY_BOOKING_ID")
  CONFIRMED_BY=$(jpath "$BOOKING" "['confirmed_by_agent_id']" 2>/dev/null)
  if [ "$STATUS" = "confirmed" ] && [ "$CONFIRMED_BY" = "$FRONTDESK_ID" ]; then
    pass
  else
    fail "status=$STATUS confirmed_by_agent_id=$CONFIRMED_BY, want confirmed/$FRONTDESK_ID"
  fi
else
  fail "policy upsert: $POLICY"
fi

# ---- T68.42 demand a human -------------------------------------------------------
step "T68.42" "Escalating a hold makes it immune to the agent sweep; Kai then confirms by hand"
RESP=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings" \
  "{\"bookee_partner_id\":\"$KAI_ID\",\"starts_at\":\"${AGENT_DATE}T11:00:00Z\",\"ends_at\":\"${AGENT_DATE}T12:00:00Z\",\"purpose\":\"Escalate me\"}")
ESCALATE_BOOKING_ID=$(jpath "$RESP" "['booking_id']" 2>/dev/null)
assert_nonempty "$ESCALATE_BOOKING_ID"
ESC=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$ESCALATE_BOOKING_ID/escalate" "")
if [ "$(jpath "$ESC" "['status']" 2>/dev/null)" = "ok" ]; then
  ESCALATED=$(booking_escalated "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$ESCALATE_BOOKING_ID")
  # A tick of the sweep must NOT touch this booking despite Sam's confirm_within_policy grant.
  sleep 6
  STATUS=$(booking_status "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings/$ESCALATE_BOOKING_ID")
  if [ "$ESCALATED" = "True" ] && [ "$STATUS" = "hold" ]; then
    RESP=$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/bookings/$ESCALATE_BOOKING_ID/confirm" "")
    FINAL=$(jpath "$RESP" "['booking_status']" 2>/dev/null)
    assert_eq "confirmed" "$FINAL"
  else
    fail "escalated=$ESCALATED status=$STATUS, want True/hold before the human confirm"
  fi
else
  fail "escalate: $ESC"
fi

# ---- T68.43 revoked grant reverts confirmation_mode (fail-closed) ---------------
step "T68.43" "Revoking the agent's schedule grant reverts confirmation_mode to human"
UNGRANT=$(put "$KAI_TOKEN" "$GATEWAY_URL/v1/agents/$FRONTDESK_ID/schedule-grant" '{"granted":false}')
if [ "$(jpath "$UNGRANT" "['status']" 2>/dev/null)" = "ok" ]; then
  RESP=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/bookings" \
    "{\"bookee_partner_id\":\"$KAI_ID\",\"starts_at\":\"${AGENT_DATE2}T09:00:00Z\",\"ends_at\":\"${AGENT_DATE2}T10:00:00Z\",\"purpose\":\"Grant revoked\"}")
  REVOKE_BOOKING_ID=$(jpath "$RESP" "['booking_id']" 2>/dev/null)
  assert_nonempty "$REVOKE_BOOKING_ID"
  MODE=$(poll_until 30 "human" schedule_mode_now "$KAI_TOKEN" "$GATEWAY_URL/v1/schedule/availability")
  assert_eq "human" "$MODE"
else
  fail "ungrant: $UNGRANT"
fi

# ---- cleanup ---------------------------------------------------------------------
psql_exec -c "DELETE FROM booking_messages;
              DELETE FROM schedule_agent_relationship_policies;
              DELETE FROM schedule_events;
              DELETE FROM schedule_feed_tokens;
              DELETE FROM bookings;
              DELETE FROM availability_windows;
              DELETE FROM availability_exceptions;
              DELETE FROM schedule_settings;
              DELETE FROM agents WHERE id = '${FRONTDESK_ID:-00000000-0000-0000-0000-000000000000}';" >/dev/null 2>&1 || true

print_summary
