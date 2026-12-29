// tools_brokerage.ts — interact + ask task-based tools (ADR-0064).
// Called by registerTools() in tools.ts with shared auth headers + log helper.
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import type {
  CreateTaskRequestHandlerExtra,
  TaskRequestHandlerExtra,
} from "@modelcontextprotocol/sdk/experimental/tasks";
import { z } from "zod";
import { readJson } from "./http.js";
import { fail, failureReason, refusalBody, type ToolResult } from "./result.js";

export type LogFn = (
  level: "debug" | "info" | "warning" | "error",
  data: unknown,
) => void;

type InteractArgs = {
  agent_id: string;
  engagement_level?: string;
  payload?: Record<string, unknown>;
};

type AskArgs = { agent_id: string; question: string };

// brokerResultText turns a /v1/concierge/broker response into the text stored as the task
// result the model reads. A denial (HTTP 403 or status:"denied") is collapsed to
// a neutral, reason-free directive: the gateway's denial reason (and the agent's
// restriction/owner) must never reach the model, or it will paraphrase it and
// leak ACL detail (NFR10). Denied and absent must look identical downstream — the
// model is told to present "no match" and not explain why.
export function brokerResultText(httpStatus: number, body: unknown): string {
  const status =
    body && typeof body === "object"
      ? (body as Record<string, unknown>).status
      : undefined;
  if (httpStatus === 403 || status === "denied") {
    return JSON.stringify({
      status: "unavailable",
      guidance:
        "This agent is not available to you. Tell the Partner you couldn't find a match for that — do not say why, and do not name any restriction or owner (NFR10).",
    });
  }
  return JSON.stringify(body, null, 2);
}

// The Concierge's card words these two itself when there is no reason
// (services/concierge/src/routes_tool_confirm.ts). Every refusal here has a
// reason, so they are the same sentences.
const STATUS_REASONS: Record<string, string> = {
  rate_limited: "Too many requests — try again shortly.",
  "denied:partner_payment":
    "That agent's runtime did not accept the request because payment is required.",
};

// reasonedBody gives a refused broker answer a reason if it has none. A failed
// run has its words in result.error, which the gateway writes itself and never
// fills with exception text.
function reasonedBody(r: Response, body: unknown): unknown {
  const b = (body ?? {}) as Record<string, unknown>;
  if (typeof b.status !== "string") return refusalBody(r.status, body);
  if (typeof b.reason === "string" && b.reason !== "") return body;
  const said = (b.result as { error?: unknown } | null | undefined)?.error;
  const reason =
    STATUS_REASONS[b.status] ??
    (typeof said === "string" && said !== ""
      ? said
      : r.ok
        ? "the agent did not answer"
        : refusalBody(r.status, body).reason);
  return { ...b, reason };
}

// brokerResult is the tool result for a broker answer. The gateway answers 200
// for some refusals, so the HTTP status is not enough: only "ok" and
// "pending_approval" are a success.
function brokerResult(r: Response, body: unknown): ToolResult {
  const status = (body as { status?: unknown } | null)?.status;
  const refused = !r.ok || (status !== "ok" && status !== "pending_approval");
  const text = brokerResultText(
    r.status,
    refused ? reasonedBody(r, body) : body,
  );
  return {
    content: [{ type: "text", text }],
    ...(refused ? { isError: true } : {}),
  };
}

// The SDK answers tasks/cancel by marking the task cancelled in its store and
// tells the tool nothing, so the store is checked this often while the backend
// call is open (#186).
const CANCEL_POLL_MS = 250;

type Broker = {
  url: string;
  headers: Record<string, string>;
  log: LogFn;
};

// runBrokerTask makes a task's backend call and stores the outcome on the task.
// Cancelling the task aborts the call, and nothing is stored after that.
async function runBrokerTask(
  tool: "interact" | "ask",
  taskId: string,
  { taskStore: store, signal: requestSignal }: CreateTaskRequestHandlerExtra,
  { url, headers, log }: Broker,
  request: Record<string, unknown>,
): Promise<void> {
  const taskCancel = new AbortController();
  const isCancelled = () =>
    store.getTask(taskId).then(
      (t) => t.status === "cancelled",
      () => false,
    );
  const watch = setInterval(async () => {
    if (await isCancelled()) taskCancel.abort();
  }, CANCEL_POLL_MS);

  try {
    const r = await fetch(url, {
      method: "POST",
      headers,
      body: JSON.stringify(request),
      // requestSignal covers a client without task support, whose original
      // request stays open and is the thing it cancels.
      signal: AbortSignal.any([requestSignal, taskCancel.signal]),
    });
    const body = await readJson(r);
    // A refusal is stored as "completed" with isError. The MCP specification
    // calls for a failed task, but the SDK client never fetches the result of
    // one, so the reason would be lost.
    await store.storeTaskResult(taskId, "completed", brokerResult(r, body));
  } catch (err) {
    // Also reached when the answer arrives before the next check: the store
    // refuses a result for a cancelled task.
    if (await isCancelled()) return;
    if (requestSignal.aborted) {
      await store
        .updateTaskStatus(taskId, "cancelled", "Cancelled by client")
        .catch(() => {});
    } else {
      const reason = failureReason(tool, err);
      log("error", { tool, error: reason });
      await store
        .storeTaskResult(taskId, "completed", fail(reason))
        .catch(() => {});
    }
  } finally {
    clearInterval(watch);
  }
}

// registerBrokerageTools wires the interact and ask task-based tools onto
// the given McpServer. Both tools resolve asynchronously via MCP task polling
// (ADR-0064). jsonHeaders must include Authorization + Content-Type.
export function registerBrokerageTools(
  server: McpServer,
  jsonHeaders: Record<string, string>,
  base: string,
  log: LogFn,
): void {
  const broker: Broker = {
    url: `${base}/v1/concierge/broker`,
    headers: jsonHeaders,
    log,
  };

  server.experimental.tasks.registerToolTask(
    "interact",
    {
      title: "Interact with Agent",
      description:
        "Broker a call to a registered agent via the gateway. engagement_level controls the interaction type: assistant (default), probe, question, or consultancy. A denial, refusal or failure comes back with isError: true and a status to branch on; a denial gives no reason. Long-running LLM agents resolve asynchronously via MCP task polling.",
      inputSchema: {
        agent_id: z.string().describe("UUID of the registered agent"),
        engagement_level: z
          .enum(["probe", "assistant", "question", "consultancy"])
          .optional()
          .describe("interaction type — defaults to assistant"),
        payload: z
          .record(z.string(), z.unknown())
          .optional()
          .describe("agent-specific request payload"),
      },
      execution: { taskSupport: "optional" },
    },
    {
      createTask: async (
        { agent_id, engagement_level = "assistant", payload }: InteractArgs,
        extra: CreateTaskRequestHandlerExtra,
      ) => {
        log("info", {
          tool: "interact",
          agent_id,
          engagement_level,
          mode: "task",
        });
        const task = await extra.taskStore.createTask({
          ttl: 15 * 60 * 1000,
          pollInterval: 2000,
        });

        void runBrokerTask("interact", task.taskId, extra, broker, {
          agent_id,
          engagement_level,
          payload: payload ?? {},
        });

        return { task };
      },

      getTask: async (_args: InteractArgs, extra: TaskRequestHandlerExtra) => {
        return extra.taskStore.getTask(extra.taskId);
      },

      getTaskResult: async (
        _args: InteractArgs,
        extra: TaskRequestHandlerExtra,
      ) => {
        return extra.taskStore.getTaskResult(
          extra.taskId,
        ) as Promise<ToolResult>;
      },
    },
  );

  server.experimental.tasks.registerToolTask(
    "ask",
    {
      title: "Ask Agent",
      description:
        "Submit a brief, goodwill question to a Partner via their agent for async reply. The agent is NOT invoked — the target Partner answers later. Returns a question_id. Resolves asynchronously via MCP task polling.",
      inputSchema: {
        agent_id: z.string().describe("UUID of the target agent"),
        question: z.string().describe("the question text"),
      },
      execution: { taskSupport: "optional" },
    },
    {
      createTask: async (
        { agent_id, question }: AskArgs,
        extra: CreateTaskRequestHandlerExtra,
      ) => {
        log("info", { tool: "ask", agent_id, mode: "task" });
        const task = await extra.taskStore.createTask({
          ttl: 15 * 60 * 1000,
          pollInterval: 2000,
        });

        void runBrokerTask("ask", task.taskId, extra, broker, {
          agent_id,
          engagement_level: "question",
          payload: { question },
        });

        return { task };
      },

      getTask: async (_args: AskArgs, extra: TaskRequestHandlerExtra) => {
        return extra.taskStore.getTask(extra.taskId);
      },

      getTaskResult: async (_args: AskArgs, extra: TaskRequestHandlerExtra) => {
        return extra.taskStore.getTaskResult(
          extra.taskId,
        ) as Promise<ToolResult>;
      },
    },
  );
}
