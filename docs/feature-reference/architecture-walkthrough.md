# Tutorial 4: Architecture Walkthrough

A single broker request, traced through every component. **This is a reading chapter, not a doing chapter** — there are no test steps here. Tutorials 1–3 already had you exercise the system with `curl`; this chapter pulls all of that together with the topology in [`docs/architecture/overview.md`](../architecture/overview.md) and shows you what each layer was doing under the hood.

Every fenced block on this page is **illustrative** — request shapes, schema fragments, pseudocode — *not* commands for you to run. The one exception is the optional "follow along" block immediately below.

## (Optional) Follow along

If you'd like to see the request happen before reading the trace, run these two commands. The rest of the chapter then explains what each layer did.

> **First time using the `collective` CLI?** Build it once from the repo root: `make build-cli && export PATH="$(pwd)/bin:$PATH"`. The binary lands at `./bin/collective`. See [`clients/cli/README.md`](../../clients/cli/README.md) for all commands. If you rebuilt Keycloak since your last login (`make clean` or `docker compose down -v`), delete the cached token first: `rm -f ~/.collective/token`.

```bash
collective login -user sam -password dev
collective interact 10000000-0000-0000-0000-000000000001
```

[Sam](./README.md#personas) asks for `tell-me-a-joke`. The agent is open-access, so it's allowed. The rest of this page is the trace.

---

## 1. CLI to Concierge

The `collective` CLI POSTs to `http://localhost:7200/v1/concierge/broker`. Request shape (illustrative):

```http
POST /v1/concierge/broker HTTP/1.1
Host: localhost:7200
Authorization: Bearer <Sam's JWT>
Content-Type: application/json

{ "agent_id": "10000000-…0001" }
```

## 2. Concierge — JWT validation + forward

Fastify `preHandler` matches the `/v1/` prefix and runs JWT validation:

- `jose.createRemoteJWKSet(URL)` is primed against `http://localhost:8080/realms/c0/protocol/openid-connect/certs` — JWKS fetched lazily, cached, rotated automatically
- `jose.jwtVerify(token, JWKS, { issuer, audience })` checks signature, expiry, issuer, and audience
- `req.partnerId` is set from the `partner_id` claim (falling back to `sub`)
- `req.rawToken` keeps the Bearer for the upstream call

The broker handler then makes an upstream HTTP call to the gateway. Request shape (illustrative):

```http
POST /v1/interactions HTTP/1.1
Host: localhost:7100
Authorization: Bearer <Sam's JWT>
Content-Type: application/json

{ "agent_id": "…", "engagement_level": "assistant", "payload": {} }
```

The same Bearer token is forwarded — the gateway will re-validate it independently (see §3). The concierge does **not** decide ACLs. It's the discovery + brokerage layer.

## 3. Gateway — independent JWT validation

`services/gateway/auth.go::Authenticator.Middleware`:

- JWKS cache primed at boot via `jwk.NewCache` — also from the same Keycloak endpoint
- `jwt.Parse(rawToken, jwt.WithKeySet, jwt.WithIssuer, jwt.WithValidate)` revalidates
- On success, `partner_id` is stuffed into the request context

This second validation is the platform's safety net. An attacker who knew the gateway's URL could try to bypass the concierge — but they'd still need a valid Keycloak-signed JWT.

## 4. Gateway to Registry — ACL resolution

`services/gateway/main.go::registryClient.ResolveAccess` calls:

```http
GET /v1/internal/agents/<agent_id>/access HTTP/1.1
Host: localhost:7101
Authorization: Bearer <gateway call-token naming the collective and the caller>
```

The gateway proves it is the gateway, because the caller's own token does not earn an agent's prompt or runtime address. The registry, in one query, returns the agent's metadata **and** the ACL decision. The single hop keeps the gateway under the NFR1 latency budget.

`resolveAccess` follows this order (pseudocode):

1. `SELECT level FROM agent_acls WHERE agent_id = $1 AND subject = 'partner:' || $2`
2. `owner_partner == caller?`
3. `SELECT level FROM agent_acls WHERE agent_id = $1 AND subject = 'open'`
4. default deny

For Sam → joke, step 1 misses, step 2 misses, step 3 hits with `open=full`. Decision: `{ allowed: true, level: "full", reason: "open full" }`.

## 5. Gateway — agent invocation

For the walking skeleton, `invokeAgent` switches on the agent name and returns a canned response in-process. Excerpt from `services/gateway/main.go`:

```go
case "tell-me-a-joke":
    return json.RawMessage(`{"joke":"…"}`), "ok"
```

Real agents will run elsewhere (Partner Workspaces, downloadable plugins, third-party MCP servers) — but the gateway's hot path is the same: route + emit.

## 6. Gateway to Outbox

In the same Postgres transaction, the gateway INSERTs into `outbox_events` (schema fragment):

```sql
INSERT INTO outbox_events (id, event_type, payload) VALUES (
  $1, 'interaction.executed', $2::jsonb
);
```

Payload includes `outbox_id`, `caller_partner`, `agent_id`, `agent_name`, `owner_partner`, `engagement_level`, `status`, `request_payload`, `response_payload`, `occurred_at`.

The gateway returns HTTP 200 to the concierge, which forwards to the CLI.

## 7. Logger — outbox drain

Every 500ms, `services/logger/main.go::drainOnce` runs (schema fragment):

```sql
SELECT id, event_type, payload
FROM outbox_events WHERE processed_at IS NULL
ORDER BY created_at LIMIT 100;
```

For each row, validate fields, INSERT into `interactions`, mark `processed_at = now()`. The logger is the **sole** consumer of the outbox.

## 8. Meter — projection

Every 500ms, `services/meter/main.go::projectOnce` reads new interactions (schema fragment):

```sql
SELECT … FROM interactions WHERE recorded_at > checkpoint ORDER BY recorded_at LIMIT 500;
```

…and upserts each one into the per-day aggregate (schema fragment):

```sql
INSERT INTO usage_aggregates (caller_partner, agent_id, period_day, status, interaction_count, last_updated)
VALUES ($1, $2, $3::date, $4, 1, now())
ON CONFLICT (caller_partner, agent_id, period_day, status)
DO UPDATE SET interaction_count = usage_aggregates.interaction_count + 1, last_updated = now();
```

Then it advances `meter_checkpoint.last_recorded_at` to the max `recorded_at` in the batch — in the same transaction. Restart-safe.

## The whole picture

```
                                              CLI
                                               │
                                               ▼   POST /v1/concierge/broker (+ Authorization: Bearer)
                                       ┌───────────────┐
                                       │ Concierge :7200│  jose.jwtVerify against JWKS
                                       └──────┬─────────┘  forward same Bearer
                                              ▼
                                       ┌───────────────┐
                                       │ Gateway :7100  │  jwx.Parse against JWKS  ← independent re-check
                                       └──┬────────────┘
                                          │  GET /v1/internal/agents/{id}/access
                                          │
                                          ▼
                                  ┌───────────────┐
                                  │ Registry :7101 │  partner ACL → owner → open → deny
                                  └───────────────┘
                                          │
                  (decision returned to gateway in one round-trip)
                                          │
                              gateway invokes agent in-process
                                          │
                                          ▼  (same Postgres tx)
                                  ┌───────────────┐
                                  │  outbox_events │
                                  └──────┬─────────┘
                                         │
                              ┌──────────┴─────────┐
                              ▼                    ▼
                       ┌───────────┐        ┌─────────────┐
                       │  Logger   │        │   Meter     │
                       │ ↓         │        │ ↓           │
                       │interactions│ ──▶  │usage_aggregates│
                       └───────────┘        └─────────────┘
                                                  │
                                                  ▼  GET /v1/usage
                                            CLI / dashboard
```

## Latency budget (observed, local dev)

| Step | Typical |
|---|---|
| Concierge JWT validation + upstream call setup | ~5ms |
| Gateway JWT validation | ~1ms (cached JWKS) |
| Registry `/v1/agents/{id}/access` | 2–3ms |
| Agent invocation (Phase 1 in-process) | <1ms |
| Outbox INSERT | ~1ms |
| **Gateway total (incl. all of the above)** | **4–8ms** |
| PRD NFR1 budget | 200ms p95 |

Plenty of headroom for the real-agent invocation in Phase 2+.

## What you've now seen end-to-end

- A request crosses **5 process boundaries** (CLI → concierge → gateway → registry → Postgres) plus two background workers (logger, meter)
- **Two independent JWT validations** with the same Keycloak realm
- **Single network hop** to the registry per interaction, by design
- **One source of truth** for events, two projections
- **Restart-safe everywhere** — each worker has its own checkpoint or processed flag, never double-counts

Tutorial 5 onwards covers the rest of the picture: TermQ as an MCP channel (5), capability probes (6), questions and notifications (7–8), safety wrapping (9), LLM-driven invocation (10), and Phase 2 — workspaces (11), live permission changes (12), and multi-turn reviews (13).

**Engagement spectrum after Phase 2:**

```
probe  →  assistant  →  question  →  review  →  [consultancy: coming soon]
 ──────────────────────────────────  ─────────  ────────────────────────────
       Phase 1 (shipped)             Phase 2     Phase 3 — intent captured
```

`review` is multi-turn and threaded — same metering, ACL, and outbox shape as the other levels, but the gateway routes each turn into `review_threads`/`review_turns` and the notifier projects three event types (`review_opened`, `review_turn`, `review_resolved`) instead of two. See [Tutorial 13](./review-level.md).

`consultancy` is captured-intent-only in Phase 2 — the UI shows a "Coming soon" tooltip and records the gesture into `consultancy_intent` so Phase 3 scope is informed by real demand rather than guesses.
