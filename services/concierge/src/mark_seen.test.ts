// mark_seen end to end inside one process: the confirm card, the real MCP tool,
// HTTP, and the Concierge's real notification routes. Only the gateway is
// stubbed. A stubbed Concierge reply cannot show how the route treats the
// request the tool actually sends.
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import Fastify, { type FastifyInstance } from "fastify";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import "./fastify-types.js";
import { registerInboxRoutes } from "./routes_inbox.js";
import { registerToolConfirmRoutes } from "./routes_tool_confirm.js";
import { PendingActionStore } from "./pending_actions.js";

// Loaded through a variable so tsc does not pull the adapter's sources into
// this service's rootDir.
const ADAPTER_TOOLS = new URL(
  "../../../adapters/mcp-tools/src/tools.ts",
  import.meta.url,
).pathname;

const ID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";

let gateway: Server;
let concierge: FastifyInstance;
let conciergeUrl: string;
let refusal: { status: number; body: unknown } | undefined;
let seen: string[];

beforeAll(async () => {
  gateway = createServer((req, res) => {
    seen.push(`${req.method} ${req.url}`);
    res.writeHead(refusal?.status ?? 200, {
      "content-type": "application/json",
    });
    res.end(JSON.stringify(refusal?.body ?? { status: "ok" }));
  });
  await new Promise<void>((done) => gateway.listen(0, "127.0.0.1", done));
  const { port } = gateway.address() as AddressInfo;
  concierge = Fastify();
  concierge.addHook("onRequest", async (req) => {
    req.rawToken = "tok";
  });
  registerInboxRoutes(concierge, `http://127.0.0.1:${port}`);
  conciergeUrl = await concierge.listen({ port: 0, host: "127.0.0.1" });
});

afterAll(async () => {
  await concierge.close();
  await new Promise((done) => gateway.close(done));
});

beforeEach(() => {
  refusal = undefined;
  seen = [];
});

async function mcpClient(): Promise<Client> {
  const { registerTools } = await import(ADAPTER_TOOLS);
  const server = new McpServer({ name: "mcp", version: "0.0.0" });
  registerTools(server, "tok", conciergeUrl, "http://unused-meter");
  const [clientSide, serverSide] = InMemoryTransport.createLinkedPair();
  await server.connect(serverSide);
  const client = new Client({ name: "test", version: "0.0.0" });
  await client.connect(clientSide);
  return client;
}

async function confirmCard(args: Record<string, unknown>) {
  const store = new PendingActionStore();
  const app = Fastify();
  app.addHook("onRequest", async (req) => {
    req.partnerId = "partner-1";
    req.rawToken = "tok";
  });
  registerToolConfirmRoutes(app, mcpClient, store);
  const token = store.put({
    partnerId: "partner-1",
    tool: "mark_seen",
    args,
  });
  const res = await app.inject({
    method: "POST",
    url: "/v1/concierge/tools/confirm",
    payload: { tool: "mark_seen", confirm_token: token },
  });
  await app.close();
  return res.json();
}

const forms = [
  ["one", { notification_id: ID }, `POST /v1/notifications/${ID}/seen`],
  ["all", {}, "PUT /v1/notifications/seen"],
] as const;

describe("mark_seen through the Concierge's real route", () => {
  it.each(forms)("marks %s seen", async (_form, args, call) => {
    const client = await mcpClient();
    const result = await client.callTool({
      name: "mark_seen",
      arguments: args,
    });
    expect(result.isError).toBeFalsy();
    expect(seen).toEqual([call]);
  });

  it.each(forms)(
    "returns a refusal to mark %s as an error",
    async (_form, args) => {
      refusal = {
        status: 404,
        body: { status: "denied", reason: "notification not found" },
      };
      const client = await mcpClient();
      const result = await client.callTool({
        name: "mark_seen",
        arguments: args,
      });
      expect(result.isError).toBe(true);
      expect(JSON.stringify(result.content)).toContain(
        "notification not found",
      );
    },
  );

  it.each(forms)("the card says %s was marked", async (_form, args, call) => {
    expect(await confirmCard(args)).toEqual({
      status: "ok",
      result: { reply: "Marked as seen." },
    });
    expect(seen).toEqual([call]);
  });

  it.each(forms)(
    "the card does not say %s was marked after a refusal",
    async (_form, args) => {
      refusal = {
        status: 500,
        body: { status: "error", reason: "update failed" },
      };
      expect(await confirmCard(args)).toEqual({
        status: "refused",
        reason: "That could not be done.",
      });
    },
  );
});
