# ADR-0122 — Notification delivery is one model: a route is `(adapter, integration, address)` to a polymorphic recipient

- Status: Proposed
- Date: 2026-06-21
- Amends: ADR-0102 (retires the email-only "designated notification sender" as a special concept), ADR-0066 (splits the `channels` table's two jobs)
- Amended 2026-12-29: an identity link counts only once its member has proven the address is theirs. Email identity needs proof too. See [the amendment](#amended-2026-12-29-an-identity-counts-once-proven).
- Relates: ADR-0030 (channel deliveries), ADR-0070 (partner-level integrations), ADR-0086 (unified instances, `owner_scope`), ADR-0092 (one shared Integrations surface), ADR-0097 (one-resource integrations API)
- This is a design-consolidation ADR: it replaces several scattered, half-aligned decisions with one model. Implementation choices (web-bell placement, credential boundary, identity scope, slice scope, reach-validation, migration backfill) are resolved inline below; see [Slicing](#slicing).

---

## Context

Notification *delivery* (the bit that reaches a partner outside the web bell — email, Slack, later Teams/Basecamp/GitHub Discussions) grew one special case at a time, and the special cases now contradict each other:

- **Email** delivers through a collective-level **"designated notification sender"** (ADR-0102 §6) — one collective-owned email integration, resolved per-collective at send time (`services/notifier/channels/email.go`). Recipients are addresses on partner "channels".
- **Slack** delivers through a **single global `SLACK_BOT_TOKEN` env var** (`services/notifier/main.go:163-165`) — one bot, one workspace, for the entire deployment. On a multi-tenant box this is broken by construction: every collective shares one Slack, and the per-collective/per-partner Slack *integrations* that the rest of the system already uses (e.g. the gateway forum fan-out at `mirrorDiscussionToSlack` → `resolveCredentials(..., "slack", b.PartnerIntegrationID)`) are **not** consulted for notifications.
- The **`channels` table** (ADR-0066 Slice D, surfaced in the web UI as the **"External identities"** tab) does **two unrelated jobs at once**: it is both the *outbound delivery destination* ("reach me here") and the *inbound attribution identity* ("recognise me as this", `LookupSender` / `inbound_resolver`). These coincide for email (same address) and diverge for Slack (the channel you post to ≠ your Slack user id), which is the core reason the tab is unintelligible to users.
- **Notifications are strictly `recipient_partner`-scoped** (`notifications.recipient_partner`, every insert in `services/notifier/*`). There is no notion of a notification directed at anything other than one partner — so "collective-level notifications" do not exist for email *or* Slack.

The repeated failure mode: each adapter got modelled differently (email = recipient-agnostic shared sender; Slack = global token; "designated sender" vs "global env" vs "external identity"), so the mental model forked per adapter and nothing generalised to the next adapter.

## Decision

There is **one** delivery primitive. Email/Slack/Teams differences are adapter implementation details, never model forks.

### The primitive

> A **route** = `(adapter, integration, address)`, attached to a **recipient** — a polymorphic reference `(kind, id)`.

- **adapter** — `email | slack | teams | basecamp | github-discussions | …` (open set).
- **integration** — the credential instance that *carries* the message (the existing `owner_scope`d integration, ADR-0086). The carrier is named **explicitly on every route** (no implicit default).
- **address** — the opaque destination within that integration's system (an email address, a Slack channel or user id, a Teams channel, a repo/discussion). The address is **not** typed as "a person" or "a thing" — it is just an address.
- **recipient `(kind, id)`** — what the route serves: `partner:<id>`, `collective:<id>`, and later `agent:<id>` / `role:<slug>`. There is **no `Owner`/`Recipient` entity**; it is a polymorphic foreign key into existing tables (partners, collectives, …). The thing has no existence beyond "what this route serves."

Everything is **collective-scoped** (ADR-0014 / NFR8): routes and identity links carry `collective_id`, so two collectives may legitimately map the same address to different recipients. The tuples below are written without `collective_id` only for brevity — it is always part of the key.

**The in-app web bell is not a route.** The `notifications` table *is* the bell — the recipient's bucket. Routes are opt-in external *mirrors* that drain that bucket outward. The bell reads the bucket directly, so it has no adapter, no carrier, no address — and the legacy `web` channel-type is dropped (it was a no-op "delivery" into the same DB the notification already lives in). This is why "every route names a carrier explicitly" holds with no null-integration exception: the bell was never a route.

Delivery is then uniform: for an event, resolve its recipient(s) → for each recipient walk its routes → for each route load the integration's creds, construct that adapter, send to the address. **No `email` vs `slack` branch in the model** — only inside each adapter's `Deliver`.

### What this collapses (the whole point)

| Old special case | Becomes |
|---|---|
| Email "designated notification sender" (ADR-0102 §6) | a route whose `integration` is the collective's email instance. Not a concept. |
| Global `SLACK_BOT_TOKEN` env | **deleted**. A Slack route names its Slack integration, resolved per-route like the gateway forum fan-out already does. |
| "email is recipient-agnostic / Slack is workspace-bound" | one **reach-validation** fact, not a subsystem: *a route's integration must be able to reach its address.* It is **authoritative at send time** — the adapter's existing `StatusOK / Retry / PermanentFailure` classification. An adapter MAY optionally implement a best-effort `Probe()` for a nicer create-time error ("the bot isn't in that channel"), but it is advisory UX, never a gate (membership changes). No stored workspace-id comparison, no proactive reachability monitoring; a route that later goes unreachable simply starts landing in `channel_deliveries` `permanent_failure`, surfaced in the UI. |
| "External identities" tab doing two jobs | **split** into two primitives (below). |
| collective-level vs partner-level delivery | the **same** primitive with a different recipient `(kind, id)`. "Collective" is just a non-person recipient, distinguished **only** by who may edit its routes (an ACL), never by type or by the character of its address. |

### Outbound route vs inbound identity are separate primitives

The `channels` table's two jobs are split:

- **Delivery route** (outbound): `(collective_id, adapter, integration, address)` → recipient. *Reach me there.*
- **Identity link** (inbound): `(collective_id, adapter, address)` → recipient. *Recognise inbound mail/posts from here as this recipient* (`LookupSender`, `inbound_resolver`).

They may share an address (email) or not (Slack: notify a channel, but you are your user id). Modelling them separately is what makes both coherent — and makes the UI nameable again.

### Carrier selection is explicit-always

When a recipient adds a route, the carrier integration is chosen explicitly from `{the recipient's own integrations} ∪ {integrations the collective offers}`. No privileged "default sender".

**Reach is not enforced at selection (Slice 1 — corrected from the original draft).** The draft claimed a collective Slack carrier would be *"simply not offered"* for an address it can't reach, so the right carrier fell out "by validity." That is **not** what ships: selection offers *every* carrier of the adapter, and reach is the adapter's **send-time** verdict (per [reach-validation](#what-this-collapses-the-whole-point) and Open-Question Q5 — no stored workspace/tenant comparison). So a collective email carrier (broad reach) just works, while a collective Slack carrier picked for a partner's own-workspace address **fails at send** (surfaced as a failed delivery in the UI) rather than being hidden. Filtering it out of the list would require storing and comparing each integration's workspace id at selection time, which this slice deliberately does not do. Practical guidance stands — partners route their own Slack through their own Slack integration — but it's guidance, not an enforced affordance. (A later slice may add a best-effort `Probe()` for a nicer create-time hint.)

### Delivery executes where the keys are

Per-route delivery means *something* must decrypt an arbitrary integration's credentials per send. That decryption stays in **one** place: the **gateway**, which already decrypts per-integration for the forum fan-out (`resolveCredentials`). The notifier remains the orchestrator — it owns the `channel_deliveries` queue, retries, and status — but it **never holds credentials**. To send, it calls a gateway-internal dispatch endpoint ("send via integration `X` to address `A` with payload `P`"); the gateway decrypts, builds the adapter, sends, and returns the `StatusOK/Retry/PermanentFailure` verdict. This deliberately does **not** widen the credential blast radius (the notifier does not become a second service able to read every partner's integration secrets) — the rejected alternative was a gateway endpoint handing raw creds to the notifier.

## Amended 2026-12-29: an identity counts once proven

An identity link records what a member says is theirs. It credits them with nothing until it is proven ([ADR-0135](0135-external-identity-resolution.md)).

- Links and their proofs are in `external_identities`. `identity_links`, named below, is neither read nor written.
- **Email identity needs proof.** Collective sends a code to the address through the collective's notification sender, and the member enters it.
- `LookupSender` reads the active email proof for the address in the mailbox's collective, letter case ignored. A collective has one mailbox, so the integration is not compared, and choosing another notification sender keeps email proofs.
- In a collective, one member at a time holds a proven email address. A second member can link it but cannot prove it.
- A delivery route needs no proof: it is where a member is reached, not who they are.

## Slicing

**Slice 1 (this work) — structural model + partner-level correctness.** Ships the route/identity split, the polymorphic recipient, per-route credential resolution via gateway dispatch, and the **Slack-per-partner fix** (deletes the global `SLACK_BOT_TOKEN`). Email behaviour is unchanged (its route points at the collective's designated email sender). The `collective` recipient kind lands as **schema headroom only** — the column accepts it, but nothing emits a collective-scoped notification yet, and no `collective` routes are created.

**Deferred (own slice, gated on product calls in [Open questions](#open-questions-deferred-not-blocking-the-model)):** collective-scoped events, the shared person-less `#ops` feed, and the ACL for who may subscribe a route to a scope carrying others' activity. Slice 1 must not depend on these.

### Migration & deploy posture (decided)

The migration is a **clean replace**, not expand/contract: `notifications.recipient_partner` is dropped (→ `recipient_kind` + `recipient_id`, existing rows → `partner`), and `channels` is replaced by `delivery_routes` + `identity_links`. A view-shim was rejected — the old image runs the notification INSERT and the channel fan-out in **one transaction**, so `channels` cannot be preserved for the old image without a full instead-of-trigger shim, and that lingering dual path violates remove-don't-retire.

**This deliberately relaxes one-version-back-compat for this one slice** (ADR-0076 / B7's "redeploy the previous tag" rollback). Consequence: if this release is bad, the previous image will *persistently* 500 on notification inserts against the migrated schema — taking down the bell, not just delivery — so **rollback is fix-forward only**. Accepted because: the migrate→swap window is short and notifications are not on the exit path.

The relaxation is scoped to *deployed back-compat only* — the migration must still ship a working `down()` (schema reversibility for local/dev; prove up **and** down).

## Consequences

- **`SLACK_BOT_TOKEN` env is removed** from the notifier; Slack notification delivery resolves the route's integration creds at send time (mirror `services/notifier/channels/email.go`'s per-collective resolution, generalised to per-route).
- **`notifications` gains a polymorphic recipient** (`recipient_kind` + `recipient_id`) instead of a hard `recipient_partner`. Existing rows migrate to `recipient_kind='partner'`. Fan-out (`fanOutChannelDeliveries`) joins routes by `(recipient_kind, recipient_id)` instead of `partner_id`.
- **The `channels` table splits** into delivery routes + identity links (or one table with an explicit `direction`/`role` discriminator — decided at implementation), each carrying an `integration_id`.
- **Migration backfill**:
  - *Email* routes → the collective's designated email sender (a single flag, so at most one). If none is designated → `integration_id = NULL`, route **disabled / needs-carrier** (they were already unsendable).
  - *Slack* routes → no integration is inferable once the global token is deleted → migrate **disabled, re-enroll** (the partner picks their Slack integration + address).
  - Existing `channels` rows fan out into both a delivery route and (where the address is also an inbound identity, e.g. email) an identity link.
- **`recipient_kind`/`recipient_id` drop the hardcoded `CHECK (... IN ('email','slack','web'))` enumerations** on channel/adapter type so the adapter set is open (new adapters need no schema change).
- **A "collective" recipient exists only if** a shared, person-less destination is wanted (e.g. an `#ops` / audit feed). If every notification is ultimately to a person, there are simply partner-recipients and no collective routes — same primitive either way.
- **The "External identities" UI** is reworked: a **Delivery** view (routes: adapter + carrier + address) and an **Identity** view (inbound links), each by name, no UUIDs (standing rule). The CLI-first user guide (`docs/guides/channels.md`) is rewritten user-first and must state the carrier dependency honestly.
- **New adapters** (Teams, Basecamp, GitHub Discussions) become *only* an adapter implementation + an integration type — route model, recipient model, identity model unchanged. That is the "abstract enough" test this ADR is meant to pass.

## Surfaces (so implementation can be checked against intent)

- notifier: `services/notifier/main.go` (drop `SLACK_BOT_TOKEN` + the global Slack adapter), `channels_store.go` (`fanOutChannelDeliveries`/`drainDeliveries` join on polymorphic recipient + route's integration; dispatch via the gateway endpoint, holding no creds), `inbound*.go` (identity-link lookup). The notifier keeps the queue/retry/status loop; it no longer constructs adapters from creds.
- gateway: a new internal **dispatch endpoint** (decrypt integration `X` → build adapter → send to address `A` → return verdict), built on the existing `resolveCredentials` path; `inbound_resolver.go` (identity links). The adapter implementations (`channels/email.go`, `channels/slack.go`, …) move behind this so credentials never leave the gateway.
- registry: `channel_store.go` (route + identity CRUD with `integration_id`), the integrations surface (ADR-0092/0097).
- schema: `notifications` recipient columns; `channels` split/discriminator; both via `tools/migrate` (forward-only, one-version-back-compatible).
- web: the External-identities tab rework; `docs/guides/channels.md` rewrite.

### As built (Slice 1)

- **Schema** is `tools/migrate/migrations/20260621221122_notification_routing_one_model.sql`: `notifications.recipient_partner` → `recipient_kind` + `recipient_id` (NOTIFY trigger + indexes repointed); `channels` → `delivery_routes` (carries `integration_id`, `adapter` open-set, `enabled`) + `identity_links`; `channel_deliveries.channel_id` → `route_id`; `inbound_messages.source` CHECK dropped (open adapter set).
- **Adapters** moved from `services/notifier/channels` to the shared `adapters/channels` package (so the gateway runs them); `web` adapter deleted; `Registry` is now per-send credential-bound factories.
- **Gateway dispatch endpoint** is `POST /v1/internal/deliver`, call-token audience **`collective:internal/deliver`** (distinct from the inbound hop's `collective:internal/dispatch`).
- **Registry API**: `…/delivery-routes` (+ `…/carriers?adapter=`), `…/identity-links` resources; admin oversight returns `routes`.
- **CLI** `collective channels` verbs ported to routes + identities; **web** gains a Delivery tab beside External identities.
- **The "designated email sender" is retired for *outbound* only** (it becomes just a route's carrier). It **persists for *inbound*** as the IMAP mailbox the notifier polls (`fetchNotificationSenderCreds` → `imap_poll`) — inbound has no route/carrier concept, so the collective still designates one mailbox to receive replies. This amends, not contradicts, ADR-0102 §6.

## Open questions (deferred, not blocking the model)

1. **Shared person-less destination** (`#ops` collective feed) — wanted, or is every notification ultimately to a person? Determines whether a `collective` recipient is instantiated. Pure product call; the model supports either.
2. **Collective-scope events** — if (1) is yes, what event set is collective-scoped, and the ACL for who may subscribe a route to a scope that carries other people's activity (privacy gate).
3. **UI label** for the polymorphic recipient ("Recipient" / "Target") — label only, not a model entity.
4. ~~**One table vs two** for routes-vs-identity-links — ergonomics call at implementation.~~ **Decided (Slice 1): two tables** — `delivery_routes` + `identity_links` (see As built).
