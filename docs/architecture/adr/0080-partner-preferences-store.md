# ADR-0080: Partner-level preferences store (Phase 5 C3)

**Status:** Accepted
**Implementation:** Implemented — `partner_preferences` table (goose), registry self-only allowlisted endpoints, web write-through plumbing, three rung-1 consumers (onboarding dismissal, stream filters, drawer state).
**Date:** 2026-06-05
**Builds on:** ADR-0016 (separate Partner row per collective — the dimension this store inherits), ADR-0056 (data-processing consent — the self-only + allowlist endpoint pattern this copies), ADR-0058 (the persistent Concierge drawer whose state this persists), ADR-0073 (the unified stream whose filter chips this persists)
**Superseded by:** —

## Context

Several pieces of per-Partner UI/session state had no durable home:

- The onboarding orientation card's "don't show this again" was a **per-browser
  cookie** (`col_onboard_done`). Dismiss it on a laptop and it reappears on a
  phone — the decision didn't follow the person.
- The dashboard stream's three filter chips (`show` / `medium` / `depth`,
  ADR-0073) were **query-param only**: a chosen view never became a default, so
  every fresh landing on `/` reset to "needs".
- The Concierge drawer's open state (ADR-0058) lived **only in the in-memory
  session**: it survived navigation but not logout or a session-GC sweep, and
  carried no notion of size.

These are all the same shape: a small, namespaced, per-Partner key→value that
should follow the person across devices and sessions. The consent store
(ADR-0056) already established the right substrate for partner-sovereign,
self-only state — this generalises that pattern for UI preferences.

## Decision

### 1. Schema — a per-partner namespaced KV

```sql
CREATE TABLE partner_preferences (
  partner_id    UUID        NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  key           TEXT        NOT NULL,
  value         JSONB       NOT NULL,
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (partner_id, key)
);
```

Partner rows are already per-collective (ADR-0016), so `partner_id` alone keys a
person within a collective — no extra dimension is needed. `collective_id` rides
along for tenant-scoped reads and FK integrity. `value` is `JSONB` so a key can
hold a bool or a small object without a migration. `UNIQUE (partner_id, key)`
makes every write an idempotent upsert.

### 2. Registry API — the consent pattern, exactly

```
GET /v1/partners/{username}/preferences   → {"preferences": {<key>: <value>, …}}
PUT /v1/partners/{username}/preferences   ← {"preferences": {<key>: <value>, …}}  (upsert one or more)
```

Both endpoints are **self-only**: the path username must resolve to the caller,
or the registry returns 403 (no admin override — preferences are sovereign to
the individual, same as consent). The web calls these under the Partner's own
bearer, so the self check is satisfied transparently.

### 3. A registered key allowlist (not an open KV)

The table is open, but the handler is not: a `prefSpecs` map in the registry is
**the allowlist**. A key absent from it is rejected with 400; each entry carries
a value-shape validator (bool, or a constrained object with `DisallowUnknownFields`).
A bad key anywhere in a batch rejects the whole request before any write (no
partial writes).

**Adding a preference is one line** in `prefSpecs` (key + validator). No
migration, no new column, no new endpoint.

### 4. The three rung-1 consumers

| Key | Shape | Replaces / persists |
|---|---|---|
| `onboarding.dismissed` | `bool` | The retired per-browser cookie. Dismiss writes `true`; the home handler reads the store; /profile restore writes `false`. Cross-device from then on. |
| `stream.filters` | `{show, medium, depth}` | The dashboard chips. Changing a chip persists the selection; landing on `/` with no query params applies the stored default; explicit query params always win (links stay shareable). |
| `drawer.state` | `{open bool, size}` | The Concierge drawer. Hydrated once per session into `ConciergeOpen`; an explicit toggle persists the open state so the drawer reopens as left across sessions. |

### 5. Web plumbing — best-effort, read-once-per-session, write-through

The web reads the whole preference set **once per session** into a session-held
cache on first use, and **writes through** on change. Every read and write is
**best-effort** — a registry blip must never break a page — following the
`markSubjectSeen` idiom (fire-and-forget, ignore the error). The cache is
updated optimistically on write so the change is reflected immediately.

### 6. One-time cookie migration (remove, don't retire)

The legacy `col_onboard_done` cookie is honoured exactly **once**: if it is
present and the store has no `onboarding.dismissed` key yet, the home handler
writes the dismissal through to the store and ignores the cookie thereafter. New
dismissals never set the cookie, and both dismiss and restore **clear** it. The
cookie write paths are removed; only the read (for migration) and the clear
remain. The restore **control** on /profile stays — only its storage changes.

## Alternatives considered

- **A single JSONB blob column on `partners`.** Rejected: concurrent writes from
  different surfaces (dismiss + chip change) would clobber each other on a
  read-modify-write of the whole blob. One row per key makes each write an
  independent upsert with no race.
- **Typed columns per preference on `partners`.** Rejected: every new preference
  becomes a schema migration and a struct change across services. The whole point
  of C3 is that a new preference is a one-line registry change.
- **An open / freely-namespaced KV (no allowlist).** Rejected: an unchecked KV
  becomes a junk drawer — typo'd keys, dead keys no consumer reads, no validation
  of value shape. The allowlist keeps the surface legible and every key owned by
  a named consumer, at the cost of one line per key (a cost we want).

## Consequences

- Onboarding dismissal, stream filters, and drawer state now follow the Partner
  across devices and sessions.
- Adding a preference is a one-line registry change plus its consumer; no
  migration.
- The store is partner-sovereign and self-only — no admin can read or set another
  Partner's preferences, the same posture as consent (ADR-0056).
- A registry outage degrades gracefully: pages render with defaults; writes are
  dropped silently rather than surfacing an error.
