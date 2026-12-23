<!-- audience: contributor -->
# API Explorer

Interactive browser for the Collective HTTP APIs, powered by [Scalar](https://scalar.com).

> **[→ Open the interactive API Explorer](../api-explorer.html ':ignore')**

The specs are generated from Go handler annotations — run `make generate-api-spec` to regenerate locally, then open the explorer.

---

## Available specs

| Spec | Service | Port |
|------|---------|------|
| [gateway.yaml](./openapi/gateway.yaml) | Gateway — auth, `/v1/interactions`, inbound webhooks | 7100 |
| registry.yaml | Registry — agents, ACLs, workspaces, members | 7101 |
| concierge.yaml | Concierge — discovery, broker, MCP tools | 7200 |
| meter.yaml | Meter — usage aggregates, billing | 7300 |
| notifier.yaml | Notifier — notification history, mark-seen | 7400 |

Gateway is the only spec currently generated. Others follow as annotations are added.

---

## Using the specs with local tooling

Load a spec directly into any OpenAPI-compatible tool:

```
http://localhost:3000/protocol/openapi/gateway.yaml
```

(Substitute `localhost:3000` for wherever `make docs` serves the site.)

For the prose narrative on auth, silent denial, and pagination conventions — things that are harder to encode in a spec — read [`api.md`](./api.md) alongside this.
