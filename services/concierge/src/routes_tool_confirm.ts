// routes_tool_confirm.ts — the generic Confirm/Discard backing for a
// diff-card turn (#575, generalising ADR-0168's confirm-card mechanism
// beyond hand-offs and ADR-0170 §3's update_my_profile pilot). Both routes
// are deliberately tool-agnostic: {tool, confirm_token} names which
// registered confirm-gated propose tool's outstanding token to act on, so a
// future tool (notification prefs, workspace defaults) reuses this same pair
// of endpoints rather than growing its own.
//
// Neither route talks to the model — confirming/discarding a diff card is a
// deterministic MCP tool call, not a fresh chat turn, so there is nothing for
// the model to paraphrase, drop, or re-decide.
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import type { FastifyInstance } from "fastify/types/instance";
import type { TextContent } from "@modelcontextprotocol/sdk/types.js";
import type { McpClientFactory } from "./chat.js";
import { CONFIRM_GATED_PROPOSE_TOOLS } from "./chat.js";

interface ToolActionBody {
  tool?: string;
  confirm_token?: string;
}

// callToolOnce opens a short-lived MCP client for this one call and always
// closes it — these routes are single-shot, unlike the chat loop's
// per-conversation client.
async function callToolOnce(
  mcpFactory: McpClientFactory,
  token: string,
  name: string,
  args: Record<string, unknown>,
): Promise<{ status: number; body: unknown }> {
  const client = await mcpFactory(token);
  try {
    const result = await client.callTool({ name, arguments: args });
    const blocks = (result.content ?? []) as TextContent[];
    const text = blocks
      .filter((c) => c.type === "text")
      .map((c) => c.text)
      .join("\n");
    let body: unknown = text;
    try {
      body = JSON.parse(text);
    } catch {
      // non-JSON tool output — return the raw text
    }
    return { status: result.isError ? 502 : 200, body };
  } finally {
    await client.close().catch(() => {
      // best-effort close
    });
  }
}

export function registerToolConfirmRoutes(
  fastify: FastifyInstance,
  mcpFactory: McpClientFactory,
): void {
  // POST /v1/concierge/tools/confirm — redeems confirm_token against `tool`,
  // performing the tool's real write. No model round-trip.
  fastify.post<{ Body: ToolActionBody }>(
    "/v1/concierge/tools/confirm",
    async (req, reply) => {
      const { tool, confirm_token } = req.body ?? {};
      if (!tool || !confirm_token || !CONFIRM_GATED_PROPOSE_TOOLS.has(tool)) {
        reply.code(400);
        return {
          status: "error",
          reason: "unknown or missing tool/confirm_token",
        };
      }
      const { status, body } = await callToolOnce(
        mcpFactory,
        req.rawToken,
        tool,
        { confirm_token },
      );
      reply.code(status);
      return body;
    },
  );

  // POST /v1/concierge/tools/discard — invalidates confirm_token without
  // acting on it. Every confirm-gated propose tool accepts the same
  // discard_token argument alongside confirm_token, consuming (and so
  // invalidating) the token via its own store without performing the write.
  fastify.post<{ Body: ToolActionBody }>(
    "/v1/concierge/tools/discard",
    async (req, reply) => {
      const { tool, confirm_token } = req.body ?? {};
      if (!tool || !confirm_token || !CONFIRM_GATED_PROPOSE_TOOLS.has(tool)) {
        reply.code(400);
        return {
          status: "error",
          reason: "unknown or missing tool/confirm_token",
        };
      }
      await callToolOnce(mcpFactory, req.rawToken, tool, {
        discard_token: confirm_token,
      });
      reply.code(200);
      return { status: "discarded" };
    },
  );
}
