# concierge

LLM-driven capability discovery + brokerage. The collective's front door.

## Responsibilities

- Accept user requests (eventually via MCP from various adapters)
- Query registry for matching capabilities
- Run capability probes against candidate agents
- Broker the call through the gateway, on the user's behalf
- Honour silent denial when the requester lacks access (NFR10)
- Surface gaps from unmatched demand (FR24)

## PRD Mapping

- FR18–25 — Concierge & Discovery
- NFR2 — end-to-end brokerage <30s, progress events <500ms

## Run

```bash
cd services/concierge
pnpm install   # first time, from repo root
pnpm run dev   # hot reload via tsx watch
```

Default port: `:7200` (override with `CONCIERGE_PORT`).

## Limit on refused requests

The concierge limits refused requests. One address may have 60 requests refused
in 60 seconds; further ones are answered `429` with a `Retry-After` header until
the window ends.

| Variable | Default | Meaning |
|---|---|---|
| `CONCIERGE_REFUSED_LIMIT` | `60` | Refused requests per address per window |
| `CONCIERGE_REFUSED_WINDOW_SECONDS` | `60` | Length of the window |

A value that is not a positive whole number is ignored and the default applies.

- A request with a valid token is never counted or limited, whoever else uses the
  same address. Behind the web UI, every user arrives from one address.
- `/health` is never limited.
- A token past its expiry date is always answered `401` and never counted, so the
  web UI can send its user to sign in again.
- The address is that of the connection. Forwarded headers are not read.
- Counts are kept in memory, per process, for at most 5000 addresses. IPv6
  addresses are counted by /64.
