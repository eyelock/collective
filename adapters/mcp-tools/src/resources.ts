// Canonical MCP resource catalogue for the Collective platform (ADR-0065).
//
// registerResources wires every Collective resource and resourceTemplate onto
// the McpServer instance. Both transport binaries call this function; the
// subscription push machinery lives separately in the HTTP adapter.
//
// All reads proxy through the concierge service (RBAC + tenant scoping,
// ADR-0031), except forum threads which also route via concierge.
// URIs follow the `collective://` custom scheme; collective_id never appears
// (ADR-0021) — scoping is enforced via the Bearer token.

import {
  McpServer,
  ResourceTemplate,
} from "@modelcontextprotocol/sdk/server/mcp.js";
import { ErrorCode } from "@modelcontextprotocol/sdk/types.js";
import type { Variables } from "@modelcontextprotocol/sdk/shared/uriTemplate.js";
import type { RequestHandlerExtra } from "@modelcontextprotocol/sdk/shared/protocol.js";
import type {
  ServerRequest,
  ServerNotification,
} from "@modelcontextprotocol/sdk/types.js";
import { readJson } from "./http.js";
import { pathId } from "./ids.js";

type Extra = RequestHandlerExtra<ServerRequest, ServerNotification>;

// The 2025-11-25 specification's code for a resource that is not there. The SDK
// has no constant for it. The 2026-07-28 revision replaces it with -32602.
const RESOURCE_NOT_FOUND = -32002;

// The SDK sends a thrown error's code, message and data as the JSON-RPC error.
// Its McpError puts "MCP error <code>:" into the message, so it is not used.
class ResourceError extends Error {
  constructor(
    readonly code: number,
    message: string,
    readonly data: { uri: string },
  ) {
    super(message);
  }
}

// read is the one way a resource reaches the backend. The status is checked
// before the body is used, so a refusal or a failure is never returned as the
// resource's content. A 403 and a 404 read the same: a denial gives nothing
// away. Every other failure says nothing either; the detail can hold internal
// addresses and body snippets, so it goes to the process log only.
async function read(uri: URL, url: string, init: RequestInit) {
  const href = uri.toString();
  let status: number | undefined;
  try {
    const r = await fetch(url, init);
    status = r.status;
    if (!r.ok) {
      throw new Error(`HTTP ${status}: ${(await r.text()).slice(0, 200)}`);
    }
    return {
      contents: [
        {
          uri: href,
          mimeType: "application/json",
          text: JSON.stringify(await readJson(r), null, 2),
        },
      ],
    };
  } catch (err) {
    console.error(`mcp-tools: resource ${href} failed:`, err);
    if (status === 403 || status === 404) {
      throw new ResourceError(RESOURCE_NOT_FOUND, "Resource not found", {
        uri: href,
      });
    }
    throw new ResourceError(
      ErrorCode.InternalError,
      "the resource could not be read",
      { uri: href },
    );
  }
}

export function registerResources(
  server: McpServer,
  token: string,
  conciergeUrl: string,
): void {
  const base = conciergeUrl.replace(/\/$/, "");
  const auth = { Authorization: `Bearer ${token}` };

  // ── Static subscribable resources ──────────────────────────────────────────

  server.registerResource(
    "notifications",
    "collective://notifications",
    {
      title: "Notifications",
      description:
        "The authenticated Partner's notification stream. Subscribe to receive a push when new notifications arrive.",
      mimeType: "application/json",
    },
    async (uri: URL, extra: Extra) => {
      return read(uri, `${base}/v1/notifications`, {
        headers: auth,
        signal: extra.signal,
      });
    },
  );

  server.registerResource(
    "inbox",
    "collective://inbox",
    {
      title: "Inbox",
      description:
        "Open questions targeting the authenticated Partner. Subscribe to receive a push when a new question arrives.",
      mimeType: "application/json",
    },
    async (uri: URL, extra: Extra) => {
      return read(uri, `${base}/v1/inbox`, {
        headers: auth,
        signal: extra.signal,
      });
    },
  );

  server.registerResource(
    "requests",
    "collective://requests",
    {
      title: "Pending Requests",
      description:
        "Interactions pending the Partner's approval (ADR-0054). Subscribe to receive a push when a new request arrives.",
      mimeType: "application/json",
    },
    async (uri: URL, extra: Extra) => {
      return read(uri, `${base}/v1/interactions`, {
        headers: auth,
        signal: extra.signal,
      });
    },
  );

  server.registerResource(
    "members",
    "collective://members",
    {
      title: "Members",
      description: "Collective member directory (username + partner_id).",
      mimeType: "application/json",
    },
    async (uri: URL, extra: Extra) => {
      return read(uri, `${base}/v1/members`, {
        headers: auth,
        signal: extra.signal,
      });
    },
  );

  // ── Resource templates ─────────────────────────────────────────────────────

  server.registerResource(
    "agent",
    new ResourceTemplate("collective://agents/{agent_id}", { list: undefined }),
    {
      title: "Agent Profile",
      description:
        "Full profile for a specific agent by UUID. Use before calling interact to load agent context.",
      mimeType: "application/json",
    },
    async (uri: URL, variables: Variables, extra: Extra) => {
      const id = pathId("agent_id", variables["agent_id"]);
      return read(uri, `${base}/v1/agents/${id}`, {
        headers: auth,
        signal: extra.signal,
      });
    },
  );

  server.registerResource(
    "question",
    new ResourceTemplate("collective://questions/{question_id}", {
      list: undefined,
    }),
    {
      title: "Question",
      description:
        "A question and its answer (if answered). Visible to the asker and the target Partner only.",
      mimeType: "application/json",
    },
    async (uri: URL, variables: Variables, extra: Extra) => {
      const id = pathId("question_id", variables["question_id"]);
      return read(uri, `${base}/v1/questions/${id}`, {
        headers: auth,
        signal: extra.signal,
      });
    },
  );

  server.registerResource(
    "forum-discussion",
    new ResourceTemplate("collective://forums/discussions/{discussion_id}", {
      list: undefined,
    }),
    {
      title: "Forum Discussion",
      description:
        "A forum discussion and its messages. Subscribe to receive a push when a new message is posted.",
      mimeType: "application/json",
    },
    async (uri: URL, variables: Variables, extra: Extra) => {
      const id = pathId("discussion_id", variables["discussion_id"]);
      return read(uri, `${base}/v1/discussions/${id}`, {
        headers: auth,
        signal: extra.signal,
      });
    },
  );
}
