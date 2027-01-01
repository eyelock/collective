// collective-mcp HTTP transport (ADR-0063).
//
// Exposes the Collective tool catalogue over Streamable HTTP, secured by
// the same Keycloak JWT used by the concierge service. All tool logic
// lives in @collective/mcp-tools — this file is transport wiring and auth.
//
// Endpoints:
//   GET  /.well-known/oauth-authorization-server  OAuth metadata → Keycloak
//   POST /mcp                                     MCP Streamable HTTP
//   GET  /mcp                                     MCP SSE stream
//   DELETE /mcp                                   MCP session teardown
//   GET  /health                                  liveness probe

import { createServer } from "node:http";
import { randomUUID } from "node:crypto";
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { StreamableHTTPServerTransport } from "@modelcontextprotocol/sdk/server/streamableHttp.js";
import {
  InMemoryTaskStore,
  InMemoryTaskMessageQueue,
} from "@modelcontextprotocol/sdk/experimental/tasks";
import {
  registerTools,
  registerResources,
  MyContextCache,
  ProfileEditTokenStore,
  WorkspaceDefaultsTokenStore,
  EscalateEngagementTokenStore,
  NotificationPrefsTokenStore,
  InviteOrAssignRoleTokenStore,
  GrantAgentAclTokenStore,
  ProposalStore,
} from "@collective/mcp-tools";
import pg from "pg";
import { createHttpHandler } from "./handler.js";
import {
  parseIssuerURLs,
  buildJwksByIssuer,
  makeValidateBearer,
} from "./auth.js";
import {
  resolveServiceUrls,
  resourceUriForPayload,
  type NotifyPayload,
} from "./lib.js";

// collective-mcp is an in-mesh service: its calls to concierge/meter are
// server-to-server and must use the INTERNAL *_URL (the public edge routes
// /v1/* to the gateway, which lacks the concierge BFF routes). ADR-0113 amends
// the ADR-0155 "MCP adapters prefer *_PUBLIC_URL" note to out-of-mesh adapters
// (mcp-stdio) only.
const { conciergeUrl: CONCIERGE_URL, meterUrl: METER_URL } = resolveServiceUrls(
  process.env,
);
const OIDC_AUDIENCE = process.env.OIDC_AUDIENCE ?? "collective-platform";
const PORT = Number(process.env.COLLECTIVE_MCP_PORT ?? 7201);
const DATABASE_URL =
  process.env.DATABASE_URL ??
  "postgres://collective:dev@localhost:5432/collective?sslmode=disable";

// ADR-0104: validate against the multi-realm issuer allowlist (OIDC_ISSUER_URLS,
// single OIDC_ISSUER_URL fallback) — the same set the concierge trusts, so a c1
// partner's token forwarded here verifies (issue #239). PRIMARY_ISSUER is the first
// trusted realm, used only for the handler's single-value OAuth metadata hints.
const ISSUER_URLS = parseIssuerURLs();
const PRIMARY_ISSUER = ISSUER_URLS[0];
const JWKS_BY_ISSUER = buildJwksByIssuer(ISSUER_URLS);
const validateBearer = makeValidateBearer(JWKS_BY_ISSUER, OIDC_AUDIENCE);

// Sessions keyed by MCP session ID. partnerId is stored so the subscription
// fan-out (below) can route Postgres NOTIFY payloads to the right session.
const sessions = new Map<
  string,
  {
    transport: StreamableHTTPServerTransport;
    server: McpServer;
    partnerId: string;
  }
>();

// One my_context cache shared by every session this process serves
// (ADR-0167 §3) — deliberately process-level, not per-session, so a
// Partner's repeat calls across separate chat requests still hit it.
const myContextCache = new MyContextCache();

// One update_my_profile propose/confirm token store shared by every session
// (ADR-0170 §3) — same process-level rationale as myContextCache: a confirm
// call is a separate chat turn from its propose, so the token has to outlive
// the session it was minted in.
const profileEditTokens = new ProfileEditTokenStore();

// One set_workspace_defaults propose/confirm token store shared by every
// session (#568) — same process-level rationale as profileEditTokens.
const workspaceDefaultsTokens = new WorkspaceDefaultsTokenStore();

// One escalate_engagement propose/confirm token store shared by every
// session (#569) — same process-level rationale as profileEditTokens.
const escalateEngagementTokens = new EscalateEngagementTokenStore();

// One set_notification_prefs propose/confirm token store shared by every
// session (#567) — same process-level rationale as profileEditTokens.
const notificationPrefsTokens = new NotificationPrefsTokenStore();

// One invite_or_assign_role propose/confirm token store shared by every
// session (#570) — same process-level rationale as profileEditTokens.
const inviteOrAssignRoleTokens = new InviteOrAssignRoleTokenStore();

// One grant_agent_acl propose/confirm token store shared by every session
// (#571) — same process-level rationale as profileEditTokens.
const grantAgentAclTokens = new GrantAgentAclTokenStore();

// One run_evals / save_skill_draft proposal store shared by every session.
const evalProposals = new ProposalStore();

function makeSession(token: string, partnerId: string) {
  const server = new McpServer(
    { name: "collective-mcp", version: "0.0.0" },
    {
      capabilities: {
        logging: {},
        resources: { subscribe: true, listChanged: false },
        tasks: {
          list: {},
          cancel: {},
          requests: { tools: { call: {} } },
        },
      },
      taskStore: new InMemoryTaskStore(),
      taskMessageQueue: new InMemoryTaskMessageQueue(),
    },
  );
  registerTools(
    server,
    token,
    CONCIERGE_URL,
    METER_URL,
    {
      partnerId,
      cache: myContextCache,
    },
    {
      partnerId,
      store: profileEditTokens,
    },
    {
      partnerId,
      store: workspaceDefaultsTokens,
    },
    {
      partnerId,
      store: escalateEngagementTokens,
    },
    {
      partnerId,
      store: notificationPrefsTokens,
    },
    {
      partnerId,
      store: inviteOrAssignRoleTokens,
    },
    {
      partnerId,
      store: grantAgentAclTokens,
    },
    {
      partnerId,
      store: evalProposals,
    },
  );
  registerResources(server, token, CONCIERGE_URL);

  let transport: StreamableHTTPServerTransport;
  transport = new StreamableHTTPServerTransport({
    sessionIdGenerator: () => randomUUID(),
    onsessioninitialized: (sid) => {
      sessions.set(sid, { transport, server, partnerId });
    },
    onsessionclosed: (sid) => {
      sessions.delete(sid);
    },
  });

  server.connect(transport);
  return { transport, server };
}

const httpServer = createServer(
  createHttpHandler(
    { baseUrl: `http://localhost:${PORT}`, oidcIssuer: PRIMARY_ISSUER },
    {
      validateToken: validateBearer,
      getOrMakeSession: (auth, sessionId) =>
        (sessionId ? sessions.get(sessionId) : undefined) ??
        makeSession(auth.token, auth.partnerId),
    },
  ),
);

// ── Subscription fan-out via Postgres LISTEN/NOTIFY ───────────────────────
//
// A dedicated pg client holds a LISTEN connection for the `mcp_resource_updated`
// channel. Database triggers on notifications, questions, pending_interactions,
// and forum_posts fire NOTIFY with a JSONB payload that identifies the affected
// partner and resource type. The fan-out loop looks up all active sessions for
// that partner and emits notifications/resources/updated via each session's
// MCP server instance (ADR-0065).

async function startSubscriptionListener(): Promise<void> {
  const listener = new pg.Client({ connectionString: DATABASE_URL });
  try {
    await listener.connect();
    await listener.query("LISTEN mcp_resource_updated");
    console.log("collective-mcp subscription listener connected");
  } catch (err) {
    console.error(
      "collective-mcp subscription listener failed to connect:",
      err,
    );
    return;
  }

  listener.on("notification", (msg) => {
    if (!msg.payload) return;
    let payload: NotifyPayload;
    try {
      payload = JSON.parse(msg.payload) as NotifyPayload;
    } catch {
      return;
    }

    const uri = resourceUriForPayload(payload);
    if (!uri) return;

    for (const session of sessions.values()) {
      // Partner-scoped resources: only notify the affected partner's sessions.
      // Discussion messages: fan out to all sessions — the SDK delivers only to
      // clients that subscribed to that specific discussion URI.
      if ("partner_id" in payload && session.partnerId !== payload.partner_id)
        continue;
      session.server.server.sendResourceUpdated({ uri }).catch(() => {});
    }
  });

  listener.on("error", (err) => {
    console.error("collective-mcp subscription listener error:", err);
  });
}

void startSubscriptionListener();

httpServer.listen(PORT, () => {
  console.log(
    `collective-mcp (http) listening on :${PORT}  concierge=${CONCIERGE_URL}  meter=${METER_URL}  issuers=${ISSUER_URLS.join(",")}`,
  );
});
