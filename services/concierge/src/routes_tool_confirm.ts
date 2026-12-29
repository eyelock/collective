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
import { ACTION_TOOLS, CONFIRM_GATED_PROPOSE_TOOLS } from "./chat.js";
import type { PendingActionStore } from "./pending_actions.js";

interface ToolActionBody {
  tool?: string;
  confirm_token?: string;
}

// callToolOnce opens a short-lived MCP client for this one call and always
// closes it — these routes are single-shot, unlike the chat loop's
// per-conversation client. The tool's error is a 200 carrying the refusal and
// its reason, so the Partner sees why.
async function callToolOnce(
  mcpFactory: McpClientFactory,
  token: string,
  name: string,
  args: Record<string, unknown>,
): Promise<unknown> {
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
    if (result.isError) {
      const refusal = (typeof body === "object" ? body : null) as {
        status?: unknown;
        reason?: unknown;
      } | null;
      body = {
        status: "refused",
        reason: refusalReason(String(refusal?.status ?? ""), refusal?.reason),
      };
    }
    return body;
  } finally {
    await client.close().catch(() => {
      // best-effort close
    });
  }
}

const ACTION_DONE: Record<string, string> = {
  ask: "Your question was sent.",
  answer: "Your answer was sent.",
  mark_seen: "Marked as seen.",
};

const AWAITING_APPROVAL_REPLY =
  "Your request is waiting for the agent owner's approval. It has not run yet, so there is no need to send it again.";

// refusalReason words why the platform did not accept a confirmed action.
// "unavailable" is a denial, which must read exactly like no match (NFR10).
function refusalReason(status: string, reason: unknown): string {
  if (status === "unavailable") return "I couldn't find a match for that.";
  if (typeof reason === "string" && reason.trim() !== "") return reason;
  if (status === "rate_limited") {
    return "Too many requests — try again shortly.";
  }
  if (status === "denied:partner_payment") {
    return "That agent's runtime did not accept the request because payment is required.";
  }
  return "That could not be done.";
}

// runAction runs one confirmed action exactly as stored. interact returns the
// gateway's own response, so the reply keeps its agent and safeguards. The
// token is spent by now, so a refusal is a 200 carrying the outcome.
async function runAction(
  mcpFactory: McpClientFactory,
  token: string,
  name: string,
  args: Record<string, unknown>,
): Promise<{ status: number; body: unknown }> {
  const client = await mcpFactory(token);
  try {
    await client.listTools();
    let text = "";
    let failed = false;
    const stream = client.experimental.tasks.callToolStream({
      name,
      arguments: args,
    });
    for await (const msg of stream) {
      if (msg.type === "result") {
        failed = Boolean(msg.result.isError);
        text = ((msg.result.content ?? []) as TextContent[])
          .filter((c) => c.type === "text")
          .map((c) => c.text)
          .join("\n");
      } else if (msg.type === "error") {
        failed = true;
      }
    }
    let body: Record<string, unknown> = {};
    try {
      body = JSON.parse(text) as Record<string, unknown>;
    } catch {
      failed = true;
    }
    const status = typeof body.status === "string" ? body.status : "";
    if (status === "pending_approval") {
      return {
        status: 200,
        body: { status: "ok", result: { reply: AWAITING_APPROVAL_REPLY } },
      };
    }
    if (failed || (status !== "" && status !== "ok")) {
      return {
        status: 200,
        body: {
          status: "refused",
          reason: refusalReason(status, body.reason),
        },
      };
    }
    const done = ACTION_DONE[name];
    return {
      status: 200,
      body: done ? { status: "ok", result: { reply: done } } : body,
    };
  } finally {
    await client.close().catch(() => {
      // best-effort close
    });
  }
}

export function registerToolConfirmRoutes(
  fastify: FastifyInstance,
  mcpFactory: McpClientFactory,
  pending: PendingActionStore,
): void {
  // POST /v1/concierge/tools/confirm — runs the stored action, or redeems
  // confirm_token against a propose tool. No model round-trip.
  fastify.post<{ Body: ToolActionBody }>(
    "/v1/concierge/tools/confirm",
    async (req, reply) => {
      const { tool, confirm_token } = req.body ?? {};
      if (tool && confirm_token && ACTION_TOOLS.has(tool)) {
        const action = pending.take(confirm_token, req.partnerId);
        if (!action || action.tool !== tool) {
          reply.code(409);
          return { status: "error", reason: "no longer pending" };
        }
        const done = await runAction(
          mcpFactory,
          req.rawToken,
          tool,
          action.args,
        );
        reply.code(done.status);
        return done.body;
      }
      if (!tool || !confirm_token || !CONFIRM_GATED_PROPOSE_TOOLS.has(tool)) {
        reply.code(400);
        return {
          status: "error",
          reason: "unknown or missing tool/confirm_token",
        };
      }
      reply.code(200);
      return callToolOnce(mcpFactory, req.rawToken, tool, { confirm_token });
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
      if (tool && confirm_token && ACTION_TOOLS.has(tool)) {
        pending.take(confirm_token, req.partnerId);
        return { status: "discarded" };
      }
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
