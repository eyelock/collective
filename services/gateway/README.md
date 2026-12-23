# gateway

The Collective API gateway. Started as the MCP permission gateway (auth,
authorization, agent distribution routing, outbox event emission — still the
core of it) and has since become the host for every capability that needs a
metered LLM call, a River job, or an authenticated HTTP route: bindings,
forums, tickets, schedule, consultancy, data export, demand, recognition, the
skill-eval ladder, and ~20 more domains. See `DOMAINS.md` for the full
filename-prefix → domain list and
`docs/architecture/adr/0178-gateway-domain-moratorium-and-eval-engine-extraction.md`
for the policy governing how new domains get added (an `internal/<name>/`
subpackage, not another flat top-level file group) and the migration plan
untangling the existing ones.

## Responsibilities

- Authenticate caller (JWT issued by Keycloak)
- Authorise — check per-consumer access policy for the requested agent
- Route to the chosen agent's distribution mode (remote / downloadable / consultant)
- Emit a tagged, attributable event to the Postgres outbox
- Host every other domain listed in `DOMAINS.md`

## PRD Mapping

- NFR1 — permission check <200ms p95
- NFR3 — event emission async, <100ms overhead
- FR33–39 — gateway-enforced safeguards
- FR40–42 — event tagging

## Run

```bash
# Within the monorepo:
make dev          # boots Postgres + Keycloak + this service under hot reload

# Or directly:
cd services/gateway
air               # hot reload via air
# or:
go run .
```

Default port: `:7100` (override with `GATEWAY_PORT`).
