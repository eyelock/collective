# Collective — Architecture Diagram

```mermaid
graph TD
    subgraph "Clients & Adapters"
        CLI["CLI\n(Go Stdlib)\n:7100-7300"]
        TermQ["TermQ\n(Native macOS Terminal)\nMCP Stdio Transport"]
        Web["Web UI\n(Go + htmx)\n:7500"]
        YNH["YNH Harness\n(External)\nPlugin Discovery"]
    end

    subgraph "Auth"
        Keycloak["Keycloak\nOIDC IdP :8080\nRealm: collective\nJWT + Custom Claims"]
    end

    subgraph "Collective Platform"
        subgraph "API Layer"
            Concierge["Concierge\n(TypeScript, Fastify)\n:7200\nDiscovery + Brokerage\nAI-driven capability search"]
            Gateway["MCP Permission Gateway\n(Go) :7100\nAuthn + Authz\nAgent invocation\nEvent emission\nSafeguards wrapper"]
        end

        subgraph "Data & Service Layer"
            Registry["Registry\n(Go) :7101\nAgent + ACL source of truth\nWorkspace + Partner mgmt"]
            Meter["Meter\n(Go) :7300\nUsage projections\nCost distribution"]
            Logger["Logger\n(Go)\nOutbox consumer\nInteraction audit trail"]
            Notifier["Notifier\n(Go) :7400\nQuestion/Answer notifications\nChannel delivery"]
        end

        subgraph "MCP Adapters"
            CollectiveMCP["collective-mcp\n(TypeScript) :7201\nStreamable HTTP transport\nMCP tool catalogue"]
            MCPSTDIO["mcp-stdio\n(TypeScript)\nStdio transport\nFor TermQ / Cursor / Claude Code"]
            MCPTools["mcp-tools\n(TypeScript, Shared)\nUnified tool catalogue\nacross platform"]
        end

        subgraph "Secondary Services"
            Web2["Web Service\n(Go) :7500\nhtmx-rendered Partner UI\nOIDC redirect flow"]
            MockRuntime["Mock Runtime\n(Go) :7600\nPartner-hosted agent simulator\nDev/testing only"]
        end
    end

    subgraph "Data Layer"
        Postgres["PostgreSQL :5432\noutbox_events / interactions\nusage_aggregates\nagents / agent_acls\npartners / workspaces\nnotifications / questions\nreview_threads / plugins\nskills / workspace_keys"]
        GreenMail["GreenMail\n:1025 SMTP / :3143 IMAP\nEmail catcher (dev)"]
    end

    subgraph "External"
        ExternalMCP["External MCP Clients\n(Claude Code, Cursor, etc)"]
        Partners["Partner Workspaces\n(Remote Agent Runtimes)"]
    end

    CLI -->|POST /v1/concierge/broker JWT Bearer| Concierge
    Web -->|Session + Bearer| Concierge
    Web -->|Query agents/workspaces| Registry
    Web -->|Query usage/notifications| Meter
    TermQ -->|MCP Stdio JSON-RPC| MCPSTDIO
    MCPSTDIO -->|Internal call| Concierge

    Concierge -->|GET /v1/agents?q= Bearer forwarded| Registry
    Concierge -->|POST /v1/concierge/broker Bearer forwarded| Gateway

    Gateway -->|GET /v1/agents/:id/access ?caller=uuid| Registry
    Gateway -->|INSERT outbox_events same tx| Postgres

    Concierge -->|jose.jwtVerify Fetch JWKS| Keycloak
    Gateway -->|jwt.Parse + Verify Cached JWKS| Keycloak
    Web -->|OIDC Redirect Authorization code flow| Keycloak
    CollectiveMCP -->|jwtVerify Bearer token| Keycloak

    Logger -->|Poll outbox_events WHERE processed_at IS NULL| Postgres
    Logger -->|INSERT interactions Mark processed_at| Postgres

    Meter -->|Read interactions WHERE recorded_at > checkpoint| Postgres
    Meter -->|UPSERT usage_aggregates Advance checkpoint| Postgres

    Notifier -->|Read interactions Derive notifications| Postgres
    Notifier -->|INSERT notifications idempotent| Postgres

    CollectiveMCP -->|Expose tools| MCPTools
    MCPSTDIO -->|Expose tools| MCPTools
    ExternalMCP -->|Subscribe via MCP Streamable HTTP| CollectiveMCP

    Gateway -->|GET /v1/agents/:id/export marketplace bundle| YNH
    YNH -->|Clone via HTTP Basic + PAT Git fetch| Registry

    Gateway -->|POST invocation + call-token JWT| Partners
    Partners -->|Verify call-token Against JWKS| Keycloak

    Notifier -->|SMTP SEND| GreenMail

    classDef client fill:#e1f5ff,stroke:#01579b,color:#000
    classDef api fill:#fff3e0,stroke:#e65100,color:#000
    classDef service fill:#f3e5f5,stroke:#4a148c,color:#000
    classDef mcp fill:#e8f5e9,stroke:#1b5e20,color:#000
    classDef data fill:#fce4ec,stroke:#880e4f,color:#000
    classDef external fill:#ede7f6,stroke:#311b92,color:#000

    class CLI,TermQ,Web,YNH client
    class Concierge,Gateway api
    class Registry,Meter,Logger,Notifier,Web2,MockRuntime service
    class CollectiveMCP,MCPSTDIO,MCPTools mcp
    class Postgres,GreenMail data
    class ExternalMCP,Partners,Keycloak external
```

## Service Descriptions

| Service | Role |
|---------|------|
| **CLI** | Partner-facing Go CLI. Password-grant OIDC login, JWT caching, commands for discovery/brokerage/usage/Q&A. Reference implementation of the Collective protocol. |
| **TermQ** | Native macOS terminal that speaks MCP stdio. Connects to Collective via `mcp-stdio`, no custom integration needed. |
| **Web UI** | Go + htmx server-rendered Partner UI. OIDC redirect auth, server-side sessions, proxies all API calls on behalf of the logged-in user. |
| **YNH Harness** | External plugin distribution platform. Agents export as YNH plugins; access remains gated by the live collective. |
| **Concierge** | TypeScript/Fastify front door. Orchestrates discovery (registry search), capability probes, and brokerage (gateway invocation). Uses Claude SDK for natural-language discovery. Owns no database. |
| **MCP Permission Gateway** | Single enforcement point for every agent interaction. Authenticates JWT, resolves ACL, determines engagement level, invokes agent, emits outbox event, wraps assistant responses with mandatory safeguards. |
| **Registry** | Source of truth for agents, workspaces, ACLs, plugins, skills, and partner tokens. |
| **Logger** | Drains `outbox_events` → `interactions` every 500ms. Restart-safe via `processed_at` flag. |
| **Meter** | Projects per-(caller, agent, day) usage counts from `interactions` into `usage_aggregates`. Restart-safe via checkpoint. Exposes usage query + cost distribution endpoints. |
| **Notifier** | Reads `interactions`, derives notifications, delivers via channel adapters (email/Slack/web). Idempotent via unique index. |
| **collective-mcp** | Streamable HTTP MCP transport secured by Bearer token. Used by Claude Code, Cursor, web MCP clients. |
| **mcp-stdio** | Pure MCP stdio transport for TermQ/Cursor/Claude Code (local). Same tool catalogue as collective-mcp. |
| **mcp-tools** | Shared TypeScript library of the MCP tools consumed by both transports. |
| **Mock Runtime** | Dev-only agent runtime simulator. Verifies call-token JWTs before responding. |
| **PostgreSQL** | Single shared Postgres 16 instance. Schema managed via goose migrations. Outbox pattern ensures event atomicity. |
| **Keycloak** | OIDC IdP for the `collective` realm. Custom claims: `partner_id`, `collective_id`. JWKS validated independently by Concierge and Gateway. |

## Key Architectural Decisions

1. **Polyglot**: Go services + TypeScript MCP adapters, unified via `go.work` and `pnpm-workspace.yaml`.
2. **Postgres outbox pattern**: Event emission is atomic with state changes. Gateway is sole producer; Logger is sole outbox consumer.
3. **Two independent JWT validations**: Concierge + Gateway both validate the same token against Keycloak JWKS.
4. **Single registry hop per interaction**: Gateway resolves agent metadata + ACL in one call.
5. **Safeguards at the gateway**: AI declaration, guidance disclaimer, source attribution, escalation path — enforced for every assistant-level interaction, bypass-proof.
6. **Restart-safe consumers**: Logger (`processed_at`), Meter (`meter_checkpoint`), Notifier (`notifier_checkpoint`; `notified_at` per row for bookings) — never double-count.
