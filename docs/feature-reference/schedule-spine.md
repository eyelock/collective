# Tutorial 68: The Schedule spine (FR8, ADR-0162)

FR8 says a contractor profile includes **availability**. Before this spine, that was a freetext-shaped enum on a contractor card — "weekday mornings" typed into a box, with nothing concrete to book against. The Schedule spine makes availability and booking first-class spine records, the fourth [ADR-0066](../architecture/adr/0066-integration-adapters-spine-and-adapter-pattern.md) spine after Discuss / Tasks / Store.

The framing principle from [ADR-0162](../architecture/adr/0162-schedule-spine-availability-booking.md):

> **Collective augments the partner's life; it does not host it.** A partner tells Collective the *shape* of their bookable time; their real calendar keeps being their calendar.

The automated twin is [`tests/e2e/68-schedule-spine.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/68-schedule-spine.sh). S1 (schema, contract, booking lifecycle) shipped API-only; this chapter also covers S2, which puts a face on it in `services/web` and completes the FR8 migration seam on contractor cards.

## The model

- **Weekly windows + dated exceptions** (§5) — "Tue/Thu 09:00-12:00" anchored to an IANA timezone (never a UTC offset — DST must follow the person), plus one-off blocks/opens ("out 14-18 Sep"). Full iCalendar recurrence is never stored or evaluated in the spine.
- **Discrete slots, bookee-configurable duration** (OQ1) — the booker picks from a grid of the bookee's configured `slot_duration_minutes`. The grid is enforced at request-validation time, not the schema; `bookings` stores plain `starts_at`/`ends_at`.
- **hold → confirmed | declined | expired | cancelled** (OQ3) — every booking is born a hold. Either party may cancel a hold or a confirmed booking at any time (cancel-only v1; no reschedule transition).
- **Bookings are never naked** (§3) — a required multi-line markdown purpose (house rule: never a single-line field), and an optional polymorphic `source_kind`/`source_id` link to an existing review/consultancy/discussion (the same pairing ADR-0073 gave tasks).
- **Anchor-decides authz** (`schedule_authz.go`, mirrors `ticket_authz.go`) — availability is identity-only (the owning partner, or a `schedule:manage` override); a booking is visible to booker ∪ bookee ∪ source party ∪ `schedule:read` override. Invisible → `404`; visible-but-unwritable → `403` with a plain-language reason.
- **The confirmation dial is per-partner, human by default** (§2) — three notches: `human` (default, a hold lands in the bookee's inbox like a question or review turn), `auto` (S4, earned by a live calendar integration), `agent` (S5, earned by designating a granted agent; per-relationship policy governs how far it can act — see below).

## Setup

```bash
REGISTRY_URL=http://localhost:7101
GATEWAY_URL=http://localhost:7100
for u in kai sam noor; do
  name="$(echo "$u" | tr '[:lower:]' '[:upper:]')_TOKEN"
  eval "$name=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
    -H 'Content-Type: application/x-www-form-urlencoded' \
    -d "grant_type=password&client_id=collective-platform&username=$u&password=dev" \
    | python3 -c 'import json,sys; print(json.load(sys.stdin)["access_token"])')"
done
KAI_ID=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/kai/profile?collective_id=c0" \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["partner_id"])')
```

## T68.01-T68.06: Set availability (bookee = kai)

Kai sets a slot duration, a weekly window, and a dated block exception — the same three writes the Schedule page's Weekly windows / Booking settings tabs drive.

```bash
curl -s -X PUT "$GATEWAY_URL/v1/schedule/settings" -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" -d '{"slot_duration_minutes":60,"confirmation_mode":"human"}'

curl -s -X POST "$GATEWAY_URL/v1/schedule/availability/windows" -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"weekday":2,"start_time":"09:00","end_time":"12:00","timezone":"Europe/London"}'

curl -s -X POST "$GATEWAY_URL/v1/schedule/availability/exceptions" -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"start_date":"2026-08-14","end_date":"2026-08-14","kind":"block","note":"out of office"}'
```

The window's `weekday` is Go's `time.Weekday` convention (0=Sunday..6=Saturday) — the same int the web editor's day `<select>` submits and `weekdayName` renders back.

## T68.07-T68.09: Slots, off-grid, and double-booking

Sam lists Kai's bookable slots — a discrete grid, `windows − exceptions − existing holds/bookings`. Requesting anything off that grid, or the same slot twice, is a `409` — the double-booking check is exact-match against the freshly-recomputed free set, so a stale poll can only cost a decline, never a silent clash.

```bash
curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$GATEWAY_URL/v1/schedule/partners/$KAI_ID/slots?from=2026-08-04&to=2026-08-05"
```

## T68.10-T68.15: Book, land in the inbox, confirm

Sam books the 09:00 slot with a required purpose; the hold lands in Kai's inbox as a `booking_hold` notification (purpose preview, like a review turn); Kai confirms from the booking detail page (or `POST /v1/bookings/{id}/confirm`); Sam is notified of the confirmation.

```bash
BOOKING=$(curl -s -X POST "$GATEWAY_URL/v1/bookings" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"bookee_partner_id":"'"$KAI_ID"'","starts_at":"2026-08-04T09:00:00Z","ends_at":"2026-08-04T10:00:00Z","purpose":"Kick-off sync\n\n- roadmap\n- next steps"}')
BOOKING_ID=$(echo "$BOOKING" | python3 -c 'import json,sys; print(json.load(sys.stdin)["booking_id"])')

curl -s -X POST "$GATEWAY_URL/v1/bookings/$BOOKING_ID/confirm" -H "Authorization: Bearer $KAI_TOKEN"
```

A stranger (Noor) gets a `404` on the booking — invisible, not merely unwritable (ADR-0099 silent denial).

## T68.16-T68.18: Cancel, symmetric

Either party may cancel a confirmed booking at any time; the other party is notified, and the slot frees back up in the listing.

```bash
curl -s -X POST "$GATEWAY_URL/v1/bookings/$BOOKING_ID/cancel" -H "Authorization: Bearer $SAM_TOKEN"
```

## In the web UI (S2)

Schedule page, Weekly windows tab.

![Schedule page, Weekly windows tab](images/schedule-spine-sched-windows.png)

Schedule page, Booking settings tab with slot duration and who confirms a hold.

![Schedule page, Booking settings tab with slot duration and who confirms a hold](images/schedule-spine-sched-settings.png)

Book time page offering slots by day.

![Book time page offering slots by day](images/schedule-spine-book.png)

Booking detail on hold, with confirm, decline, cancel and questions.

![Booking detail on hold, with confirm, decline, cancel and questions](images/schedule-spine-booking.png)

Schedule page, Bookings tab with the calendar feed.

![Schedule page, Bookings tab with the calendar feed](images/schedule-spine-sched-bookings.png)

- **Availability editor** — Profile → **Availability** tab: weekly windows (day/start/end/timezone, IANA timezone picker with a browser-default and a searchable `<datalist>`), dated exceptions (block/open, date range, note), and the slot-duration setting.
- **Booking flow** — from a person's context (`/people/{handle}`), a **Book time** button opens `/people/{handle}/book`: pick a day, pick a computed discrete slot (rendered in the viewer's own browser timezone), write the required markdown purpose, optionally attach an existing review/consultancy/discussion by name (never a UUID).
- **Booking detail** (`/bookings/{id}`) — status, both timestamps, the bookee's configured timezone noted alongside, the purpose, a link to the anchored collaboration if any, and the lifecycle actions the viewer's role allows: confirm/decline for the bookee while a hold, cancel for either party once confirmed.
- **Inbox** — a hold awaiting the bookee's decision surfaces in the home stream (the same unified "everything directed at you" pile questions/reviews/tasks already render into) as a `booking` row, linking to the booking detail page where the decision is made.
- **Contractor cards (FR8 migration seam)** — a card in the rolodex (`/network`) that has been brought on board renders a compact summary of the person's structured weekly windows ("Tue & Thu mornings") instead of the retired freetext/enum `availability` field. The field, its DB column, and every read/write path (`services/registry/contractor_cards_logic.go`, the CLI's `-availability` flag, the rolodex edit form) have been removed entirely, not merely deprecated.

## From the CLI

```bash
collective card list        # no -availability flag any more — see the schedule note below
```

Availability itself has no CLI verb yet in S2 (a follow-on); manage it from the Schedule page or `curl` the gateway endpoints directly (`/v1/schedule/availability`, `/v1/schedule/settings`, `/v1/bookings`).

## What you learned

- **Availability is windows + exceptions, not a freetext box.** Weekly windows anchored to an IANA timezone, plus dated one-off blocks/opens — the schema, the UI, and the slot math only ever see this small shape, never RRULEs.
- **A booking is a hold until the bookee decides.** `hold → confirmed | declined | expired | cancelled`; confirming re-checks the slot is still free, converting a stale race into a decline rather than a silent double-booking.
- **Bookings are never naked.** A required markdown purpose plus an optional collaboration link (`source_kind`/`source_id`) — booking is its own spine record, not a property hung off engagements, but it still composes with the rest of ADR-0073's world when there's a thread behind it.
- **The FR8 migration seam is complete.** The freetext availability enum that used to live on a contractor card is gone; a card that's on board renders the real thing instead.

## Inbound calendar adapters + auto-confirm (S4)

Spines page, Schedule tab.

![Spines page, Schedule tab](images/schedule-spine-spines-schedule.png)

Two read-only, inbound-only adapters make an external calendar authoritative for busy-ness (ADR-0162 §6), each proving a different protocol shape (`domain/schedule.ScheduleAdapter`, `adapters/ical`, `adapters/caldav`):

- **iCal feed** (`adapters/ical`) — a partner pastes their secret iCal URL (Google/Outlook export). A box-wide poll loop (`services/gateway/internal/schedule/calendar_adapters.go`) fetches it on a ~15-minute cadence, expands any RRULE recurrence with `teambition/rrule-go` at the adapter boundary (`adapters/icalutil`), and replaces that partner's `external_busy_intervals` rows transactionally.
- **CalDAV** (`adapters/caldav`) — username + app-specific password, queried with a time-range-filtered `calendar-query` REPORT (RFC 4791) instead of slurping a whole document. The supported path into a *private* iCloud calendar (iCal feeds only reach publicly-shared ones); also covers Fastmail, Nextcloud, self-hosted servers.

Both adapters are proven against the same contract-conformance suite (`adapters/schedule_conformance_test.go`) — the deliberate ADR-0066 two-protocol stress test. Both are honestly read-only: `PublishBooking`/`RetractBooking`/`ListContainers` all return `schedule.ErrUnsupported`.

**Slot math and the confirm re-check both now subtract external busy time** — `computeFreeSlots` already had the seam from S1; `BookingConflict` (the hold→confirm re-check) gained the same `external_busy_intervals` join in S4, so a stale poll converts into a visible decline, never a silent double-booking.

**Auto-confirm** (`schedule_settings.confirmation_mode = 'auto'`) is a capability earned by exposing a live calendar — the web settings form and the gateway's `PUT /v1/schedule/settings` both reject `auto` without one (`partnerIntegrationStore.HasLiveCalendarIntegration`). After each poll writes fresh busy data for a partner, the gateway sweeps that partner's pending holds (`sweepAutoConfirmHolds`), re-running the identical conflict check the human confirm button uses, and confirms or declines each one. A calendar disconnect, or a poll that fails 5 times in a row, flips the partner back to `human` and logs why — fail-closed, never a silent lapse.

Credentials ride the unified integrations surface (ADR-0097): `feed_url` and `app_password` are write-only, never echoed back or logged; `caldav_url`/`caldav_username` are the only non-secret fields. The generic `POST /v1/integrations/{id}/test` special-cases `ical`/`caldav` into a live fetch-and-count probe — "we can see *N* events over the next 60 days" — rather than the generic container-listing probe other adapters use (a calendar has no container concept).

## Agent-mediated confirm (S5)

Schedule page, Agent policy tab.

![Schedule page, Agent policy tab](images/schedule-spine-sched-agent-policy.png)

The dial's middle notch (ADR-0162 §2/§4, OQ7): `confirmation_mode = 'agent'`, selectable only once the partner has designated one of their own agents their scheduling front desk (`agents.schedule_grant`, set via `PUT /v1/agents/{id}/schedule-grant`, owner-only, atomically enforced to ONE agent at a time). Like `auto`, this is fail-closed and capability-by-exposure — no grant, no notch, and losing the grant reverts to `human` the next time the sweep touches a pending hold (`revertModeToHuman`, `services/gateway/internal/schedule/calendar_adapters.go`).

**Policy grain is per-relationship** (`schedule_agent_relationship_policies`, bookee × booker), settled as the first concrete instance of ADR-0160 OQ2's trust-grain question (see the ADR-0162 addendum). Two levels, no global switch:

- **`answer_only`** (the default — a relationship with no explicit row behaves this way) — the agent may reply on the hold's Q&A thread (`booking_messages`, `POST`/`GET /v1/bookings/{id}/messages`); a human still has to click Confirm.
- **`confirm_within_policy`** (`PUT /v1/schedule/agent-policies`, set per requester) — the agent may also issue the confirm itself, but only when the SAME slot re-check the human/auto paths use comes back clear. A colliding slot is left for the human, exactly like an unclear auto-confirm.

An agent-mode sweep (`sweepAgentModeHolds`, `services/gateway/internal/schedule/agent_sweep.go`) rides the same poll-loop cadence S4's auto-confirm sweep uses — agent mode has no calendar dependency of its own, so it doesn't wait on a poll tick to have fresh data, just the cadence itself. A confirm it issues stamps `bookings.confirmed_by_agent_id` — the audit trail (ADR-0168's owner-attributed convention applied here): never silently the partner's own decision.

**"Ask for a human" is a one-way door** (`bookings.escalated_to_human`, `POST /v1/bookings/{id}/escalate`) — available to either party on any live hold. Once set it never reverts for that booking, and the sweep skips escalated holds outright, regardless of the requester's policy level. This is ADR-0162 §2's fail-open invariant made durable: agent mediation is a convenience the bookee offers, never a wall the requester can't get past.

Draft-for-release plumbing (ADR-0160's intern loop) is **not** built yet (`#448` is design-only) — this slice does not invent a parallel draft mechanism; an autonomous agent-authored reply on the Q&A thread is a named gap pending that build, not a shortcut taken here.

## Outbound calendar export (S3)

The reverse direction from S4/S5 above: getting a booking *out* of Collective and into whatever calendar a partner actually lives in, rather than Collective reading theirs. Shipped API-only in S3; the web UI surfacing it (`handleBookingICSDownload`, the Schedule page's Bookings-tab "Calendar feed" block) landed later.

- **Per-booking download** — `GET /v1/bookings/{id}/ics` (`services/gateway/internal/schedule/handlers_ics.go`), a single-VEVENT `.ics`, gated by the same anchor-decides visibility as the booking detail view. The web tier's `GET /bookings/{id}/ics` is a thin proxy (`Content-Disposition: attachment`); there's also an "Add to calendar" link on the booking detail page and on each row of the Bookings tab.
- **Outbound feed** — `GET /schedule/feed/{token}.ics`, deliberately outside `authn.Middleware`: the token IS the credential, hashed before lookup (`hashFeedToken`), a miss and a revoked token both 404 identically (no oracle for "does this token exist"). Serves a partner's confirmed + cancelled bookings over a fixed 60-day horizon (`scheduleFeedHorizonDays`, OQ4); a cancelled booking renders `STATUS:CANCELLED` rather than disappearing from a feed rebuild, avoiding a phantom busy block with no way to tell it was released.
- **Self-serve token management** — `POST /v1/schedule/feed-token` (create-if-none), `POST /v1/schedule/feed-token/rotate` (immediate revoke, OQ5 — no grace period, the old URL 404s on its very next fetch), `GET /v1/schedule/feed-token` (status only). The raw token is returned exactly once, at creation or rotation; the web UI holds it in the server-side session, never in an address, and the next schedule page shows it once in a copy box, the same pattern as workspace PAT creation.
- **The calendar SUMMARY is not the freetext purpose** — it's both parties' resolved display names ("Sam / Kai Collective Meeting", `bookingTitle` in `handlers_schedule_ics.go`, backed by a new `scheduleStore.PartnerDisplayNames`). The purpose still rides `DESCRIPTION` in full; a purpose is often a private note to the other party and makes an unreadable, sometimes awkward calendar-app title.
- **The feed URL resolves on the gateway's own public origin** (`GATEWAY_PUBLIC_URL`), not web's — the feed route lives on gateway's own mux, never proxied through web, so the two need not share an origin (and in split-port local dev, don't).

## What's NOT here yet

- **Google Calendar API / Microsoft Graph adapters** — named follow-ons once feed-poll latency proves to matter (fresher busy data via push, richer event detail).
- **Autonomous agent-authored replies on the Q&A thread** — the `booking_messages` channel and its attribution exist; an agent actually composing a reply rides ADR-0160's intern loop, which hasn't been built (`#448`).
- **Per-partner tuning of the S4/S5 constants** (60-day horizon, ~15-min poll, 72-h hold expiry, 24-h lead time, 5-failure threshold) — hard-coded in v1, a named follow-on.
- **Timer records (ADR-0160's staleness/follow-up signal)** — deferred entirely; only a reserved seat in the design.
