# registry

Partner Workspace + Agent registry. Single source of truth for who has published what, and who can access it.

## HTTP/JSON Surface

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/health` | Liveness + DB ping |
| `GET` | `/v1/agents?q=<term>` | List agents (text search across name + description, or list all) |
| `GET` | `/v1/agents/{id}` | Get one agent (with owner partner). Prompt and runtime address only for those who can edit it |
| `GET` | `/v1/agents/{id}/access` | Combined: agent metadata + ACL decision for the authenticated caller. |
| `GET` | `/v1/internal/agents/{id}/access` | The same, for the gateway (call-token only): prompt and runtime address whenever the decision allows the caller. |

## ACL Resolution

The `/access` endpoint applies the canonical resolution order (most specific wins):

1. **Explicit partner ACL** — `subject = 'partner:<caller_uuid>'`, level ∈ {full, bounded, denied}
2. **Owner override** — caller equals the agent's owner_partner
3. **Open ACL** — `subject = 'open'`, level ∈ {full, bounded, denied}
4. **Default deny**

## PRD Mapping

- FR10–17 — Agent management + per-consumer access policies
- NFR1 — fast permission lookup contributes to the gateway's <200ms p95 budget

## Run

```bash
# Within the monorepo:
make dev          # boots postgres + keycloak + this service under hot reload

# Or directly:
cd services/registry
air
# or:
go run .
```

Default port: `:7101` (override with `REGISTRY_PORT`).

## Authentication

The registry validates partner JWTs and member session tokens itself. Some routes use other credentials or are public reads; see [the API reference](../../docs/protocol/api.md#registry-7101).
