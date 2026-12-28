import { describe, it, expect, vi } from "vitest";
import Fastify from "fastify";
import type { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { registerToolConfirmRoutes } from "./routes_tool_confirm.js";
import { PendingActionStore } from "./pending_actions.js";
import "./fastify-types.js";

async function setup(reply: Record<string, unknown> = { status: "ok" }) {
  const callToolStream = vi.fn().mockImplementation(async function* () {
    yield {
      type: "result",
      result: { content: [{ type: "text", text: JSON.stringify(reply) }] },
    };
  });
  const client = {
    listTools: vi.fn().mockResolvedValue({ tools: [] }),
    experimental: { tasks: { callToolStream } },
    close: vi.fn().mockResolvedValue(undefined),
  } as unknown as Client;
  const store = new PendingActionStore();
  const app = Fastify();
  app.addHook("onRequest", async (req) => {
    req.partnerId = String(req.headers["x-partner"] ?? "partner-1");
    req.rawToken = "tok";
  });
  registerToolConfirmRoutes(app, async () => client, store);
  await app.ready();
  const args = { agent_id: "a1", question: "Are you free?" };
  const token = store.put({ partnerId: "partner-1", tool: "ask", args });
  const post = (path: string, partner = "partner-1", tool = "ask") =>
    app.inject({
      method: "POST",
      url: `/v1/concierge/tools/${path}`,
      headers: { "x-partner": partner },
      payload: { tool, confirm_token: token },
    });
  return { post, callToolStream, args };
}

describe("confirming an action card", () => {
  it("runs exactly the stored call, once", async () => {
    const { post, callToolStream, args } = await setup();
    const first = await post("confirm");
    expect(first.statusCode).toBe(200);
    expect(first.json()).toEqual({
      status: "ok",
      result: { reply: "Your question was sent." },
    });
    expect((await post("confirm")).statusCode).toBe(409);
    expect(callToolStream).toHaveBeenCalledTimes(1);
    expect(callToolStream).toHaveBeenCalledWith({
      name: "ask",
      arguments: args,
    });
  });

  it("is only for the Partner the card was shown to", async () => {
    const { post, callToolStream } = await setup();
    expect((await post("confirm", "partner-2")).statusCode).toBe(409);
    expect(callToolStream).not.toHaveBeenCalled();
    expect((await post("confirm")).statusCode).toBe(200);
  });

  it("runs nothing after Discard", async () => {
    const { post, callToolStream } = await setup();
    expect((await post("discard")).statusCode).toBe(200);
    expect((await post("confirm")).statusCode).toBe(409);
    expect(callToolStream).not.toHaveBeenCalled();
  });

  it.each([
    [{ status: "unavailable" }, "I couldn't find a match for that."],
    [{ status: "error", reason: "out of credit" }, "out of credit"],
    [
      {
        status: "not_taking_requests",
        reason: "this agent is not taking requests at the moment",
      },
      "this agent is not taking requests at the moment",
    ],
    [{ status: "rate_limited" }, "Too many requests — try again shortly."],
  ])("reports why %o was not accepted", async (answer, reason) => {
    const { post } = await setup(answer);
    const res = await post("confirm");
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual({ status: "refused", reason });
  });

  it("says a parked hand-off is waiting for approval", async () => {
    const { post } = await setup({ status: "pending_approval" });
    const body = (await post("confirm")).json();
    expect(body.status).toBe("ok");
    expect(body.result.reply).toContain(
      "waiting for the agent owner's approval",
    );
  });
});

describe("confirming a proposed change the platform refuses", () => {
  async function confirm(text: string) {
    const client = {
      callTool: vi.fn().mockResolvedValue({
        isError: true,
        content: [{ type: "text", text }],
      }),
      close: vi.fn().mockResolvedValue(undefined),
    } as unknown as Client;
    const app = Fastify();
    app.addHook("onRequest", async (req) => {
      req.partnerId = "partner-1";
      req.rawToken = "tok";
    });
    registerToolConfirmRoutes(
      app,
      async () => client,
      new PendingActionStore(),
    );
    return app.inject({
      method: "POST",
      url: "/v1/concierge/tools/confirm",
      payload: { tool: "invite_or_assign_role", confirm_token: "t1" },
    });
  }

  it.each([
    [
      '{"status":"denied","reason":"only an admin can change a role"}',
      "only an admin can change a role",
    ],
    ['{"status":"unavailable"}', "I couldn't find a match for that."],
    ["Error: fetch failed", "That could not be done."],
  ])("answers 200 refused with the reason for %s", async (text, reason) => {
    const res = await confirm(text);
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual({ status: "refused", reason });
  });
});
