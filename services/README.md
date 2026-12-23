# Services

Long-running platform services. Each is independently deployable.

| Service | Responsibility | Language | Port |
|---|---|---|---|
| `gateway/` | MCP permission gateway. Authenticates, authorises, routes, emits event. PRD NFR1 (<200ms p95). | Go | 7100 |
| `registry/` | Partner workspaces, agents, per-consumer ACLs. CRUD over Postgres. | Go | 7101 |
| `concierge/` | LLM-driven capability discovery + brokerage. PRD FR18–25. | TypeScript | 7200 |
| `logger/` | Event consumer → interaction history. PRD FR43. | Go | n/a |
| `meter/` | Event consumer → resource accounting. PRD FR44. | Go | n/a |
| `auth/` | OIDC + tenancy claims. Thin shim over Keycloak. | Go / Keycloak | 8080 |

Each service has its own `README.md` describing its job, its API, and how to run it.
