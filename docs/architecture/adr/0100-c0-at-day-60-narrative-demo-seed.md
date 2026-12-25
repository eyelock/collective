# 0100 — "c0 at day 60": a narrative demo seed that drives the real APIs

- Status: Accepted
- Implementation: Implemented — `tools/demo-seed`, run via `make demo-seed` (`make dev-seeded`/`dev-fresh`); PR #205
- Date: 2026-06-08
- Builds on: ADR-0053 (goose migrations own schema + the lean baseline seed), ADR-0030/0036 (E2E owns the SQL/integration layer), ADR-0077 / ADR-0099 (the relationship lifecycles this must make browseable)
- Relates: the future "replay from logs" idea (recorded as a follow-on; see Consequences)

## Context

We are shipping a lot of features, and we cannot *see* most of them working
together. The default collective `c0` is nearly empty of interaction history —
the seed (`20260605180435_seed_prd_cast.sql`) sets up a cast and a couple of
projects, but almost no questions/reviews/tasks/discussions *between* people.
So every person page reads "Nothing between you yet," every stream is bare, and
a reviewer is left guessing whether a feature works or is just unexercised.

Worse, the *richest* designed behaviours live only in isolated e2e chapters that
build → assert → tear down. ADR-0099's headline lifecycle — an associate
contacts a partner, is later removed, and **still sees the frozen history but
can no longer make contact** — exists only inside `52-associate-visibility.sh`.
You can never log in and *browse* it. The e2e suite proves slices; it does not
leave a world behind.

The question: **"What does c0 look like after 60 days of real use?"** Partners
and associates in every state, projects opened and closed, and inside them a
spread of tasks/questions/reviews/discussions in mixed states. A lived-in
collective you can click through — the true end-to-end view of the whole
machine, not a stage with one prop on it.

Two constraints are already settled:

- **Separate from the lean e2e baseline, and NOT in e2e scripts.** The baseline
  must stay small and predictable so e2e assertions (which count rows, assert
  most-recent-first, etc.) are not perturbed. The demo world is opt-in.
- **It must be FAITHFUL.** Hand-written SQL inserts can fake state that the
  system itself could never produce — skipping outbox events, notifications,
  audit rows, conversation stitching — which is *false* confidence, the exact
  opposite of the goal.

## Decision

### 1. A narrative builder that drives the real gateway/registry APIs

A new tool — **`tools/demo-seed`** (Go), run via **`make demo-seed`** — enacts a
designed narrative by calling the **real** gateway and registry HTTP endpoints,
exactly as a user (or the e2e suite) would: acquire a token, `POST /v1/interact`,
open a review, post turns, create a project, add members, share an agent, start
a discussion, archive a project, remove a network edge, nominate, approve.

Every row it produces is therefore produced *the way the system produces it* —
real outbox events, notifications, audit (`acl_changes`), conversation
stitching, transition logs. The builder is, by construction, a **full-stack
integration smoke test**: if a feature's happy path is broken, the seed run
fails. That is the "true e2e of the features" we are missing today.

Raw-SQL seeding is explicitly **rejected** for the demo world (it fakes state).
Migration seed (`tools/migrate`) keeps owning *schema* + the *lean baseline*
only.

### 2. Reuse c0's existing cast; mint associates the real way

The builder runs against `c0` **after migrations**, reusing the existing
logged-in Partners (kai, noor, sam, priya, marcus, jo, wren) — they already have
Keycloak users, so tokens come from the same password grant the e2e lib uses
(`acquire_token`). **Associates are minted through the real invite → self-named
activation flow** (member tokens, no Keycloak user needed — ADR-0048/0069), so
even the cast's existence is produced authentically.

### 3. Fidelity stance, and the one deliberate exception: time

Driving real APIs stamps every row at *now*. A 60-day-old collective needs
history *spread across time* (overdue tasks, an expired review, an old closed
project, a recent live thread). Pure API calls cannot set the clock.

**Decision:** create all state via the real APIs, then run a **thin, final
backdating pass** that adjusts only timestamp columns (`created_at`,
`answered_at`, `last_activity_at`, `resolved_at`, project close dates, etc.) to
distribute the narrative across ~60 days. This is the *single* place the builder
touches the DB directly, it is **cosmetic only** (never changes a status, an
edge, or an ACL — those are all real), and it is isolated in one labelled step
so the fidelity boundary is explicit. (Alternative considered: an injectable
clock in the services — far more invasive, deferred unless backdating proves
insufficient.)

### 4. The narrative is declarative data the builder executes

The scenario is expressed as a **declarative description** (a scenario file the
builder walks), not imperative one-off code, so a developer can *describe* a
desired collective and get it — and so the matrix is reviewable and diffable as
the product grows. This is the seed of the **"replay" idea**: a scenario is
essentially a high-level log of intent; a later feature could *record* real
sessions into this format and *replay* them to reconstruct a state. That
recording/replay capability is out of scope here (its own ADR) — but the
declarative scenario format is chosen to leave the door open.

### 5. Opt-in, deterministic, resettable

- **Opt-in:** never part of `make dev` / migrations / CI's e2e baseline. A
  developer runs `make demo-seed` against a c0 to populate it.
- **Deterministic:** fixed inputs, no wall-clock randomness in the narrative
  (vary by index, not `rand`), so two runs produce the same world.
- **Resettable:** `make demo-seed` assumes a freshly-migrated c0 (the documented
  path is reset → migrate → demo-seed). It is not required to be idempotent
  against a dirty DB; a reset is the supported way to re-run.

## The scenario matrix

The cast and the states each must end in, chosen so **every cell demonstrates a
rule** and so person pages show a real **history-vs-empty contrast**. Partners
existing; associates minted by the builder via invite.

### Associates, by state

| Associate | Introducer | End state | Demonstrates |
|---|---|---|---|
| Alex (Budgeting) | Sam | **active**, on an open project with Sam, **direct history** (a resolved review + tasks) | introducer relationship with real interactions |
| Ravi (Design) | Sam | active, **bubble-mate of Alex**, on `studio-fitout` with Kai | the Partner Bubble; shared-project visibility to Kai |
| Devi (Frontend) | Kai | active, Kai's own | Kai's canary (Directory 2 / Network 1) |
| Hana (Venues) | Marcus | active, **drawn into a forum thread** by Marcus's @mention | forum quick-intro participation (ADR-0099) |
| **Tom** (Furniture Hire) | Sam | **REMOVED** after real work — a review thread + project, then edge dropped | **the ADR-0099 headline**: frozen history, can't re-contact |
| **Priti** (Sound) | Marcus | **nominated → approved → Partner** | the full ladder's end; now appears as a Partner |

### Projects, by state

| Project | Owner | Members | State | Inside it |
|---|---|---|---|---|
| riverside-renovation | Sam | Sam, Noor, Marcus, Jo, Alex | **open** | tasks (todo/in_progress/blocked/done), a resolved review, a live discussion, a shared agent |
| studio-fitout | Sam | Sam, Kai, Ravi | open | a couple of tasks; the canary |
| **spring-fair** | Marcus | Marcus, Jo | **archived** (closed) | history kept, shares lapsed — browse a *finished* job |

### Interactions, by engagement level × state

| Level | Instances |
|---|---|
| Question (FR27) | answered partner↔agent (exists) + a couple partner↔partner, mixed ages |
| Review | one **open**, one **resolved**, one **expired** |
| Consultancy | one **proposed/pending** (Jo→Sam translation advice), one **accepted/active**, one **resolved** |
| Task | spread across todo / in_progress / blocked / done; some in projects, some standalone |
| Discussion | a forum thread with several replies + agent participation; one with a drawn-in associate (Hana) |

### The deliberate empties (the contrast)

- **Jo ↔ Alex**: visible (shared riverside project) but **zero direct history** — proves "I can open a context, nothing's happened yet."
- **Wren**: a Partner with **no associates, no projects** — the clean isolated baseline.

## Consequences

- A developer can reset → migrate → `make demo-seed` and **browse a
  living c0**: removed-associate frozen history, an archived project, reviews in
  every state, a consultancy mid-flight — all real, all clickable.
- The builder is a standing **integration smoke test**; it breaks loudly when a
  happy path regresses.
- New surface area: `tools/demo-seed` (builder + scenario), `make demo-seed`, a
  tutorial/runbook entry. The scenario must be maintained as features grow — the
  cost is real and is the price of a faithful demo.
- **Timestamps are the one cosmetic SQL touch**; everything else is API-true.
- Opens the door to a future **record-and-replay** capability (its own ADR)
  that reuses the declarative scenario format.
- Does **not** touch the e2e baseline or `make dev`; existing assertions are
  unaffected.

## Design decisions resolved during implementation

1. **Backdating**: accepted as the one cosmetic SQL touch. Injectable service clock deferred unless backdating proves insufficient.
2. **Scenario format**: declarative YAML (`scenario.yaml`), not a Go func. Readable, diffable, and leaves the door open to record-and-replay.
3. **ADR-0099 constraint on associates**: only the introducer can add their associate to a project. Tom (Sam's associate) can only join Sam-owned projects — placed on `riverside-renovation`. Marcus could not add Tom to `spring-fair` (Marcus's project), consistent with the visibility rules.
