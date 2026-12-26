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
import type { Variables } from "@modelcontextprotocol/sdk/shared/uriTemplate.js";
import type { RequestHandlerExtra } from "@modelcontextprotocol/sdk/shared/protocol.js";
import type {
  ServerRequest,
  ServerNotification,
} from "@modelcontextprotocol/sdk/types.js";
import { readJson } from "./http.js";
import { pathId } from "./ids.js";

type Extra = RequestHandlerExtra<ServerRequest, ServerNotification>;

function textContent(uri: string, body: unknown) {
  return {
    contents: [
      {
        uri,
        mimeType: "application/json",
        text: JSON.stringify(body, null, 2),
      },
    ],
  };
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
      const r = await fetch(`${base}/v1/notifications`, {
        headers: auth,
        signal: extra.signal,
      });
      return textContent(uri.toString(), await readJson(r));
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
      const r = await fetch(`${base}/v1/inbox`, {
        headers: auth,
        signal: extra.signal,
      });
      return textContent(uri.toString(), await readJson(r));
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
      const r = await fetch(`${base}/v1/interactions`, {
        headers: auth,
        signal: extra.signal,
      });
      return textContent(uri.toString(), await readJson(r));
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
      const r = await fetch(`${base}/v1/members`, {
        headers: auth,
        signal: extra.signal,
      });
      return textContent(uri.toString(), await readJson(r));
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
      const r = await fetch(`${base}/v1/agents/${id}`, {
        headers: auth,
        signal: extra.signal,
      });
      return textContent(uri.toString(), await readJson(r));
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
      const r = await fetch(`${base}/v1/questions/${id}`, {
        headers: auth,
        signal: extra.signal,
      });
      return textContent(uri.toString(), await readJson(r));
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
      const r = await fetch(`${base}/v1/discussions/${id}`, {
        headers: auth,
        signal: extra.signal,
      });
      return textContent(uri.toString(), await readJson(r));
    },
  );
}
