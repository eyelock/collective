// Canonical tool catalogue tests. These are the authoritative tests for every
// MCP tool the platform exposes — both transports (HTTP and stdio) use the
// same registerTools function, so testing it once here is sufficient.
import { describe, it, expect, vi, afterEach } from "vitest";
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import {
  CallToolResultSchema,
  CreateTaskResultSchema,
  type CallToolResult,
} from "@modelcontextprotocol/sdk/types.js";
import {
  InMemoryTaskStore,
  InMemoryTaskMessageQueue,
} from "@modelcontextprotocol/sdk/experimental/tasks";
import { registerTools } from "./tools.js";
import { brokerResultText } from "./tools_brokerage.js";
import { MyContextCache } from "./context_cache.js";
import { ProfileEditTokenStore } from "./profile_edit_tokens.js";
import { WorkspaceDefaultsTokenStore } from "./workspace_defaults_tokens.js";
import { EscalateEngagementTokenStore } from "./escalate_engagement_tokens.js";
import { NotificationPrefsTokenStore } from "./notification_prefs_tokens.js";
import { InviteOrAssignRoleTokenStore } from "./invite_or_assign_role_tokens.js";
import { GrantAgentAclTokenStore } from "./grant_agent_acl_tokens.js";

const CONCIERGE = "http://concierge";
const METER = "http://meter";

// NFR10: a denied broker result must never carry the gateway's reason, the
// agent's restriction, or its owner into the model's context (ADR-0127).
describe("brokerResultText (denial sanitization)", () => {
  it("passes on that an agent is not taking requests, with its reason", () => {
    const body = {
      status: "not_taking_requests",
      reason: "this agent is not taking requests at the moment",
    };
    expect(JSON.parse(brokerResultText(200, body))).toEqual(body);
  });

  const leaky = {
    status: "denied",
    reason: "agent restricted to owner",
    agent_name: "tell-me-a-secret",
    owner_partner: "kai",
  };
  it("collapses a 403 to a neutral no-match directive", () => {
    const out = brokerResultText(403, leaky);
    expect(out).not.toContain("restricted");
    expect(out).not.toContain("tell-me-a-secret");
    expect(out).not.toContain("kai");
    expect(out).toContain("couldn't find a match");
  });
  it("collapses a status:denied body even on a 200", () => {
    const out = brokerResultText(200, leaky);
    expect(out).not.toContain("restricted");
    expect(out).toContain("couldn't find a match");
  });
  it("passes a normal result through verbatim", () => {
    const out = brokerResultText(200, { result: { reply: "a joke" } });
    expect(out).toContain("a joke");
  });
});
const TOKEN = "test-token";

async function setup(
  contextCacheOpts?: {
    partnerId: string;
    cache: MyContextCache;
  },
  profileEditOpts?: {
    partnerId: string;
    store: ProfileEditTokenStore;
  },
  workspaceDefaultsOpts?: {
    partnerId: string;
    store: WorkspaceDefaultsTokenStore;
  },
  escalateEngagementOpts?: {
    partnerId: string;
    store: EscalateEngagementTokenStore;
  },
  notificationPrefsOpts?: {
    partnerId: string;
    store: NotificationPrefsTokenStore;
  },
  inviteOrAssignRoleOpts?: {
    partnerId: string;
    store: InviteOrAssignRoleTokenStore;
  },
  grantAgentAclOpts?: {
    partnerId: string;
    store: GrantAgentAclTokenStore;
  },
) {
  const server = new McpServer(
    { name: "test", version: "0.0.0" },
    {
      capabilities: {
        logging: {},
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
    TOKEN,
    CONCIERGE,
    METER,
    contextCacheOpts,
    profileEditOpts,
    workspaceDefaultsOpts,
    escalateEngagementOpts,
    notificationPrefsOpts,
    inviteOrAssignRoleOpts,
    grantAgentAclOpts,
  );
  const [serverTransport, clientTransport] =
    InMemoryTransport.createLinkedPair();
  await server.connect(serverTransport);
  const client = new Client({ name: "test-client", version: "0.0.0" });
  await client.connect(clientTransport);
  return { client };
}

type FetchArgs = [string, RequestInit | undefined];

function stubFetch(
  body: unknown,
  status = 200,
  headers: Record<string, string> = {},
) {
  const hmap: Record<string, string> = { "content-type": "application/json" };
  for (const [k, v] of Object.entries(headers)) hmap[k.toLowerCase()] = v;
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => ({
      ok: status >= 200 && status < 300,
      status,
      headers: { get: (h: string) => hmap[h.toLowerCase()] ?? null },
      json: async () => body,
      text: async () => JSON.stringify(body),
    })),
  );
}

// stubTextFetch mimics an upstream that returns non-JSON (e.g. Go's plain-text
// "404 page not found" from a misrouted /v1/* call) — readJson must reject it
// with a clear error instead of a cryptic JSON SyntaxError (ADR-0113).
function stubTextFetch(text: string, status = 404) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => ({
      ok: status >= 200 && status < 300,
      status,
      headers: {
        get: (h: string) =>
          h.toLowerCase() === "content-type"
            ? "text/plain; charset=utf-8"
            : null,
      },
      json: async () => {
        throw new SyntaxError("Unexpected non-whitespace character after JSON");
      },
      text: async () => text,
    })),
  );
}

afterEach(() => vi.unstubAllGlobals());

// ── Tool list ──────────────────────────────────────────────────────────────

it("exposes all 28 canonical tools", async () => {
  stubFetch({});
  const { client } = await setup();
  const { tools } = await client.listTools();
  const names = tools.map((t) => t.name).sort();
  expect(names).toEqual([
    "answer",
    "ask",
    "discover",
    "escalate_engagement",
    "get_agent",
    "get_eval_run",
    "get_skill_draft",
    "grant_agent_acl",
    "inbox",
    "interact",
    "invite_or_assign_role",
    "list_eval_suites",
    "list_members",
    "mark_seen",
    "my_context",
    "my_notification_prefs",
    "my_profile",
    "my_usage",
    "my_workspace_defaults",
    "notifications",
    "probe",
    "read_question",
    "run_evals",
    "save_skill_draft",
    "set_notification_prefs",
    "set_workspace_defaults",
    "update_my_profile",
    "usage",
  ]);
});

// ── Discovery ──────────────────────────────────────────────────────────────

describe("discover", () => {
  it("calls GET /v1/concierge/discover with no q when omitted", async () => {
    stubFetch({ results: [] });
    const { client } = await setup();
    await client.callTool({ name: "discover", arguments: {} });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/concierge/discover`);
  });

  it("appends ?q= when provided", async () => {
    stubFetch({ results: [] });
    const { client } = await setup();
    await client.callTool({ name: "discover", arguments: { q: "joke" } });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toContain("q=joke");
  });

  it("forwards record_demand=false", async () => {
    stubFetch({ results: [] });
    const { client } = await setup();
    await client.callTool({
      name: "discover",
      arguments: { q: "joke", record_demand: false },
    });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toContain("record_demand=false");
  });

  it("forwards Bearer token", async () => {
    stubFetch({});
    const { client } = await setup();
    await client.callTool({ name: "discover", arguments: {} });
    const [, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect((opts?.headers as Record<string, string>)["Authorization"]).toBe(
      `Bearer ${TOKEN}`,
    );
  });
});

describe("list_members", () => {
  it("calls GET /v1/members", async () => {
    stubFetch({ members: [] });
    const { client } = await setup();
    await client.callTool({ name: "list_members", arguments: {} });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/members`);
  });

  // #572 — partner/expertise search rides the skill= query param.
  it("passes skill as a query param", async () => {
    stubFetch({ members: [] });
    const { client } = await setup();
    await client.callTool({
      name: "list_members",
      arguments: { skill: "postgres" },
    });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/members?skill=postgres`);
  });
});

describe("get_agent", () => {
  it("calls GET /v1/agents/:id", async () => {
    const id = "aaaaaaaa-0000-4000-8000-000000000001";
    stubFetch({ id });
    const { client } = await setup();
    await client.callTool({ name: "get_agent", arguments: { agent_id: id } });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/agents/${id}`);
  });
});

// ── Probing ────────────────────────────────────────────────────────────────

describe("probe", () => {
  it("POSTs to /v1/concierge/probe with query and agent_ids", async () => {
    stubFetch({ candidates: [] });
    const { client } = await setup();
    await client.callTool({
      name: "probe",
      arguments: { query: "tell me a joke", agent_ids: ["id1"] },
    });
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/concierge/probe`);
    const body = JSON.parse(opts?.body as string);
    expect(body).toMatchObject({ query: "tell me a joke", agent_ids: ["id1"] });
  });
});

// ── Brokerage ──────────────────────────────────────────────────────────────

describe("interact", () => {
  it("POSTs to /v1/concierge/broker with engagement_level=assistant by default", async () => {
    stubFetch({ status: "ok" });
    const { client } = await setup();
    vi.useFakeTimers();
    const callPromise = client.callTool({
      name: "interact",
      arguments: { agent_id: "ag-1", payload: { query: "hi" } },
    });
    await vi.runAllTimersAsync();
    await callPromise;
    vi.useRealTimers();
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/concierge/broker`);
    const body = JSON.parse(opts?.body as string);
    expect(body.engagement_level).toBe("assistant");
    expect(body.agent_id).toBe("ag-1");
  });

  it("forwards explicit engagement_level", async () => {
    stubFetch({});
    const { client } = await setup();
    vi.useFakeTimers();
    const callPromise = client.callTool({
      name: "interact",
      arguments: { agent_id: "ag-1", engagement_level: "probe" },
    });
    await vi.runAllTimersAsync();
    await callPromise;
    vi.useRealTimers();
    const [, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(JSON.parse(opts?.body as string).engagement_level).toBe("probe");
  });
});

describe("ask", () => {
  it("POSTs to /v1/concierge/broker with engagement_level=question", async () => {
    stubFetch({ ok: true });
    const { client } = await setup();
    vi.useFakeTimers();
    const callPromise = client.callTool({
      name: "ask",
      arguments: { agent_id: "ag-2", question: "what can you do?" },
    });
    await vi.runAllTimersAsync();
    await callPromise;
    vi.useRealTimers();
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/concierge/broker`);
    const body = JSON.parse(opts?.body as string);
    expect(body.engagement_level).toBe("question");
    expect(body.payload.question).toBe("what can you do?");
  });
});

// hangingFetch never answers by itself: it records each call's signal and
// rejects when that signal aborts, as fetch does. answer() resolves it.
function hangingFetch() {
  const signals: AbortSignal[] = [];
  let answer = () => {};
  vi.stubGlobal(
    "fetch",
    vi.fn(
      (_url: string, init: RequestInit) =>
        new Promise((resolve, reject) => {
          const signal = init.signal as AbortSignal;
          signals.push(signal);
          signal.addEventListener("abort", () => reject(signal.reason));
          answer = () =>
            resolve({
              ok: true,
              status: 200,
              headers: { get: () => "application/json" },
              json: async () => ({ status: "ok" }),
              text: async () => '{"status":"ok"}',
            });
        }),
    ),
  );
  return { signals, answer: () => answer() };
}

describe.each([
  { name: "interact", arguments: { agent_id: "ag-1" } },
  { name: "ask", arguments: { agent_id: "ag-2", question: "what?" } },
])("cancelling an $name call (#186)", (params) => {
  async function startTask(client: Client) {
    const { task } = await client.request(
      { method: "tools/call", params: { ...params, task: {} } },
      CreateTaskResultSchema,
    );
    return task.taskId;
  }

  it("aborts the task's backend request and no other", async () => {
    const { signals } = hangingFetch();
    const { client } = await setup();
    const first = await startTask(client);
    await startTask(client);
    await vi.waitFor(() => expect(signals).toHaveLength(2));

    await client.experimental.tasks.cancelTask(first);

    await vi.waitFor(() => expect(signals[0].aborted).toBe(true));
    expect(signals[1].aborted).toBe(false);
    const task = await client.experimental.tasks.getTask(first);
    expect(task.status).toBe("cancelled");
    await expect(
      client.experimental.tasks.getTaskResult(first, CallToolResultSchema),
    ).rejects.toThrow(/no result/);
  });

  it("stays cancelled when the backend answers before the abort", async () => {
    const backend = hangingFetch();
    const { client } = await setup();
    const logged = vi.fn();
    client.fallbackNotificationHandler = async (n) => {
      if (n.method === "notifications/message") logged(n.params);
    };
    const taskId = await startTask(client);
    await vi.waitFor(() => expect(backend.signals).toHaveLength(1));

    await client.experimental.tasks.cancelTask(taskId);
    backend.answer();
    await new Promise((resolve) => setTimeout(resolve, 50));

    const task = await client.experimental.tasks.getTask(taskId);
    expect(task.status).toBe("cancelled");
    expect(logged).not.toHaveBeenCalledWith(
      expect.objectContaining({ level: "error" }),
    );
  });

  it("aborts the backend request when a call made without a task is cancelled", async () => {
    const { signals } = hangingFetch();
    const { client } = await setup();
    const abort = new AbortController();
    const call = client.callTool(params, undefined, { signal: abort.signal });
    await vi.waitFor(() => expect(signals).toHaveLength(1));

    abort.abort();

    await expect(call).rejects.toThrow();
    await vi.waitFor(() => expect(signals[0].aborted).toBe(true));
  });
});

// ── Inbox / questions ──────────────────────────────────────────────────────

describe("inbox", () => {
  it("calls GET /v1/inbox", async () => {
    stubFetch({ questions: [] });
    const { client } = await setup();
    await client.callTool({ name: "inbox", arguments: {} });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/inbox`);
  });
});

describe("my_context", () => {
  it("calls GET /v1/me/context with no query when area is omitted", async () => {
    stubFetch({ projects: 2, tasks_open: 1 });
    const { client } = await setup();
    await client.callTool({ name: "my_context", arguments: {} });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/me/context`);
  });

  it("appends ?area=tasks when drilling down", async () => {
    stubFetch({ area: "tasks", tasks: [] });
    const { client } = await setup();
    await client.callTool({ name: "my_context", arguments: { area: "tasks" } });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/me/context?area=tasks`);
  });

  describe("with a context cache (ADR-0167 §3)", () => {
    it("caches the result and skips the second fetch within TTL", async () => {
      stubFetch({ projects: 3, context_cache_ttl_seconds: 600 });
      const cache = new MyContextCache();
      const { client } = await setup({ partnerId: "p1", cache });

      await client.callTool({ name: "my_context", arguments: {} });
      await client.callTool({ name: "my_context", arguments: {} });

      expect(vi.mocked(fetch).mock.calls.length).toBe(1);
    });

    it("strips context_cache_ttl_seconds from what the model sees", async () => {
      stubFetch({ projects: 3, context_cache_ttl_seconds: 600 });
      const cache = new MyContextCache();
      const { client } = await setup({ partnerId: "p1", cache });

      const result = await client.callTool({
        name: "my_context",
        arguments: {},
      });
      const text = (result.content as { text: string }[])[0].text;
      expect(JSON.parse(text)).toEqual({ projects: 3 });
    });

    it("keys the cache by partner AND area — a different area still fetches", async () => {
      stubFetch({ area: "tasks", tasks: [], context_cache_ttl_seconds: 600 });
      const cache = new MyContextCache();
      const { client } = await setup({ partnerId: "p1", cache });

      await client.callTool({ name: "my_context", arguments: {} });
      await client.callTool({
        name: "my_context",
        arguments: { area: "tasks" },
      });

      expect(vi.mocked(fetch).mock.calls.length).toBe(2);
    });

    it("a ttl of 0 means don't cache — every call fetches fresh", async () => {
      stubFetch({ projects: 3, context_cache_ttl_seconds: 0 });
      const cache = new MyContextCache();
      const { client } = await setup({ partnerId: "p1", cache });

      await client.callTool({ name: "my_context", arguments: {} });
      await client.callTool({ name: "my_context", arguments: {} });

      expect(vi.mocked(fetch).mock.calls.length).toBe(2);
    });
  });
});

describe("my_profile", () => {
  it("calls GET /v1/me/profile and returns bio/skills", async () => {
    stubFetch({ bio: "Backend engineer.", skills: ["go", "postgres"] });
    const { client } = await setup();
    const result = (await client.callTool({
      name: "my_profile",
      arguments: {},
    })) as CallToolResult;
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/me/profile`);
    expect((opts?.headers as Record<string, string>)["Authorization"]).toBe(
      `Bearer ${TOKEN}`,
    );
    const body = JSON.parse((result.content[0] as { text: string }).text);
    expect(body).toEqual({
      bio: "Backend engineer.",
      skills: ["go", "postgres"],
    });
  });

  it("surfaces a fetch failure as a normal tool error", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        throw new Error("network down");
      }),
    );
    const { client } = await setup();
    const result = (await client.callTool({
      name: "my_profile",
      arguments: {},
    })) as CallToolResult;
    expect(result.isError).toBe(true);
  });
});

describe("my_usage", () => {
  it("calls GET /v1/me/usage and returns daily aggregates + LLM spend", async () => {
    stubFetch({
      daily_aggregates: [
        {
          agent_id: "a1",
          engagement_level: "assistant",
          period_day: "2026-07-01",
          status: "ok",
          interaction_count: 3,
        },
      ],
      llm_usage: [
        {
          vendor: "anthropic",
          model: "claude-sonnet-5",
          input_tokens: 100,
          output_tokens: 50,
          computed_cost: 0.01,
          currency: "USD",
          occurred_at: "2026-07-01T12:00:00Z",
        },
      ],
    });
    const { client } = await setup();
    const result = (await client.callTool({
      name: "my_usage",
      arguments: {},
    })) as CallToolResult;
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/me/usage`);
    expect((opts?.headers as Record<string, string>)["Authorization"]).toBe(
      `Bearer ${TOKEN}`,
    );
    const body = JSON.parse((result.content[0] as { text: string }).text);
    expect(body.daily_aggregates).toHaveLength(1);
    expect(body.llm_usage[0].computed_cost).toBe(0.01);
  });

  it("takes no arguments — there is no partner filter to pass", async () => {
    stubFetch({ daily_aggregates: [], llm_usage: [] });
    const { client } = await setup();
    const { tools } = await client.listTools();
    const tool = tools.find((t) => t.name === "my_usage");
    const props = (
      tool?.inputSchema as { properties?: Record<string, unknown> }
    )?.properties;
    expect(props ?? {}).toEqual({});
  });

  it("surfaces a fetch failure as a normal tool error", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        throw new Error("network down");
      }),
    );
    const { client } = await setup();
    const result = (await client.callTool({
      name: "my_usage",
      arguments: {},
    })) as CallToolResult;
    expect(result.isError).toBe(true);
  });

  describe("with a context cache", () => {
    it("caches the result and skips the second fetch within TTL", async () => {
      stubFetch({ daily_aggregates: [], llm_usage: [] });
      const cache = new MyContextCache();
      const { client } = await setup({ partnerId: "p1", cache });

      await client.callTool({ name: "my_usage", arguments: {} });
      await client.callTool({ name: "my_usage", arguments: {} });

      expect(vi.mocked(fetch).mock.calls.length).toBe(1);
    });

    it("keys the cache separately from my_context (different key namespace)", async () => {
      stubFetch({
        projects: 1,
        daily_aggregates: [],
        llm_usage: [],
        context_cache_ttl_seconds: 600,
      });
      const cache = new MyContextCache();
      const { client } = await setup({ partnerId: "p1", cache });

      await client.callTool({ name: "my_context", arguments: {} });
      await client.callTool({ name: "my_usage", arguments: {} });

      expect(vi.mocked(fetch).mock.calls.length).toBe(2);
    });

    it("without a cache, every call fetches fresh", async () => {
      stubFetch({ daily_aggregates: [], llm_usage: [] });
      const { client } = await setup();

      await client.callTool({ name: "my_usage", arguments: {} });
      await client.callTool({ name: "my_usage", arguments: {} });

      expect(vi.mocked(fetch).mock.calls.length).toBe(2);
    });
  });
});

describe("update_my_profile", () => {
  it("proposes: POSTs the patch to /v1/concierge/proposals/profile and mints a confirm_token", async () => {
    stubFetch({
      diff: { bio: { from: "old", to: "new" } },
      patch: { bio: "new" },
    });
    const store = new ProfileEditTokenStore();
    const { client } = await setup(undefined, { partnerId: "p1", store });
    const result = (await client.callTool({
      name: "update_my_profile",
      arguments: { patch: { bio: "new" } },
    })) as CallToolResult;
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/concierge/proposals/profile`);
    expect(JSON.parse(opts?.body as string)).toEqual({ patch: { bio: "new" } });
    const body = JSON.parse((result.content[0] as { text: string }).text);
    expect(body.diff).toEqual({ bio: { from: "old", to: "new" } });
    expect(typeof body.confirm_token).toBe("string");
  });

  it("rejects an out-of-whitelist field without calling the concierge", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const { client } = await setup();
    const result = (await client.callTool({
      name: "update_my_profile",
      arguments: { patch: { contact: "new@example.com" } },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    expect(fetchMock).not.toHaveBeenCalled();
    const text = result.content[0];
    expect("text" in text && text.text).toContain("contact");
  });

  it("confirms: redeems the token and POSTs to /v1/concierge/proposals/profile/confirm", async () => {
    stubFetch({
      diff: { bio: { from: "old", to: "new" } },
      patch: { bio: "new" },
    });
    const store = new ProfileEditTokenStore();
    const { client } = await setup(undefined, { partnerId: "p1", store });
    const proposeResult = (await client.callTool({
      name: "update_my_profile",
      arguments: { patch: { bio: "new" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    stubFetch({ status: "ok" });
    await client.callTool({
      name: "update_my_profile",
      arguments: { confirm_token },
    });
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/concierge/proposals/profile/confirm`);
    expect(JSON.parse(opts?.body as string)).toEqual({ patch: { bio: "new" } });
  });

  it("a confirm_token can't be redeemed twice", async () => {
    stubFetch({ diff: {}, patch: { bio: "new" } });
    const store = new ProfileEditTokenStore();
    const { client } = await setup(undefined, { partnerId: "p1", store });
    const proposeResult = (await client.callTool({
      name: "update_my_profile",
      arguments: { patch: { bio: "new" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    stubFetch({ status: "ok" });
    await client.callTool({
      name: "update_my_profile",
      arguments: { confirm_token },
    });
    const second = (await client.callTool({
      name: "update_my_profile",
      arguments: { confirm_token },
    })) as CallToolResult;
    expect(second.isError).toBe(true);
  });

  it("rejects an unrecognized confirm_token as a normal tool error", async () => {
    const { client } = await setup();
    const result = (await client.callTool({
      name: "update_my_profile",
      arguments: { confirm_token: "not-a-real-token" },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    const text = result.content[0];
    expect("text" in text && text.text).toContain("expired");
  });

  // discard_token — #575's generic tool-discard route redeems this instead of
  // confirm_token to invalidate a pending diff without writing.
  it("discards: invalidates the token without POSTing to /v1/concierge/proposals/profile/confirm", async () => {
    stubFetch({
      diff: { bio: { from: "old", to: "new" } },
      patch: { bio: "new" },
    });
    const store = new ProfileEditTokenStore();
    const { client } = await setup(undefined, { partnerId: "p1", store });
    const proposeResult = (await client.callTool({
      name: "update_my_profile",
      arguments: { patch: { bio: "new" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );
    const fetchCallsBeforeDiscard = vi.mocked(fetch).mock.calls.length;

    const result = (await client.callTool({
      name: "update_my_profile",
      arguments: { discard_token: confirm_token },
    })) as CallToolResult;

    expect(result.isError).toBeFalsy();
    // No further HTTP call — discard never reaches the registry.
    expect(vi.mocked(fetch).mock.calls.length).toBe(fetchCallsBeforeDiscard);
  });

  it("a discarded token can't later be confirmed", async () => {
    stubFetch({
      diff: { bio: { from: "old", to: "new" } },
      patch: { bio: "new" },
    });
    const store = new ProfileEditTokenStore();
    const { client } = await setup(undefined, { partnerId: "p1", store });
    const proposeResult = (await client.callTool({
      name: "update_my_profile",
      arguments: { patch: { bio: "new" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    await client.callTool({
      name: "update_my_profile",
      arguments: { discard_token: confirm_token },
    });
    const result = (await client.callTool({
      name: "update_my_profile",
      arguments: { confirm_token },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
  });

  it("discarding an already-expired/unknown token is a no-op, not an error", async () => {
    const { client } = await setup();
    const result = (await client.callTool({
      name: "update_my_profile",
      arguments: { discard_token: "not-a-real-token" },
    })) as CallToolResult;
    expect(result.isError).toBeFalsy();
  });
});

describe("my_workspace_defaults", () => {
  it("calls GET /v1/me/workspace-defaults and returns timezone/default_engagement_level", async () => {
    stubFetch({
      timezone: "Europe/London",
      default_engagement_level: "assistant",
    });
    const { client } = await setup();
    const result = (await client.callTool({
      name: "my_workspace_defaults",
      arguments: {},
    })) as CallToolResult;
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/me/workspace-defaults`);
    expect((opts?.headers as Record<string, string>)["Authorization"]).toBe(
      `Bearer ${TOKEN}`,
    );
    const body = JSON.parse((result.content[0] as { text: string }).text);
    expect(body).toEqual({
      timezone: "Europe/London",
      default_engagement_level: "assistant",
    });
  });

  it("surfaces a fetch failure as a normal tool error", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        throw new Error("network down");
      }),
    );
    const { client } = await setup();
    const result = (await client.callTool({
      name: "my_workspace_defaults",
      arguments: {},
    })) as CallToolResult;
    expect(result.isError).toBe(true);
  });
});

describe("set_workspace_defaults", () => {
  it("proposes: POSTs the patch to /v1/concierge/proposals/workspace-defaults and mints a confirm_token", async () => {
    stubFetch({
      diff: { timezone: { from: "", to: "Europe/London" } },
      patch: { timezone: "Europe/London" },
    });
    const store = new WorkspaceDefaultsTokenStore();
    const { client } = await setup(undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const result = (await client.callTool({
      name: "set_workspace_defaults",
      arguments: { patch: { timezone: "Europe/London" } },
    })) as CallToolResult;
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/concierge/proposals/workspace-defaults`);
    expect(JSON.parse(opts?.body as string)).toEqual({
      patch: { timezone: "Europe/London" },
    });
    const body = JSON.parse((result.content[0] as { text: string }).text);
    expect(body.diff).toEqual({
      timezone: { from: "", to: "Europe/London" },
    });
    expect(typeof body.confirm_token).toBe("string");
  });

  it("rejects an out-of-whitelist field without calling the concierge", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const { client } = await setup();
    const result = (await client.callTool({
      name: "set_workspace_defaults",
      arguments: { patch: { display_name: "New Name" } },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    expect(fetchMock).not.toHaveBeenCalled();
    const text = result.content[0];
    expect("text" in text && text.text).toContain("display_name");
  });

  it("confirms: redeems the token and POSTs to /v1/concierge/proposals/workspace-defaults/confirm", async () => {
    stubFetch({
      diff: { default_engagement_level: { from: "assistant", to: "review" } },
      patch: { default_engagement_level: "review" },
    });
    const store = new WorkspaceDefaultsTokenStore();
    const { client } = await setup(undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const proposeResult = (await client.callTool({
      name: "set_workspace_defaults",
      arguments: { patch: { default_engagement_level: "review" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    stubFetch({ status: "ok" });
    await client.callTool({
      name: "set_workspace_defaults",
      arguments: { confirm_token },
    });
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(
      `${CONCIERGE}/v1/concierge/proposals/workspace-defaults/confirm`,
    );
    expect(JSON.parse(opts?.body as string)).toEqual({
      patch: { default_engagement_level: "review" },
    });
  });

  it("a confirm_token can't be redeemed twice", async () => {
    stubFetch({ diff: {}, patch: { timezone: "Europe/London" } });
    const store = new WorkspaceDefaultsTokenStore();
    const { client } = await setup(undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const proposeResult = (await client.callTool({
      name: "set_workspace_defaults",
      arguments: { patch: { timezone: "Europe/London" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    stubFetch({ status: "ok" });
    await client.callTool({
      name: "set_workspace_defaults",
      arguments: { confirm_token },
    });
    const second = (await client.callTool({
      name: "set_workspace_defaults",
      arguments: { confirm_token },
    })) as CallToolResult;
    expect(second.isError).toBe(true);
  });

  it("rejects an unrecognized confirm_token as a normal tool error", async () => {
    const { client } = await setup();
    const result = (await client.callTool({
      name: "set_workspace_defaults",
      arguments: { confirm_token: "not-a-real-token" },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    const text = result.content[0];
    expect("text" in text && text.text).toContain("expired");
  });

  it("discards: invalidates the token without POSTing to /v1/concierge/proposals/workspace-defaults/confirm", async () => {
    stubFetch({
      diff: { timezone: { from: "", to: "Europe/London" } },
      patch: { timezone: "Europe/London" },
    });
    const store = new WorkspaceDefaultsTokenStore();
    const { client } = await setup(undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const proposeResult = (await client.callTool({
      name: "set_workspace_defaults",
      arguments: { patch: { timezone: "Europe/London" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );
    const fetchCallsBeforeDiscard = vi.mocked(fetch).mock.calls.length;

    const result = (await client.callTool({
      name: "set_workspace_defaults",
      arguments: { discard_token: confirm_token },
    })) as CallToolResult;

    expect(result.isError).toBeFalsy();
    expect(vi.mocked(fetch).mock.calls.length).toBe(fetchCallsBeforeDiscard);
  });

  it("a discarded token can't later be confirmed", async () => {
    stubFetch({
      diff: { timezone: { from: "", to: "Europe/London" } },
      patch: { timezone: "Europe/London" },
    });
    const store = new WorkspaceDefaultsTokenStore();
    const { client } = await setup(undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const proposeResult = (await client.callTool({
      name: "set_workspace_defaults",
      arguments: { patch: { timezone: "Europe/London" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    await client.callTool({
      name: "set_workspace_defaults",
      arguments: { discard_token: confirm_token },
    });
    const result = (await client.callTool({
      name: "set_workspace_defaults",
      arguments: { confirm_token },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
  });

  it("discarding an already-expired/unknown token is a no-op, not an error", async () => {
    const { client } = await setup();
    const result = (await client.callTool({
      name: "set_workspace_defaults",
      arguments: { discard_token: "not-a-real-token" },
    })) as CallToolResult;
    expect(result.isError).toBeFalsy();
  });
});

describe("escalate_engagement", () => {
  it("proposes: POSTs the patch to /v1/concierge/proposals/escalate-engagement and mints a confirm_token", async () => {
    stubFetch({
      diff: { agent_owner: { from: "(none)", to: "you" } },
      patch: {
        target_level: "review",
        agent_id: "a-own",
        topic: "pricing",
        text: "let's go deeper",
      },
    });
    const store = new EscalateEngagementTokenStore();
    const { client } = await setup(undefined, undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const result = (await client.callTool({
      name: "escalate_engagement",
      arguments: {
        patch: {
          target_level: "review",
          agent_id: "a-own",
          topic: "pricing",
          text: "let's go deeper",
        },
      },
    })) as CallToolResult;
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/concierge/proposals/escalate-engagement`);
    expect(JSON.parse(opts?.body as string)).toEqual({
      patch: {
        target_level: "review",
        agent_id: "a-own",
        topic: "pricing",
        text: "let's go deeper",
      },
    });
    const body = JSON.parse((result.content[0] as { text: string }).text);
    expect(body.diff.agent_owner).toEqual({ from: "(none)", to: "you" });
    expect(typeof body.confirm_token).toBe("string");
  });

  it("cross-Partner: a proposed diff naming a stranger's agent is preserved verbatim through the confirm_token and dispatched unchanged", async () => {
    // The MCP tool layer doesn't itself decide self vs cross-Partner — that
    // determination and the resulting 'owner — not you' framing live in the
    // concierge route (routes_escalate_engagement.ts, tested directly in
    // routes_escalate_engagement.test.ts). What this tool layer must get
    // right is: whatever diff the route returns (including a cross-Partner
    // agent_owner row) survives untouched into the confirm_token, and the
    // exact same patch that was shown as the diff is what gets sent on
    // confirm — never a laundered or re-derived version.
    stubFetch({
      diff: {
        action: { from: "(none)", to: "Open a review with tell-me-a-joke" },
        agent_owner: { from: "(none)", to: "kai — not you" },
      },
      patch: {
        target_level: "review",
        agent_id: "a-stranger",
        topic: "collab",
        text: "want to work together?",
      },
    });
    const store = new EscalateEngagementTokenStore();
    const { client } = await setup(undefined, undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const proposeResult = (await client.callTool({
      name: "escalate_engagement",
      arguments: {
        patch: {
          target_level: "review",
          agent_id: "a-stranger",
          topic: "collab",
          text: "want to work together?",
        },
      },
    })) as CallToolResult;
    const proposed = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );
    expect(proposed.diff.agent_owner).toEqual({
      from: "(none)",
      to: "kai — not you",
    });

    stubFetch({ status: "ok", thread_id: "th-1" });
    await client.callTool({
      name: "escalate_engagement",
      arguments: { confirm_token: proposed.confirm_token },
    });
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(
      `${CONCIERGE}/v1/concierge/proposals/escalate-engagement/confirm`,
    );
    expect(JSON.parse(opts?.body as string)).toEqual({
      patch: {
        target_level: "review",
        agent_id: "a-stranger",
        topic: "collab",
        text: "want to work together?",
      },
    });
  });

  it("rejects an out-of-whitelist field without calling the concierge", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const { client } = await setup();
    const result = (await client.callTool({
      name: "escalate_engagement",
      arguments: { patch: { foo: "bar" } },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    expect(fetchMock).not.toHaveBeenCalled();
    const text = result.content[0];
    expect("text" in text && text.text).toContain("foo");
  });

  it("a confirm_token can't be redeemed twice", async () => {
    stubFetch({
      diff: {},
      patch: { target_level: "consultancy", use_case: "need help" },
    });
    const store = new EscalateEngagementTokenStore();
    const { client } = await setup(undefined, undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const proposeResult = (await client.callTool({
      name: "escalate_engagement",
      arguments: {
        patch: { target_level: "consultancy", use_case: "need help" },
      },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    stubFetch({ status: "ok" });
    await client.callTool({
      name: "escalate_engagement",
      arguments: { confirm_token },
    });
    const second = (await client.callTool({
      name: "escalate_engagement",
      arguments: { confirm_token },
    })) as CallToolResult;
    expect(second.isError).toBe(true);
  });

  it("rejects an unrecognized confirm_token as a normal tool error", async () => {
    const { client } = await setup();
    const result = (await client.callTool({
      name: "escalate_engagement",
      arguments: { confirm_token: "not-a-real-token" },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    const text = result.content[0];
    expect("text" in text && text.text).toContain("expired");
  });

  it("discards: invalidates the token without POSTing to /v1/concierge/proposals/escalate-engagement/confirm", async () => {
    stubFetch({
      diff: { agent_owner: { from: "(none)", to: "you" } },
      patch: {
        target_level: "review",
        agent_id: "a-own",
        topic: "t",
        text: "m",
      },
    });
    const store = new EscalateEngagementTokenStore();
    const { client } = await setup(undefined, undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const proposeResult = (await client.callTool({
      name: "escalate_engagement",
      arguments: {
        patch: {
          target_level: "review",
          agent_id: "a-own",
          topic: "t",
          text: "m",
        },
      },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );
    const fetchCallsBeforeDiscard = vi.mocked(fetch).mock.calls.length;

    const result = (await client.callTool({
      name: "escalate_engagement",
      arguments: { discard_token: confirm_token },
    })) as CallToolResult;

    expect(result.isError).toBeFalsy();
    expect(vi.mocked(fetch).mock.calls.length).toBe(fetchCallsBeforeDiscard);
  });
});

describe("my_notification_prefs", () => {
  it("calls GET /v1/me/notification-prefs and returns digest_frequency", async () => {
    stubFetch({ digest_frequency: "daily" });
    const { client } = await setup();
    const result = (await client.callTool({
      name: "my_notification_prefs",
      arguments: {},
    })) as CallToolResult;
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/me/notification-prefs`);
    expect((opts?.headers as Record<string, string>)["Authorization"]).toBe(
      `Bearer ${TOKEN}`,
    );
    const body = JSON.parse((result.content[0] as { text: string }).text);
    expect(body).toEqual({ digest_frequency: "daily" });
  });

  it("surfaces a fetch failure as a normal tool error", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        throw new Error("network down");
      }),
    );
    const { client } = await setup();
    const result = (await client.callTool({
      name: "my_notification_prefs",
      arguments: {},
    })) as CallToolResult;
    expect(result.isError).toBe(true);
  });
});

describe("set_notification_prefs", () => {
  it("proposes: POSTs the patch to /v1/concierge/proposals/notification-prefs and mints a confirm_token", async () => {
    stubFetch({
      diff: { digest_frequency: { from: "realtime", to: "daily" } },
      patch: { digest_frequency: "daily" },
    });
    const store = new NotificationPrefsTokenStore();
    const { client } = await setup(undefined, undefined, undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const result = (await client.callTool({
      name: "set_notification_prefs",
      arguments: { patch: { digest_frequency: "daily" } },
    })) as CallToolResult;
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/concierge/proposals/notification-prefs`);
    expect(JSON.parse(opts?.body as string)).toEqual({
      patch: { digest_frequency: "daily" },
    });
    const body = JSON.parse((result.content[0] as { text: string }).text);
    expect(body.diff).toEqual({
      digest_frequency: { from: "realtime", to: "daily" },
    });
    expect(typeof body.confirm_token).toBe("string");
  });

  it("rejects an out-of-whitelist field without calling the concierge", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const { client } = await setup();
    const result = (await client.callTool({
      name: "set_notification_prefs",
      arguments: { patch: { channel: "email" } },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    expect(fetchMock).not.toHaveBeenCalled();
    const text = result.content[0];
    expect("text" in text && text.text).toContain("channel");
  });

  it("confirms: redeems the token and POSTs to /v1/concierge/proposals/notification-prefs/confirm", async () => {
    stubFetch({
      diff: { digest_frequency: { from: "realtime", to: "daily" } },
      patch: { digest_frequency: "daily" },
    });
    const store = new NotificationPrefsTokenStore();
    const { client } = await setup(undefined, undefined, undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const proposeResult = (await client.callTool({
      name: "set_notification_prefs",
      arguments: { patch: { digest_frequency: "daily" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    stubFetch({ status: "ok" });
    await client.callTool({
      name: "set_notification_prefs",
      arguments: { confirm_token },
    });
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(
      `${CONCIERGE}/v1/concierge/proposals/notification-prefs/confirm`,
    );
    expect(JSON.parse(opts?.body as string)).toEqual({
      patch: { digest_frequency: "daily" },
    });
  });

  it("a confirm_token can't be redeemed twice", async () => {
    stubFetch({ diff: {}, patch: { digest_frequency: "daily" } });
    const store = new NotificationPrefsTokenStore();
    const { client } = await setup(undefined, undefined, undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const proposeResult = (await client.callTool({
      name: "set_notification_prefs",
      arguments: { patch: { digest_frequency: "daily" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    stubFetch({ status: "ok" });
    await client.callTool({
      name: "set_notification_prefs",
      arguments: { confirm_token },
    });
    const second = (await client.callTool({
      name: "set_notification_prefs",
      arguments: { confirm_token },
    })) as CallToolResult;
    expect(second.isError).toBe(true);
  });

  it("rejects an unrecognized confirm_token as a normal tool error", async () => {
    const { client } = await setup();
    const result = (await client.callTool({
      name: "set_notification_prefs",
      arguments: { confirm_token: "not-a-real-token" },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    const text = result.content[0];
    expect("text" in text && text.text).toContain("expired");
  });

  // discard_token — #575's generic tool-discard route redeems this instead of
  // confirm_token to invalidate a pending diff without writing.
  it("discards: invalidates the token without POSTing to /v1/concierge/proposals/notification-prefs/confirm", async () => {
    stubFetch({
      diff: { digest_frequency: { from: "realtime", to: "daily" } },
      patch: { digest_frequency: "daily" },
    });
    const store = new NotificationPrefsTokenStore();
    const { client } = await setup(undefined, undefined, undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const proposeResult = (await client.callTool({
      name: "set_notification_prefs",
      arguments: { patch: { digest_frequency: "daily" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );
    const fetchCallsBeforeDiscard = vi.mocked(fetch).mock.calls.length;

    const result = (await client.callTool({
      name: "set_notification_prefs",
      arguments: { discard_token: confirm_token },
    })) as CallToolResult;

    expect(result.isError).toBeFalsy();
    // No further HTTP call — discard never reaches the registry.
    expect(vi.mocked(fetch).mock.calls.length).toBe(fetchCallsBeforeDiscard);
  });

  it("a discarded token can't later be confirmed", async () => {
    stubFetch({
      diff: { digest_frequency: { from: "realtime", to: "daily" } },
      patch: { digest_frequency: "daily" },
    });
    const store = new NotificationPrefsTokenStore();
    const { client } = await setup(undefined, undefined, undefined, undefined, {
      partnerId: "p1",
      store,
    });
    const proposeResult = (await client.callTool({
      name: "set_notification_prefs",
      arguments: { patch: { digest_frequency: "daily" } },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    await client.callTool({
      name: "set_notification_prefs",
      arguments: { discard_token: confirm_token },
    });
    const result = (await client.callTool({
      name: "set_notification_prefs",
      arguments: { confirm_token },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
  });

  it("discarding an already-expired/unknown token is a no-op, not an error", async () => {
    const { client } = await setup();
    const result = (await client.callTool({
      name: "set_notification_prefs",
      arguments: { discard_token: "not-a-real-token" },
    })) as CallToolResult;
    expect(result.isError).toBeFalsy();
  });
});

describe("invite_or_assign_role", () => {
  it("proposes: POSTs the patch to /v1/concierge/proposals/invite-or-assign-role and mints a confirm_token", async () => {
    stubFetch({
      diff: { role: { from: "(none)", to: "associate" } },
      patch: { action: "invite", card_name: "Jane Doe", card_id: "c-1" },
    });
    const store = new InviteOrAssignRoleTokenStore();
    const { client } = await setup(
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      {
        partnerId: "p1",
        store,
      },
    );
    const result = (await client.callTool({
      name: "invite_or_assign_role",
      arguments: { patch: { action: "invite", card_name: "Jane Doe" } },
    })) as CallToolResult;
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(
      `${CONCIERGE}/v1/concierge/proposals/invite-or-assign-role`,
    );
    expect(JSON.parse(opts?.body as string)).toEqual({
      patch: { action: "invite", card_name: "Jane Doe" },
    });
    const body = JSON.parse((result.content[0] as { text: string }).text);
    expect(body.diff.role).toEqual({ from: "(none)", to: "associate" });
    expect(typeof body.confirm_token).toBe("string");
  });

  it("assign_role: a proposed diff naming the affected member is preserved verbatim through the confirm_token and dispatched unchanged", async () => {
    // Mirrors escalate_engagement's tools.test.ts precedent: the MCP tool
    // layer doesn't itself decide the diff's "who's affected" framing —
    // that lives in routes_invite_or_assign_role.ts (tested directly there).
    // What this layer must get right is that whatever diff the route
    // returns survives untouched into the confirm_token, and the exact
    // patch shown as the diff is what gets sent on confirm.
    stubFetch({
      diff: {
        member: { from: "(none)", to: "kai" },
        role: { from: "associate", to: "workspace.co_admin" },
      },
      patch: {
        action: "assign_role",
        username: "kai",
        role_slug: "workspace.co_admin",
      },
    });
    const store = new InviteOrAssignRoleTokenStore();
    const { client } = await setup(
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      {
        partnerId: "p1",
        store,
      },
    );
    const proposeResult = (await client.callTool({
      name: "invite_or_assign_role",
      arguments: {
        patch: {
          action: "assign_role",
          username: "kai",
          role_slug: "workspace.co_admin",
        },
      },
    })) as CallToolResult;
    const proposed = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );
    expect(proposed.diff.member).toEqual({ from: "(none)", to: "kai" });

    stubFetch({ status: "ok" });
    await client.callTool({
      name: "invite_or_assign_role",
      arguments: { confirm_token: proposed.confirm_token },
    });
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(
      `${CONCIERGE}/v1/concierge/proposals/invite-or-assign-role/confirm`,
    );
    expect(JSON.parse(opts?.body as string)).toEqual({
      patch: {
        action: "assign_role",
        username: "kai",
        role_slug: "workspace.co_admin",
      },
    });
  });

  it("rejects an out-of-whitelist field without calling the concierge", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const { client } = await setup();
    const result = (await client.callTool({
      name: "invite_or_assign_role",
      arguments: { patch: { foo: "bar" } },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    expect(fetchMock).not.toHaveBeenCalled();
    const text = result.content[0];
    expect("text" in text && text.text).toContain("foo");
  });

  it("a confirm_token can't be redeemed twice", async () => {
    stubFetch({
      diff: {},
      patch: { action: "invite", card_name: "Jane Doe", card_id: "c-1" },
    });
    const store = new InviteOrAssignRoleTokenStore();
    const { client } = await setup(
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      {
        partnerId: "p1",
        store,
      },
    );
    const proposeResult = (await client.callTool({
      name: "invite_or_assign_role",
      arguments: {
        patch: { action: "invite", card_name: "Jane Doe" },
      },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    stubFetch({ status: "ok" });
    await client.callTool({
      name: "invite_or_assign_role",
      arguments: { confirm_token },
    });
    const second = (await client.callTool({
      name: "invite_or_assign_role",
      arguments: { confirm_token },
    })) as CallToolResult;
    expect(second.isError).toBe(true);
  });

  it("rejects an unrecognized confirm_token as a normal tool error", async () => {
    const { client } = await setup();
    const result = (await client.callTool({
      name: "invite_or_assign_role",
      arguments: { confirm_token: "not-a-real-token" },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    const text = result.content[0];
    expect("text" in text && text.text).toContain("expired");
  });

  it("discards: invalidates the token without POSTing to /v1/concierge/proposals/invite-or-assign-role/confirm", async () => {
    stubFetch({
      diff: {},
      patch: { action: "invite", card_name: "Jane Doe", card_id: "c-1" },
    });
    const store = new InviteOrAssignRoleTokenStore();
    const { client } = await setup(
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      {
        partnerId: "p1",
        store,
      },
    );
    const proposeResult = (await client.callTool({
      name: "invite_or_assign_role",
      arguments: {
        patch: { action: "invite", card_name: "Jane Doe" },
      },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );
    const fetchCallsBeforeDiscard = vi.mocked(fetch).mock.calls.length;

    const result = (await client.callTool({
      name: "invite_or_assign_role",
      arguments: { discard_token: confirm_token },
    })) as CallToolResult;

    expect(result.isError).toBeFalsy();
    expect(vi.mocked(fetch).mock.calls.length).toBe(fetchCallsBeforeDiscard);
  });

  it("discarding an already-expired/unknown token is a no-op, not an error", async () => {
    const { client } = await setup();
    const result = (await client.callTool({
      name: "invite_or_assign_role",
      arguments: { discard_token: "not-a-real-token" },
    })) as CallToolResult;
    expect(result.isError).toBeFalsy();
  });
});

describe("grant_agent_acl", () => {
  it("proposes: POSTs the patch to /v1/concierge/proposals/grant-agent-acl and mints a confirm_token", async () => {
    stubFetch({
      diff: {
        agent: { from: "(none)", to: "faq-bot" },
        subject: { from: "(none)", to: "kai" },
        level: { from: "(none)", to: "full" },
        partners_affected: { from: "0", to: "1" },
      },
      patch: {
        agent_name: "faq-bot",
        subject_type: "partner",
        partner_username: "kai",
        level: "full",
        agent_id: "a-1",
        subject: "partner:p-kai",
      },
    });
    const store = new GrantAgentAclTokenStore();
    const { client } = await setup(
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      {
        partnerId: "p1",
        store,
      },
    );
    const result = (await client.callTool({
      name: "grant_agent_acl",
      arguments: {
        patch: {
          agent_name: "faq-bot",
          subject_type: "partner",
          partner_username: "kai",
          level: "full",
        },
      },
    })) as CallToolResult;
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/concierge/proposals/grant-agent-acl`);
    expect(JSON.parse(opts?.body as string)).toEqual({
      patch: {
        agent_name: "faq-bot",
        subject_type: "partner",
        partner_username: "kai",
        level: "full",
      },
    });
    const body = JSON.parse((result.content[0] as { text: string }).text);
    expect(body.diff.subject).toEqual({ from: "(none)", to: "kai" });
    expect(body.diff.level).toEqual({ from: "(none)", to: "full" });
    expect(typeof body.confirm_token).toBe("string");
  });

  it("a proposed diff naming the affected agent/subject/level is preserved verbatim through the confirm_token and dispatched unchanged", async () => {
    // Mirrors invite_or_assign_role's tools.test.ts precedent: the MCP tool
    // layer doesn't itself decide the diff's "who's affected" framing — that
    // lives in routes_grant_agent_acl.ts (tested directly there). What this
    // layer must get right is that whatever diff the route returns survives
    // untouched into the confirm_token, and the exact patch shown as the diff
    // is what gets sent on confirm.
    stubFetch({
      diff: {
        agent: { from: "(none)", to: "faq-bot" },
        subject: { from: "(none)", to: "everyone (open)" },
        level: { from: "(none)", to: "bounded" },
        partners_affected: { from: "0", to: "3" },
      },
      patch: {
        agent_name: "faq-bot",
        subject_type: "open",
        level: "bounded",
        agent_id: "a-1",
        subject: "open",
      },
    });
    const store = new GrantAgentAclTokenStore();
    const { client } = await setup(
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      {
        partnerId: "p1",
        store,
      },
    );
    const proposeResult = (await client.callTool({
      name: "grant_agent_acl",
      arguments: {
        patch: {
          agent_name: "faq-bot",
          subject_type: "open",
          level: "bounded",
        },
      },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    stubFetch({ status: "ok", count: 2 });
    await client.callTool({
      name: "grant_agent_acl",
      arguments: { confirm_token },
    });
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(
      `${CONCIERGE}/v1/concierge/proposals/grant-agent-acl/confirm`,
    );
    expect(JSON.parse(opts?.body as string)).toEqual({
      patch: {
        agent_name: "faq-bot",
        subject_type: "open",
        level: "bounded",
        agent_id: "a-1",
        subject: "open",
      },
    });
  });

  it("rejects an out-of-whitelist field without calling the concierge", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const { client } = await setup();
    const result = (await client.callTool({
      name: "grant_agent_acl",
      arguments: { patch: { agent_name: "faq-bot", scope: "everything" } },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    expect(fetchMock).not.toHaveBeenCalled();
    const text = result.content[0];
    expect("text" in text && text.text).toContain("scope");
  });

  it("a confirm_token can't be redeemed twice", async () => {
    stubFetch({
      diff: { agent: { from: "(none)", to: "faq-bot" } },
      patch: { agent_name: "faq-bot", subject_type: "open", level: "full" },
    });
    const store = new GrantAgentAclTokenStore();
    const { client } = await setup(
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      {
        partnerId: "p1",
        store,
      },
    );
    const proposeResult = (await client.callTool({
      name: "grant_agent_acl",
      arguments: {
        patch: { agent_name: "faq-bot", subject_type: "open", level: "full" },
      },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );

    stubFetch({ status: "ok" });
    await client.callTool({
      name: "grant_agent_acl",
      arguments: { confirm_token },
    });
    const second = (await client.callTool({
      name: "grant_agent_acl",
      arguments: { confirm_token },
    })) as CallToolResult;
    expect(second.isError).toBe(true);
  });

  it("rejects an unrecognized confirm_token as a normal tool error", async () => {
    const { client } = await setup();
    const result = (await client.callTool({
      name: "grant_agent_acl",
      arguments: { confirm_token: "not-a-real-token" },
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    const text = result.content[0];
    expect("text" in text && text.text).toContain("expired");
  });

  // discard_token — #575's generic tool-discard route redeems this instead of
  // confirm_token to invalidate a pending diff without writing.
  it("discards: invalidates the token without POSTing to /v1/concierge/proposals/grant-agent-acl/confirm", async () => {
    stubFetch({
      diff: { agent: { from: "(none)", to: "faq-bot" } },
      patch: { agent_name: "faq-bot", subject_type: "open", level: "full" },
    });
    const store = new GrantAgentAclTokenStore();
    const { client } = await setup(
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      {
        partnerId: "p1",
        store,
      },
    );
    const proposeResult = (await client.callTool({
      name: "grant_agent_acl",
      arguments: {
        patch: { agent_name: "faq-bot", subject_type: "open", level: "full" },
      },
    })) as CallToolResult;
    const { confirm_token } = JSON.parse(
      (proposeResult.content[0] as { text: string }).text,
    );
    const fetchCallsBeforeDiscard = vi.mocked(fetch).mock.calls.length;

    const result = (await client.callTool({
      name: "grant_agent_acl",
      arguments: { discard_token: confirm_token },
    })) as CallToolResult;

    expect(result.isError).toBeFalsy();
    // No further HTTP call — discard never reaches the registry.
    expect(vi.mocked(fetch).mock.calls.length).toBe(fetchCallsBeforeDiscard);
  });

  it("discarding an already-expired/unknown token is a no-op, not an error", async () => {
    const { client } = await setup();
    const result = (await client.callTool({
      name: "grant_agent_acl",
      arguments: { discard_token: "not-a-real-token" },
    })) as CallToolResult;
    expect(result.isError).toBeFalsy();
  });
});

describe("read_question", () => {
  it("calls GET /v1/questions/:id", async () => {
    const qid = "bbbbbbbb-0000-4000-8000-000000000001";
    stubFetch({ id: qid });
    const { client } = await setup();
    await client.callTool({
      name: "read_question",
      arguments: { question_id: qid },
    });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/questions/${qid}`);
  });
});

describe("answer", () => {
  it("POSTs to /v1/questions/:id/answers", async () => {
    stubFetch({ ok: true });
    const { client } = await setup();
    await client.callTool({
      name: "answer",
      arguments: {
        question_id: "bbbbbbbb-0000-4000-8000-000000000001",
        answer: "Sure, here it is.",
      },
    });
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(
      `${CONCIERGE}/v1/questions/bbbbbbbb-0000-4000-8000-000000000001/answers`,
    );
    expect(JSON.parse(opts?.body as string).answer).toBe("Sure, here it is.");
  });
});

// ── Notifications ──────────────────────────────────────────────────────────

describe("notifications", () => {
  it("calls GET /v1/notifications without include_seen by default", async () => {
    stubFetch({ items: [] });
    const { client } = await setup();
    await client.callTool({ name: "notifications", arguments: {} });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/notifications`);
  });

  it("appends ?include_seen=true when requested", async () => {
    stubFetch({ items: [] });
    const { client } = await setup();
    await client.callTool({
      name: "notifications",
      arguments: { include_seen: true },
    });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toContain("include_seen=true");
  });
});

// ADR-0139: notifications now returns a bare array + an RFC 8288 Link header.
// The adapter translates that into the MCP opaque-cursor contract (nextCursor),
// and during migration still honours a legacy has_more flag.
describe("notifications pagination (ADR-0139)", () => {
  async function callResult(args: Record<string, unknown> = {}) {
    const { client } = await setup();
    const res = (await client.callTool({
      name: "notifications",
      arguments: args,
    })) as CallToolResult;
    return JSON.parse((res.content[0] as { text: string }).text);
  }

  it("bare array + Link rel=next → rows under key + opaque nextCursor", async () => {
    stubFetch([{ id: "n1" }, { id: "n2" }], 200, {
      Link: `</v1/notifications?limit=50&offset=50>; rel="next"`,
    });
    const out = await callResult();
    expect(out.notifications).toHaveLength(2);
    expect(typeof out.nextCursor).toBe("string");
    expect(out).not.toHaveProperty("has_more");
  });

  it("bare array, no Link → no nextCursor (last page)", async () => {
    stubFetch([{ id: "n1" }]);
    const out = await callResult();
    expect(out.notifications).toHaveLength(1);
    expect(out.nextCursor).toBeUndefined();
  });

  it("legacy wrapped body + has_more still paginates (migration fallback)", async () => {
    stubFetch({ notifications: [{ id: "n1" }], has_more: true });
    const out = await callResult();
    expect(out.notifications).toHaveLength(1);
    expect(typeof out.nextCursor).toBe("string");
  });
});

describe("mark_seen", () => {
  it("POSTs to /v1/notifications/:id/seen when id given", async () => {
    stubFetch({ ok: true });
    const { client } = await setup();
    await client.callTool({
      name: "mark_seen",
      arguments: { notification_id: "cccccccc-0000-4000-8000-000000000001" },
    });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(
      `${CONCIERGE}/v1/notifications/cccccccc-0000-4000-8000-000000000001/seen`,
    );
  });

  it("PUTs to /v1/notifications/seen when no id", async () => {
    stubFetch({ ok: true });
    const { client } = await setup();
    await client.callTool({ name: "mark_seen", arguments: {} });
    const [url, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/notifications/seen`);
    expect(opts?.method).toBe("PUT");
  });

  it("sends no Content-Type, since it sends no body", async () => {
    stubFetch({ ok: true });
    const { client } = await setup();
    await client.callTool({ name: "mark_seen", arguments: {} });
    const [, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(opts?.headers).toEqual({ Authorization: `Bearer ${TOKEN}` });
  });

  it.each([
    [{ status: "denied", reason: "notification not found" }, "not found"],
    [{ statusCode: 400, message: "Body cannot be empty" }, "cannot be empty"],
    [{}, "the request failed (HTTP 400)"],
  ])("returns the refusal %o as an error", async (body, said) => {
    stubFetch(body, 400);
    const { client } = await setup();
    const result = (await client.callTool({
      name: "mark_seen",
      arguments: {},
    })) as CallToolResult;
    expect(result.isError).toBe(true);
    expect(JSON.stringify(result.content)).toContain(said);
  });
});

// ── Ids in request paths ───────────────────────────────────────────────────

describe("ids used in a request path", () => {
  const tools: [string, string, Record<string, unknown>][] = [
    ["get_agent", "agent_id", {}],
    ["read_question", "question_id", {}],
    ["answer", "question_id", { answer: "Sure." }],
    ["mark_seen", "notification_id", {}],
  ];
  const bad = ["", ".", "..", "%2e%2e", "a/b", "not-an-id"];

  it.each(tools)(
    "%s refuses a malformed %s without sending a request",
    async (name, arg, rest) => {
      stubFetch({ ok: true });
      const { client } = await setup();
      for (const value of bad) {
        const result = (await client.callTool({
          name,
          arguments: { ...rest, [arg]: value },
        })) as CallToolResult;
        expect(result.isError, value).toBe(true);
        expect(JSON.stringify(result.content)).toContain(`invalid ${arg}`);
      }
      expect(fetch).not.toHaveBeenCalled();
    },
  );
});

// ── Usage / metering ───────────────────────────────────────────────────────

describe("usage", () => {
  it("calls GET meter/v1/usage (not concierge)", async () => {
    stubFetch({ rows: [] });
    const { client } = await setup();
    await client.callTool({ name: "usage", arguments: {} });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${METER}/v1/usage`);
  });

  it("appends query filters when provided", async () => {
    stubFetch({ rows: [] });
    const { client } = await setup();
    await client.callTool({
      name: "usage",
      arguments: { partner: "p-1", since: "2026-01-01" },
    });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toContain("partner=p-1");
    expect(url).toContain("since=2026-01-01");
  });
});

// ── Error handling ─────────────────────────────────────────────────────────

it("returns isError=true and a plain reason when fetch throws", async () => {
  const stderr = vi.spyOn(console, "error").mockImplementation(() => {});
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("ECONNREFUSED")));
  const { client } = await setup();
  const result = (await client.callTool({
    name: "discover",
    arguments: {},
  })) as CallToolResult;
  expect(result.isError).toBe(true);
  const text = result.content[0];
  expect("text" in text && text.text).not.toContain("ECONNREFUSED");
  expect(String(stderr.mock.calls[0])).toContain("ECONNREFUSED");
  stderr.mockRestore();
});

it("names a non-JSON 404 in the log, not as a JSON SyntaxError", async () => {
  const stderr = vi.spyOn(console, "error").mockImplementation(() => {});
  stubTextFetch("404 page not found\n");
  const { client } = await setup();
  const result = (await client.callTool({
    name: "discover",
    arguments: {},
  })) as CallToolResult;
  expect(result.isError).toBe(true);
  const logged = String(stderr.mock.calls[0]);
  expect(logged).toContain("expected JSON");
  expect(logged).toContain("404 page not found");
  expect(logged).not.toContain("position");
  stderr.mockRestore();
});
