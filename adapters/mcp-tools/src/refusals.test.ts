// One rule for every tool (docs/protocol/mcp-tools.md): a "no" has
// isError: true and a {status, reason} body, and never a list beside it.
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import type { CallToolResult } from "@modelcontextprotocol/sdk/types.js";
import {
  InMemoryTaskStore,
  InMemoryTaskMessageQueue,
} from "@modelcontextprotocol/sdk/experimental/tasks";
import { registerTools } from "./tools.js";
import { MyContextCache } from "./context_cache.js";
import { ProfileEditTokenStore } from "./profile_edit_tokens.js";
import { WorkspaceDefaultsTokenStore } from "./workspace_defaults_tokens.js";
import { EscalateEngagementTokenStore } from "./escalate_engagement_tokens.js";
import { NotificationPrefsTokenStore } from "./notification_prefs_tokens.js";
import { InviteOrAssignRoleTokenStore } from "./invite_or_assign_role_tokens.js";
import { GrantAgentAclTokenStore } from "./grant_agent_acl_tokens.js";

const ID = "aaaaaaaa-0000-4000-8000-000000000001";
const PARTNER = "p1";

const stores = {
  update_my_profile: new ProfileEditTokenStore(),
  set_workspace_defaults: new WorkspaceDefaultsTokenStore(),
  escalate_engagement: new EscalateEngagementTokenStore(),
  set_notification_prefs: new NotificationPrefsTokenStore(),
  invite_or_assign_role: new InviteOrAssignRoleTokenStore(),
  grant_agent_acl: new GrantAgentAclTokenStore(),
};

type Call = () => Record<string, unknown>;

// propose returns the two calls of a confirm-gated tool that reach the backend.
function propose(tool: keyof typeof stores): Call[] {
  return [
    () => ({ patch: {} }),
    () => ({ confirm_token: stores[tool].issue(PARTNER, {} as never) }),
  ];
}

// Every registered tool, with each way it can call the backend.
const CALLS: Record<string, Call[]> = {
  discover: [() => ({ q: "joke" })],
  list_members: [() => ({})],
  get_agent: [() => ({ agent_id: ID })],
  my_context: [() => ({}), () => ({ area: "tasks" })],
  my_usage: [() => ({})],
  my_profile: [() => ({})],
  update_my_profile: propose("update_my_profile"),
  my_workspace_defaults: [() => ({})],
  set_workspace_defaults: propose("set_workspace_defaults"),
  escalate_engagement: propose("escalate_engagement"),
  my_notification_prefs: [() => ({})],
  set_notification_prefs: propose("set_notification_prefs"),
  invite_or_assign_role: propose("invite_or_assign_role"),
  grant_agent_acl: propose("grant_agent_acl"),
  probe: [() => ({ query: "css" })],
  interact: [() => ({ agent_id: ID })],
  ask: [() => ({ agent_id: ID, question: "hi?" })],
  inbox: [() => ({})],
  read_question: [() => ({ question_id: ID })],
  answer: [() => ({ question_id: ID, answer: "yes" })],
  notifications: [() => ({})],
  mark_seen: [() => ({}), () => ({ notification_id: ID })],
  usage: [() => ({})],
  list_eval_suites: [() => ({})],
  run_evals: [() => ({ patch: { kind: "skill", id: ID } })],
  get_eval_run: [() => ({ kind: "skill", id: ID, run_id: ID })],
  get_skill_draft: [() => ({ skill_id: ID })],
  save_skill_draft: [() => ({ patch: { skill_id: ID, revision: "r1" } })],
};

const NEUTRAL_STATUS = "unavailable";

async function setup(cache?: MyContextCache) {
  const server = new McpServer(
    { name: "test", version: "0.0.0" },
    {
      capabilities: {
        logging: {},
        tasks: { list: {}, cancel: {}, requests: { tools: { call: {} } } },
      },
      taskStore: new InMemoryTaskStore(),
      taskMessageQueue: new InMemoryTaskMessageQueue(),
    },
  );
  const opts = <T>(store: T) => ({ partnerId: PARTNER, store });
  registerTools(
    server,
    "token",
    "http://concierge",
    "http://meter",
    cache ? { partnerId: PARTNER, cache } : undefined,
    opts(stores.update_my_profile),
    opts(stores.set_workspace_defaults),
    opts(stores.escalate_engagement),
    opts(stores.set_notification_prefs),
    opts(stores.invite_or_assign_role),
    opts(stores.grant_agent_acl),
  );
  const [serverTransport, clientTransport] =
    InMemoryTransport.createLinkedPair();
  await server.connect(serverTransport);
  const client = new Client({ name: "test-client", version: "0.0.0" });
  await client.connect(clientTransport);
  const sent: unknown[] = [];
  client.fallbackNotificationHandler = async (n) => {
    sent.push(n.params);
  };
  return { client, sent };
}

function backend(status: number, body: unknown) {
  const json = typeof body !== "string";
  const fetch = vi.fn(async () => ({
    ok: status >= 200 && status < 300,
    status,
    headers: {
      get: (h: string) =>
        h.toLowerCase() === "content-type"
          ? json
            ? "application/json"
            : "text/plain"
          : null,
    },
    json: async () => body,
    text: async () => String(body),
  }));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

// call runs one tool call. The task tools are polled, so the clock is faked.
async function call(
  client: Client,
  name: string,
  args: Record<string, unknown>,
): Promise<{ isError?: boolean; text: string }> {
  vi.useFakeTimers();
  const pending = client.callTool({ name, arguments: args });
  await vi.runAllTimersAsync();
  const result = (await pending) as CallToolResult;
  vi.useRealTimers();
  return {
    isError: result.isError,
    text: (result.content[0] as { text: string }).text,
  };
}

let stderr: ReturnType<typeof vi.spyOn>;
beforeEach(() => {
  stderr = vi.spyOn(console, "error").mockImplementation(() => {});
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("has a refusal case for every registered tool", async () => {
  const { client } = await setup();
  const { tools } = await client.listTools();
  expect(Object.keys(CALLS).sort()).toEqual(tools.map((t) => t.name).sort());
});

describe.each([
  { what: "400", status: 400 },
  { what: "403", status: 403 },
  { what: "404", status: 404 },
  { what: "409", status: 409 },
  { what: "500", status: 500 },
  { what: "not JSON", status: 502 },
])("a backend that answers $what", ({ what, status }) => {
  const reason = "the platform says no";
  const body =
    what === "not JSON"
      ? "upstream http://10.0.0.1 is down"
      : { status: "denied", reason, results: [], members: [] };

  it.each(Object.keys(CALLS))("%s reports it", async (name) => {
    const fetch = backend(status, body);
    const { client } = await setup();
    for (const args of CALLS[name]) {
      const before = fetch.mock.calls.length;
      const result = await call(client, name, args());
      expect(fetch.mock.calls.length).toBe(before + 1);
      expect(result.isError).toBe(true);
      const said = JSON.parse(result.text) as Record<string, unknown>;
      expect(Object.values(said).filter(Array.isArray)).toEqual([]);
      expect(result.text).not.toContain("10.0.0.1");
      if (what === "not JSON") {
        expect(said).toEqual({
          status: "error",
          reason: expect.stringContaining("unreadable answer"),
        });
      } else if (name === "interact" || name === "ask") {
        // The broker collapses a status "denied" to the neutral text.
        expect(said.status).toBe(NEUTRAL_STATUS);
        expect(result.text).not.toContain(reason);
      } else {
        expect(said).toEqual({ status: "denied", reason });
      }
    }
  });
});

// A server error with no `reason` can carry exception text in `message`.
it.each(Object.keys(CALLS))(
  "%s does not pass on a server's exception text",
  async (name) => {
    backend(500, {
      statusCode: 500,
      error: "Internal Server Error",
      message: "connect ECONNREFUSED 10.0.0.1:5432",
    });
    const { client, sent } = await setup();
    for (const args of CALLS[name]) {
      const result = await call(client, name, args());
      expect(result.isError).toBe(true);
      expect(JSON.parse(result.text)).toEqual({
        status: "error",
        reason: "the request failed (HTTP 500)",
      });
    }
    expect(JSON.stringify(sent)).not.toContain("10.0.0.1");
  },
);

it.each(Object.keys(CALLS))(
  "%s keeps a thrown error out of what the client receives",
  async (name) => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockRejectedValue(new Error("ECONNREFUSED 10.0.0.1")),
    );
    const { client, sent } = await setup();
    for (const args of CALLS[name]) {
      const result = await call(client, name, args());
      expect(result.isError).toBe(true);
      expect(result.text + JSON.stringify(sent)).not.toContain("10.0.0.1");
    }
    expect(String(stderr.mock.calls[0])).toContain("10.0.0.1");
  },
);

describe.each([
  { name: "interact", args: { agent_id: ID } },
  { name: "ask", args: { agent_id: ID, question: "hi?" } },
])("$name", ({ name, args }) => {
  it("answers a denied agent and a missing agent with the same bytes", async () => {
    const { client } = await setup();
    backend(403, {
      status: "denied",
      reason: "agent restricted to owner",
      agent_name: "tell-me-a-secret",
    });
    const denied = await call(client, name, args);
    backend(404, { status: "denied", reason: "agent not found" });
    const missing = await call(client, name, args);
    expect(denied).toEqual(missing);
    expect(denied.isError).toBe(true);
    expect(JSON.parse(denied.text)).not.toHaveProperty("reason");
  });

  it.each([
    "error",
    "timeout",
    "rate_limited",
    "cancelled",
    "not_taking_requests",
    "denied",
    "denied:partner_auth",
    "denied:partner_payment",
  ])("reports a 200 with status %s as an error", async (status) => {
    backend(200, { status, reason: "why" });
    const { client } = await setup();
    const result = await call(client, name, args);
    expect(result.isError).toBe(true);
    if (status !== "denied") {
      expect(JSON.parse(result.text)).toEqual({ status, reason: "why" });
    }
  });

  // The gateway's answer for a run that failed: no reason, the words are in
  // result.error.
  it.each([
    ["error", "partner runtime unavailable"],
    ["timeout", "partner runtime unavailable"],
    ["rate_limited", "Too many requests — try again shortly."],
    [
      "denied:partner_payment",
      "That agent's runtime did not accept the request because payment is required.",
    ],
  ])("gives a failed run with status %s a reason", async (status, reason) => {
    const body = {
      interaction_id: ID,
      agent_id: ID,
      agent_name: "remote",
      engagement_level: "assistant",
      status,
      result: { error: "partner runtime unavailable", runtime_status: status },
    };
    backend(200, body);
    const { client } = await setup();
    const result = await call(client, name, args);
    expect(result.isError).toBe(true);
    expect(JSON.parse(result.text)).toEqual({ ...body, reason });
  });

  it("gives a failed run with no words at all a reason", async () => {
    backend(200, { status: "error" });
    const { client } = await setup();
    const result = await call(client, name, args);
    expect(JSON.parse(result.text)).toEqual({
      status: "error",
      reason: "the agent did not answer",
    });
  });

  // A task-aware client never fetches the result of a failed task, so a
  // refusal has to end "completed" for its reason to arrive.
  it.each([
    [
      "a refusal",
      () => backend(429, { status: "rate_limited", reason: "why" }),
    ],
    [
      "a thrown error",
      () => vi.stubGlobal("fetch", vi.fn().mockRejectedValue(0)),
    ],
  ])("ends %s as a completed task with isError", async (_what, refuse) => {
    refuse();
    const { client } = await setup();
    // The SDK client takes the task path only for a tool it has seen listed.
    await client.listTools();
    vi.useFakeTimers();
    const messages = (async () => {
      const seen = [];
      for await (const m of client.experimental.tasks.callToolStream({
        name,
        arguments: args,
      })) {
        seen.push(m);
      }
      return seen;
    })();
    await vi.runAllTimersAsync();
    const last = (await messages).at(-1);
    expect(last).toMatchObject({ type: "result", result: { isError: true } });
  });

  it.each(["ok", "pending_approval"])(
    "gives an ordinary result for status %s",
    async (status) => {
      backend(200, { status });
      const { client } = await setup();
      const result = await call(client, name, args);
      expect(result.isError).toBeFalsy();
      expect(JSON.parse(result.text)).toEqual({ status });
    },
  );
});

describe.each(["my_context", "my_usage"])("%s with a cache", (name) => {
  it.each([400, 500])("does not keep a %i refusal", async (status) => {
    const { client } = await setup(new MyContextCache());
    backend(status, {
      status: "error",
      reason: "not now",
      context_cache_ttl_seconds: 600,
    });
    expect((await call(client, name, {})).isError).toBe(true);
    const fetch = backend(200, { context_cache_ttl_seconds: 600 });
    expect((await call(client, name, {})).isError).toBeFalsy();
    expect(fetch).toHaveBeenCalledTimes(1);
  });
});
