// tools_brokerage.ts — interact + ask task-based tools (ADR-0064).
// Called by registerTools() in tools.ts with shared auth headers + log helper.
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import type {
  CreateTaskRequestHandlerExtra,
  TaskRequestHandlerExtra,
} from "@modelcontextprotocol/sdk/experimental/tasks";
import { z } from "zod";
import { readJson } from "./http.js";

type ToolResult = {
  content: Array<{ type: "text"; text: string }>;
  isError?: boolean;
};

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

// registerBrokerageTools wires the interact and ask task-based tools onto
// the given McpServer. Both tools resolve asynchronously via MCP task polling
// (ADR-0064). jsonHeaders must include Authorization + Content-Type.
export function registerBrokerageTools(
  server: McpServer,
  jsonHeaders: Record<string, string>,
  base: string,
  log: LogFn,
): void {
  server.experimental.tasks.registerToolTask(
    "interact",
    {
      title: "Interact with Agent",
      description:
        "Broker a call to a registered agent via the gateway. engagement_level controls the interaction type: assistant (default), probe, question, or consultancy. A 403 denial flows through as structured data — never as an MCP error — so the calling agent can branch on status. Long-running LLM agents resolve asynchronously via MCP task polling.",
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
        const store = extra.taskStore;
        const sig = extra.signal;

        void (async () => {
          try {
            const r = await fetch(`${base}/v1/concierge/broker`, {
              method: "POST",
              headers: jsonHeaders,
              body: JSON.stringify({
                agent_id,
                engagement_level,
                payload: payload ?? {},
              }),
              signal: sig,
            });
            const body = await readJson(r);
            await store.storeTaskResult(task.taskId, "completed", {
              content: [
                { type: "text", text: brokerResultText(r.status, body) },
              ],
            });
          } catch (err) {
            if (sig?.aborted) {
              await store
                .updateTaskStatus(
                  task.taskId,
                  "cancelled",
                  "Cancelled by client",
                )
                .catch(() => {});
            } else {
              log("error", { tool: "interact", error: String(err) });
              await store
                .storeTaskResult(task.taskId, "failed", {
                  content: [
                    {
                      type: "text",
                      text: JSON.stringify({ error: String(err) }),
                    },
                  ],
                  isError: true,
                })
                .catch(() => {});
            }
          }
        })();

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
        const store = extra.taskStore;
        const sig = extra.signal;

        void (async () => {
          try {
            const r = await fetch(`${base}/v1/concierge/broker`, {
              method: "POST",
              headers: jsonHeaders,
              body: JSON.stringify({
                agent_id,
                engagement_level: "question",
                payload: { question },
              }),
              signal: sig,
            });
            const body = await readJson(r);
            await store.storeTaskResult(task.taskId, "completed", {
              content: [
                { type: "text", text: brokerResultText(r.status, body) },
              ],
            });
          } catch (err) {
            if (sig?.aborted) {
              await store
                .updateTaskStatus(
                  task.taskId,
                  "cancelled",
                  "Cancelled by client",
                )
                .catch(() => {});
            } else {
              log("error", { tool: "ask", error: String(err) });
              await store
                .storeTaskResult(task.taskId, "failed", {
                  content: [
                    {
                      type: "text",
                      text: JSON.stringify({ error: String(err) }),
                    },
                  ],
                  isError: true,
                })
                .catch(() => {});
            }
          }
        })();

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
