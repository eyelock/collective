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
