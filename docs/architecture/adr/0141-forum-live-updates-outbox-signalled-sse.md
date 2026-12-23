# ADR-0141: Forum live updates over an outbox-signalled SSE spine

- **Status:** Accepted
- **Implementation:** Implemented (PR #400) — fix-first + Slice 1a poll rung + Slice 1b SSE rung
- **Date:** 2026-06-30
- **Follows:** [ADR-0012](0012-postgres-outbox-event-substrate.md) (outbox substrate), [ADR-0023](0023-htmx-pico-server-rendered-web.md) (server-rendered HTMX), [ADR-0050](0050-discussion-forums-domain-and-slack-sync-hybrid.md) (forums + Slack sync), [ADR-0066](0066-integration-adapters-spine-and-adapter-pattern.md) (spine + adapter)
- **Relates:** [ADR-0051](0051-agents-as-first-class-forum-participants.md) (discussion.message event), [ADR-0059](0059-thread-participation-feed-and-mute.md) (participation feed + mute), [ADR-0099](0099-relationship-scoped-associate-visibility.md) (relationship-scoped visibility), [ADR-0129](0129-outbox-dead-letter-and-projection-integrity.md) (projection integrity), [ADR-0135](0135-external-identity-resolution.md) (external identity)

## Context

Forum threads are **stale until you manually refresh**. The sharpest case: a message synced **from Slack** (ADR-0050) doesn't appear in the web discussion until reload; the same is true of another participant's turn and an agent's reply. The app feels static where it should feel live.

This is **whole-message live push**, not token-by-token streaming. Concierge's synchronous request/response is acceptable today and is explicitly out of scope — but the spine here is the transport concierge token streaming would later reuse.

Two findings from mapping the real code shaped the decision:

1. **The outbox *payload* is not a trustworthy source for the case we care about.** Every forum write (incl. Slack sync) produces a `discussion.message` outbox row, but the inbound path wrote an **empty `{}` payload**, so the logger dead-lettered it (ADR-0129) — no projection, no notification. (Fixed first, as a standalone commit, because it would otherwise mask every "did the update fire?" test. The fix makes the *payload* correct, but the lesson stands: a live spine must not couple its correctness to payload quality.)
2. **There is a buffering wall between `web` and `gateway`.** `web` has no direct DB access (it is pure presentation; gateway owns the DB), and `libs/svcclient` does `io.ReadAll` on every response — it **cannot relay an upstream stream**. So browser→web can be SSE, but web→gateway, as built, cannot.

A proven precedent exists: a Postgres `LISTEN/NOTIFY` trigger (`mcp_resource_updated`, a blanket `AFTER INSERT ON discussion_messages`) already fires for **every** message insert incl. Slack, carrying just the `discussion_id`, consumed today by the TS MCP adapter.

## Decision

**Deliver live forum updates over Server-Sent Events, where the event is only a *signal* and the authoritative content always comes from a `since-cursor` read of the DB.** Build it bottom-up along a degradation ladder so the user-visible fix lands first and the riskier streaming work is additive.

### 1. The signal is a hint; the DB read is the truth (impossible-by-construction)

The transport never carries message content. On any trigger, the server runs **one read** — *"messages in thread/feed since cursor X"* — and renders from that. This makes "the stream shows a message the DB doesn't have" unrepresentable, and sidesteps finding #1 entirely: payload quality is irrelevant because we never read the payload. The same read backs all three triggers:

- **live push** — the read for a single new id,
- **reconnect replay** — SSE `Last-Event-ID` → read since that id,
- **polling fallback** — timed read since the last seen id.

### 2. Transport behind a swappable port (ADR-0066)

A `ForumEvents` subscriber interface (port) with a **Postgres `LISTEN/NOTIFY` adapter** as the first implementation (reusing/extending the `mcp_resource_updated` trigger precedent). The outbox remains the durable substrate; `LISTEN/NOTIFY` is a transient low-latency signal, made loss-tolerant by the polling/replay reads above. Swapping in a dedicated broker (NATS/Redis/SNS) later is an adapter change, not a rewrite. **The port is the supersession contract** for the "for now" transport choice.

### 3. SSE, not WebSocket

The browser→server path is one-way (server→client). The client still posts via normal HTMX forms. No bidirectional socket is warranted. (The branch name `fix/socket-support` predates this decision; transport is SSE.) HTMX 1.9.12's `sse` extension swaps server-rendered fragments straight into the DOM — no client-side templating (ADR-0023).

### 4. Bottom-up slices = the degradation ladder

- **Slice 1a — polling rung (a complete fix on its own).** Add a `?since=cursor` param to the gateway discussion read + `ListMessages`; extract the inlined message markup into a reusable `partials/discussion_message.html`; add a web fragment endpoint; drive it with HTMX `hx-trigger="every Ns"`; surface the **Live / Polling / Stale** indicator. This alone kills "Slack messages don't show until refresh" and is the fallback rung — never wasted.
- **Slice 1b — live rung (purely additive).** Add web's in-process SSE hub (keyed by `thread_id` and `user_id`) + the `ForumEvents` port and `LISTEN/NOTIFY` adapter. SSE becomes primary; the polling from 1a demotes to fallback; a **Stale banner** ("Live updates unavailable — refresh to see the latest") shows when neither works. The web↔gateway hop is solved here (web subscribes via the gateway; the non-buffering seam is introduced only at this point).
- **Per-user feed (B)** rides the same `since-cursor` pattern keyed on `user_id` (ADR-0059 participation feed) — the foundation for a live notification bell.

### 5. Authorization — default-closed to the existing read gate

Each SSE/poll connection authorizes **per-connection, fail-closed**, reusing the **same gate as the existing thread read**. We do **not** copy the MCP adapter's fan-out-to-all-sessions posture.

## Surfaces — this is the definition of done

Slice 1 is **not done** until every surface below is live with no manual refresh (ADR guardrail: enumerate consumers):

| Surface | Rung | Note |
|---|---|---|
| Per-thread message append | 1a poll → 1b live | incl. Slack-synced + agent replies |
| Per-user participation feed | 1a poll → 1b live | ADR-0059; notification-bell foundation |
| `since-cursor` gateway read | 1a | `ListMessages` gains `since`; today returns full thread |
| Reusable message partial | 1a | extract from `discussion_detail.html` range loop |
| Connection indicator (Live/Polling/Stale) | 1a | the user is never silently stale |
| Polling fallback | 1a | HTMX `every Ns` |
| Gateway `LISTEN` hub + per-user-bearer SSE relay | 1b | gateway fans out; web relays 1:1 (see as-built note) |
| `ForumEvents` port + LISTEN/NOTIFY adapter | 1b | swap-ready |

## As-built note (Slice 1b)

The grounding pass changed one thing from the sketch above: **the fan-out hub lives in the gateway, not in web, and streams are per-user-bearer (no multiplexed firehose).** Web has no service identity to the gateway — every web→gateway call carries the logged-in user's OIDC bearer — so a single cross-user firehose was not available without new service-auth plumbing. Instead:

- The **gateway** holds one dedicated off-pool `LISTEN` connection on the existing `mcp_resource_updated` channel (no new trigger; it already carries `{type:discussion_message, discussion_id}` for every insert incl. Slack, and `{type:notification, partner_id}` for the bell), fanning decoded signals to an in-process hub behind the `forumEventSubscriber` port.
- The gateway serves `GET /v1/discussions/{id}/stream` and `/v1/me/notifications/stream` as SSE, **authorized per user** (the discussion read gate / the caller's own partner id), emitting signal-only `message` pings.
- **Web is a DB-less 1:1 relay**: each browser SSE connection opens one gateway stream carrying `sess.AccessToken` (new non-buffering `svcclient.Stream`, on the timeout-less `http.DefaultClient`) and pipes it through. No web-side hub.
- The browser uses the HTMX `sse` extension: a stable `sse-connect` parent + `hx-trigger="sse:message, every Ns"` on the **same 1a `since`-cursor fragment endpoint** — SSE is purely a faster trigger; **gap recovery and the fallback are the 1a since-cursor read + polling**, not `Last-Event-ID` replay (simpler, and correct because the read is the source of truth).
- Three plumbing fixes: gateway `statusWriter` gained `Flush()`/`Unwrap()` (the latent issue this ADR's deadline work also depended on); both SSE handlers clear the server `WriteTimeout` via `SetWriteDeadline(zero)`; the `LISTEN` connection is a standalone `pgx.Conn` so it never starves the request pool.

## Consequences

- **Integrity sentinel (ADR-0129):** because every rung re-reads from the DB, the invariant *"what a client renders ⊆ what is persisted"* holds by construction. Add a check that a connected client's last-seen id never exceeds the thread's max persisted id; any gap is a regression signal.
- **Dev must diverge like prod (ADR-0155/0105/0107):** SSE dies behind a buffering reverse proxy. The dev proxy must mirror prod's streaming/`X-Accel-Buffering`/flush behaviour, and `web`'s SSE handler must bypass the buffered `render` path and call `http.Flusher.Flush()` per event — so proxy-buffering bugs surface locally, not in production.
- **The svcclient buffering wall (finding #2)** is confined to Slice 1b: 1a only ever does buffered `since-cursor` reads, which svcclient handles fine. The non-buffering web↔gateway seam is designed and built only when 1b needs it.
- **Long-lived connections outlive short tokens:** `requireAuth` refreshes the OIDC token only at connection open; an SSE connection must be built to reconnect (which re-runs auth) rather than assume an indefinitely valid token.
- **Asset cache-busting gap:** `assetVer` hashes `static/js/*` + CSS but **not** `static/vendor/*`; a vendored `sse.js` (and the htmx upgrade it implies) needs explicit cache-busting or it will serve stale.

## Tripwired deferrals (owner: streaming workstream)

- **Concierge token streaming** — deferred. Closing condition: when adopted, it reuses this SSE transport with token-granularity events; tracked on the v0.6 milestone, not this ADR.
- **Dedicated message broker** — deferred. The `ForumEvents` port is the tripwire: the day a second consumer or cross-box fan-out needs it, the adapter swaps with no caller change.

## Alternatives considered

- **Drive the stream off outbox *payloads*** — rejected: couples liveness to payload quality; the Slack `{}` bug (finding #1) would have made the exact case we're fixing a blind spot.
- **WebSocket** — rejected: bidirectional transport for a one-way problem; the client already posts via HTMX forms.
- **Solve the non-buffering web→gateway stream up front (SSE-first)** — rejected as the *first* move: front-loads the riskiest seam and delays the visible fix. Built in 1b instead, on top of a shipped 1a.
- **Client-side JSON + client rendering** — rejected: breaks the server-rendered HTMX model (ADR-0023); two renderers to keep in sync.
- **`web` opens its own DB connection to `LISTEN`** — rejected: breaks the presentation-tier boundary (gateway owns the DB).
