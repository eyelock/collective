# ADR-0162 — Schedule spine: availability + booking (FR8)

**Status:** Accepted
**Implementation:** Building — epic [#494](https://github.com/eyelock/collective/issues/494) sequences five slices; S1 (spine core: schema, contract, booking lifecycle — [#495](https://github.com/eyelock/collective/issues/495)) is landed. Demand and framing in [#313](https://github.com/eyelock/collective/issues/313).
**Date:** 2026-07-05
**Builds on:** ADR-0066 (spine-and-adapter pattern — this is the fourth spine, after Discuss / Tasks / Store), ADR-0072/0073 (unified tasks + the polymorphic `source_kind`/`source_id` link this reuses), ADR-0077 (contractor cards — whose freetext `availability` string is the FR8 seam this spine deepens), ADR-0097 (unified integrations API — where calendar credentials live), ADR-0122 (notification one-model — how holds reach a human), ADR-0135 (external identity resolution), ADR-0099 (visibility rules — the unanchored-booking authz answer)
**Depended on by:** ADR-0160 (intern loop) — its Signal-tier *timers* ("this is going stale") need a clock; §6 reserves them a seat without putting them in v1 scope
**Relates:** make-it-pay — "a booked session is the cleanest billable unit" (#313); this ADR names the hook but does not design billing

---

## Context

FR8 says a contractor profile includes **availability**. Today that is a freetext string on the contractor card (`services/registry/contractor_cards_logic.go`, ADR-0077) — "weekday mornings" typed into a box. Nothing can be booked against it, engagements have no time dimension, and there is nothing concrete to charge a session against.

The Schedule spine is availability + booking as first-class records, following the ADR-0066 spine-and-adapter template. But Schedule differs from Discuss and Tasks in one structural way that shapes everything below: **for conversations and tasks, the spine is the source of truth and external systems mirror it; for calendars, the partner's real life already lives in Google / Apple / Outlook**, including events Collective will never see. A booking is only safe to auto-confirm if you know the *whole* calendar.

The framing principle, which resolves most downstream debates:

> **Collective augments the partner's life; it does not host it.** Partners are not living on the Collective. They tell it the *shape* of their bookable time; their real calendar keeps being their calendar.

## Decision (proposed shape)

### 1. Spine-as-truth for what Collective creates; external calendars authoritative for busy-ness

Availability windows and bookings are Collective-owned spine records (gateway-owned tables, `outbox_id`, tenant-composite FKs, `schedule_bindings` — the standard ADR-0066 anatomy). External calendars are **never** the system of record for a booking — but they are **always** authoritative for whether the person is actually free. The two claims compose through the booking lifecycle:

> **hold → confirmed** (or → declined / expired)

Every booking is born a *hold*. Confirmation re-checks free/busy against whatever external feed exists at that moment, so a stale poll can cost a decline, never a double-booking.

### 2. Confirmation is a dial the bookee sets, not a binary

A per-partner setting governs *who* confirms a hold:

| Notch | Who confirms | Requires |
| --- | --- | --- |
| **Auto** | The system: re-check free/busy, confirm if clear | Partner has granted full calendar visibility ("Collective can see my whole calendar") |
| **Agent-mediated** | The partner's agent, within policy — answering the requester's questions, checking the calendar, drafting or issuing the confirm | An agent with the grant; rides the ADR-0160 notice→propose→release gradient |
| **Human** | The partner, via a hold landing in their inbox like a question or review turn | Nothing — this is the default and the zero-integration path |

Two invariants:

- **Fail-closed, capability-by-exposure.** Auto-confirm is a capability the partner *earns by exposing more* (full visibility), never a default. No integration → same flow, always human. This is the platform's standing access posture applied to time.
- **The requester can always demand a human.** Agent mediation is a convenience the bookee offers, never a wall the requester cannot get past. Fail-open to the human in both directions.

### 3. Bookings are first-class but never naked — time is booked *with purpose*

A booking does **not** require a pre-existing collaboration — "grab 30 minutes" often *precedes* the engagement — so booking is its own spine record, not a property hung off engagements (rejected alternative: booking-as-collaboration-property; smaller v1, but it forecloses the Calendly-style front door and breaks spine symmetry). But it is never a bare block:

- **Required purpose** — a multi-line markdown field (house rule: never a single-line description). The purpose is what the human sees when a hold lands in their inbox; it is the thing they are deciding on.
- **Optional collaboration link** — polymorphic `source_kind`/`source_id` exactly as ADR-0073 gave tasks (paired-null CHECK). A standalone booking can be linked or promoted later, the same capture-lightweight-promote-when-real shape as task drafts and consultancy intents.
- **Authz is anchor-decides** (the `ticket_authz.go` pattern, not coarse permission slugs): a linked booking is visible to the collaboration's parties; an unlinked booking to booker + bookee, under ADR-0099 visibility rules. Invisible → `404`, visible-but-unwritable → `403` with a plain-language reason.

### 4. A booking is always Partner ↔ Partner; agents are the front desk, not the resource

One person's time is the thing being booked. Agents do not have bookable calendars. What agents *do* is mediate the interaction around a booking — answer questions about the purpose, the slot, prep material — so the requester can move forward without waiting on a human, **if the bookee allows it** (§2's middle notch). This is agents-as-proxies applied to scheduling.

ADR-0160's Signal-tier **timers** (scheduled future attention: staleness, follow-ups) ride this spine's *time substrate* but are a **separate record kind**, not bookings — timers are not partner-to-partner and must not be forced into the booking shape. They are a named future consumer (§6), out of v1 scope.

### 5. Availability = weekly windows + dated exceptions; recurrence complexity stays at the boundary

What a partner authors *in Collective* is deliberately small:

- **Weekly windows** — "Tue/Thu 09:00–12:00", each anchored to an IANA timezone (never a UTC offset — DST must follow the person).
- **Dated exceptions** — one-off blocks or opens ("out 14–18 Sep", "extra Saturday on the 20th").

Full iCalendar recurrence (RFC 5545 RRULEs) is **never stored or evaluated in the spine**. External calendars may contain arbitrary recurrence; adapters expand it and hand the spine only **flattened busy intervals over a bounded horizon** (order 60–90 days — exact length is an open question). This kills the RRULE tarpit at the boundary: the schema, the UI, and the authz/billing logic only ever see windows, exceptions, and busy intervals. The augmentation principle is the argument — a partner living a complicated calendar lives it in their calendar app; Collective only needs the bookable silhouette.

Bookable time at any instant = (weekly windows for that weekday, in the partner's timezone) − (dated exception blocks) − (external busy intervals) − (existing holds + confirmed bookings).

### 6. v1 integrations: two non-OAuth adapters that prove the abstraction, targeting providers by use

Provider targets are chosen **by use, not format**: Google Calendar, Apple Calendar, Outlook. The v1 mechanism is deliberately humbler than per-vendor OAuth APIs, and deliberately **two different protocol shapes** so the `ScheduleAdapter` contract is proven the way Slack + GitHub proved the Discuss contract (ADR-0066):

- **iCal feeds, both directions.**
  - *Inbound:* partner pastes their secret iCal URL (Google and Outlook both export one per calendar). A notifier-style poll loop flattens it to busy intervals over the horizon. Read-only; secret-in-URL auth.
  - *Outbound:* Collective publishes a per-partner **token-gated iCal feed** of their confirmed bookings; the partner subscribes in whatever calendar they live in. Bookings appear in their real calendar with zero write access granted.
- **CalDAV (RFC 4791).** Username + app-specific password — no OAuth app registration, no token refresh, no webhook channels. Queries the server (`calendar-query`, time-range filtered to exactly the horizon) instead of slurping a document. This is the *supported* third-party path into **private Apple/iCloud calendars** (iCal feeds only reach publicly-shared iCloud calendars), and also covers Fastmail, Nextcloud, and self-hosted servers. Read-write capable; used **read-only** in v1.

- **Per-booking "Add to calendar" (.ics download).** A one-off export on the booking detail page — the same ICS generation the outbound feed needs, serving two people the feed doesn't: the partner who never set up any integration, and the **requester**, who booked someone else's time and wants it in their own calendar. The feed is "my bookings, continuously"; the download is "this booking, into whichever calendar I'm standing in", day one, zero infrastructure.

Between them, all three named providers are reachable without a single OAuth flow, and Collective never asks for calendar **write** access — which matters for §2's trust posture: "Collective can *see* my calendar" is a materially easier grant than "can write to it."

**Rejected: one-off inbound import** (uploading an .ics file as a busy snapshot). It looks symmetric with the download but is a trap: it is stale the moment it is uploaded, and stale busy data silently blocks slots that are actually free, with no feed to correct it. The augmentation principle answers it — live feed if you want Collective to know your busy-ness, the human-confirm notch if you don't; and the one legitimate one-off import (holidays / blocked periods) is exactly what §5's dated exceptions are for, authored directly.

**Named follow-ons, ordered by use, all implementing the same contract (additive, not rework):** Google Calendar API adapter, Microsoft Graph adapter — pure fidelity upgrades (fresher busy data via push, richer event detail) once feed-poll latency proves to matter. **Optional v1.5:** iMIP (RFC 6047) — confirmed bookings sent as ICS invites over the *existing* email adapter, landing as real calendar invites in any mail client; a third face of the same spine event, riding infrastructure that already exists.

**S3 shipped surface** (ICS out — the per-booking download and the outbound feed, API-only pending S2's web templates):

- `GET /v1/bookings/{id}/ics` — single-VEVENT download, gated by the same anchor-decides visibility as the booking detail view (booker or bookee, never a third party).
- `GET /schedule/feed/{token}.ics` — public, token-gated multi-VEVENT feed of a partner's confirmed + cancelled bookings over the fixed 60-day horizon (`scheduleFeedHorizonDays`, OQ4). Not under `/v1/`; the token is the only credential, hashed before lookup, never logged.
- `POST /v1/schedule/feed-token`, `POST /v1/schedule/feed-token/rotate`, `GET /v1/schedule/feed-token` — self-serve create/rotate/status. Rotation is immediate revoke (OQ5): the old feed URL 404s on its very next fetch. The raw token is returned exactly once, at creation or rotation.
- Cancelled bookings render `STATUS:CANCELLED` rather than disappearing from a feed rebuild — the phantom-busy-block failure mode this ADR flags above.
- No settings-page widget yet — S2 (web UI, sibling slice) wires the button/copy-URL/rotate control onto these endpoints; the partner-facing tutorial page lands with that UI.

### 7. Standard spine anatomy (build sketch, not build commitment)

Following the Tasks template: `domain/schedule/contract.go` (`ScheduleAdapter` with Drive/Observe groups + `ListContainers` + `StartIngress(SpineWriter)`; `ErrUnsupported` for honest capability declaration — an iCal feed cannot be queried, a read-only CalDAV grant cannot write); gateway store/handlers/authz (`schedule_store.go`, `handlers_schedule.go`, `schedule_authz.go`); goose migration creating `availability_windows`, `availability_exceptions`, `bookings`, `external_busy_intervals` (adapter-written, horizon-bounded, replace-on-poll), `schedule_bindings`, and feed tokens; permission slugs (`schedule:read`, `schedule:book`, `schedule:manage`) for the coarse layer with anchor-decides on items; calendar credentials via the unified integrations table (ADR-0097); web templates; a twinned tutorial + e2e chapter. The FR8 freetext `availability` string on contractor cards is the migration seam — the card surface starts *rendering* the structured windows, and the freetext field is removed (house rule: remove, don't retire) once the spine covers it.

## Consequences

- **Engagements gain a time dimension** and make-it-pay gains its cleanest billable unit — a confirmed booking is a discrete, consented, timestamped thing to charge against. Billing design is explicitly not here.
- **A fourth spine proves ADR-0066 generalises** past conversation-shaped domains — and §6's two-protocol adapter pair is a deliberate stress test of the contract.
- **The confirmation dial adds a per-partner setting** and a new inbox item kind (hold awaiting confirmation) to the ADR-0122 routing surface.
- **A poll-latency failure mode is accepted and designed for**: busy data may be minutes stale; hold→confirm-recheck converts the race into a visible decline instead of a silent double-booking. Fidelity upgrades (push-based adapters) reduce the window; they are follow-ons, not prerequisites.
- **ADR-0160's timer dependency gets a home**: the spine's time substrate is where signal-tier timers will live, as a separate record kind, in a follow-on slice.
- **New secret material**: inbound secret iCal URLs, CalDAV app-passwords (both via ADR-0097 integrations), and outbound feed tokens (new; need rotation semantics — open question).

## Open questions

1. **Slot mechanics.** Does the booker pick from discrete slots the bookee defines (30/60-min grid, Calendly-style) or propose an arbitrary range within open windows? Discrete slots are simpler to render and reason about for auto-confirm; arbitrary ranges are truer to "grab some time." Leaning discrete-with-configurable-duration for v1.
2. **Lead time, buffers, and hold expiry.** Minimum notice before a bookable slot; buffer between bookings; how long a hold lives before it expires unanswered. All per-partner settings — how many ship in v1 vs hard-coded defaults?
3. **Cancellation and reschedule lifecycle.** Who may cancel a confirmed booking, with what notice, and is reschedule a first-class transition or cancel+rebook? Interacts with billing (a cancelled billable session) so may need to wait for make-it-pay.
4. **Horizon length** for external busy flattening and the outbound feed (60 vs 90 days), and poll cadence for the iCal inbound loop.
5. **Feed-token rotation** for the outbound iCal feed — self-serve rotate, and what happens to stale subscriptions.
6. **Group/capacity bookings** (one slot, several bookers) — out of v1; is the schema shaped so capacity>1 is additive later?
7. **OQ7 — agent-mediated confirm policy grain (settled 2026-07-11, S5, epic #494).**
   Per-relationship: bookee partner × booker partner, not per-partner and not
   per-agent. Two levels — `answer_only` (the agent may answer the requester's
   questions on a hold; a human still confirms) and `confirm_within_policy`
   (the agent may also issue the confirm when the slot re-check is clear). A
   relationship with no explicit row behaves as `answer_only` — fail-closed,
   and deliberately no global "confirm for everyone" switch: a bookee opts a
   *specific* booker in, never their whole inbox.

   This is the first concrete instance of ADR-0160 OQ2's trust-grain question
   (whose answer this ADR deferred to "same shape as 0160"). 0160's own build
   has not started (#448 is design-only), so there was nothing to inherit yet
   — this settles the grain here, and 0160's build should inherit *this*
   shape rather than re-deriving it: draft/dispatch trust is a
   relationship-level property (who is the agent front-desking *for*, in
   front of *whom*), not a blanket per-agent capability or a per-engagement
   toggle.
7. **Agent-mediated confirm policy grain** — what exactly the middle notch of §2 lets the agent do alone (answer questions only? issue the confirm?), and whether that policy is per-agent, per-relationship, or per-engagement-level. Same grain question as ADR-0160 OQ2; the answers should probably be the same shape.
8. **Timer record design** (ADR-0160's staleness/follow-up) — deferred entirely; only the reserved seat is decided here.

## Settled open questions (build planning + S1, 2026-07-06)

Recorded at acceptance rather than rewriting the list above; the remaining
questions stay open as written (OQ2/OQ4 land as hard-coded constants in S4 per
epic #494, OQ5's rotate-invalidates-immediately shape is noted there too, OQ8
is untouched).

1. **OQ1 — slot mechanics: discrete slots, bookee-configurable duration.** The
   booker picks from discrete slots of the bookee's per-partner duration
   (`schedule_settings.slot_duration_minutes`). The grid is enforced at
   request-validation time, **not** in the schema — `bookings` stores plain
   `starts_at`/`ends_at TIMESTAMPTZ`, so free-range booking stays an additive
   follow-on rather than a migration.
3. **OQ3 — lifecycle: cancel-only v1.** `hold → confirmed | declined | expired
   | cancelled`. Either party may cancel a hold or a confirmed booking at any
   time; the other party is notified. Reschedule is not a transition (cancel +
   rebook), and notice policy waits for make-it-pay.
6. **OQ6 — no capacity column.** One `booker_partner_id` per booking, nothing
   speculative in the schema; if group bookings ever come, that is a future
   migration to an attendees table.
