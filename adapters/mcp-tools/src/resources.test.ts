// Resource catalogue tests — verifies every collective:// resource is listed,
// readable, and proxies to the correct upstream endpoint.
import { describe, it, expect, vi, afterEach } from "vitest";
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import {
  InMemoryTaskStore,
  InMemoryTaskMessageQueue,
} from "@modelcontextprotocol/sdk/experimental/tasks";
import type { McpError } from "@modelcontextprotocol/sdk/types.js";
import { registerResources } from "./resources.js";

const CONCIERGE = "http://concierge";
const TOKEN = "test-token";

async function setup() {
  const server = new McpServer(
    { name: "test", version: "0.0.0" },
    {
      capabilities: {
        logging: {},
        resources: { subscribe: true, listChanged: false },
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
  registerResources(server, TOKEN, CONCIERGE);
  const [serverTransport, clientTransport] =
    InMemoryTransport.createLinkedPair();
  await server.connect(serverTransport);
  const client = new Client({ name: "test-client", version: "0.0.0" });
  await client.connect(clientTransport);
  return { client };
}

type FetchArgs = [string, RequestInit | undefined];

function stubFetch(body: unknown, status = 200) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => ({
      ok: status >= 200 && status < 300,
      status,
      headers: {
        get: (h: string) =>
          h.toLowerCase() === "content-type" ? "application/json" : null,
      },
      json: async () => body,
      text: async () => JSON.stringify(body),
    })),
  );
}

afterEach(() => vi.unstubAllGlobals());

// ── Resource list ──────────────────────────────────────────────────────────

it("lists 4 static resources", async () => {
  stubFetch({});
  const { client } = await setup();
  const { resources } = await client.listResources();
  const uris = resources.map((r) => r.uri).sort();
  expect(uris).toEqual([
    "collective://inbox",
    "collective://members",
    "collective://notifications",
    "collective://requests",
  ]);
});

it("lists 3 resource templates", async () => {
  stubFetch({});
  const { client } = await setup();
  const { resourceTemplates } = await client.listResourceTemplates();
  const templates = resourceTemplates.map((t) => t.uriTemplate).sort();
  expect(templates).toEqual([
    "collective://agents/{agent_id}",
    "collective://forums/discussions/{discussion_id}",
    "collective://questions/{question_id}",
  ]);
});

// ── Static resource reads ──────────────────────────────────────────────────

describe("notifications resource", () => {
  it("reads from GET /v1/notifications", async () => {
    stubFetch({ items: [] });
    const { client } = await setup();
    await client.readResource({ uri: "collective://notifications" });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/notifications`);
  });

  it("forwards Bearer token", async () => {
    stubFetch({});
    const { client } = await setup();
    await client.readResource({ uri: "collective://notifications" });
    const [, opts] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect((opts?.headers as Record<string, string>)["Authorization"]).toBe(
      `Bearer ${TOKEN}`,
    );
  });
});

describe("inbox resource", () => {
  it("reads from GET /v1/inbox", async () => {
    stubFetch({ questions: [] });
    const { client } = await setup();
    await client.readResource({ uri: "collective://inbox" });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/inbox`);
  });
});

describe("requests resource", () => {
  it("reads from GET /v1/pending", async () => {
    stubFetch({ pending: [] });
    const { client } = await setup();
    await client.readResource({ uri: "collective://requests" });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/interactions`);
  });
});

describe("members resource", () => {
  it("reads from GET /v1/members", async () => {
    stubFetch({ members: [] });
    const { client } = await setup();
    await client.readResource({ uri: "collective://members" });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/members`);
  });
});

// ── Template reads ─────────────────────────────────────────────────────────

describe("agent template", () => {
  it("reads from GET /v1/agents/:id", async () => {
    const id = "aaaaaaaa-0000-4000-8000-000000000001";
    stubFetch({ id });
    const { client } = await setup();
    await client.readResource({ uri: `collective://agents/${id}` });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/agents/${id}`);
  });
});

describe("question template", () => {
  it("reads from GET /v1/questions/:id", async () => {
    const id = "bbbbbbbb-0000-4000-8000-000000000001";
    stubFetch({ id });
    const { client } = await setup();
    await client.readResource({ uri: `collective://questions/${id}` });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/questions/${id}`);
  });
});

describe("forum discussion template", () => {
  it("reads from GET /v1/forums/discussions/:id", async () => {
    const id = "dddddddd-0000-4000-8000-000000000001";
    stubFetch({ id, messages: [] });
    const { client } = await setup();
    await client.readResource({ uri: `collective://forums/discussions/${id}` });
    const [url] = vi.mocked(fetch).mock.calls[0] as FetchArgs;
    expect(url).toBe(`${CONCIERGE}/v1/discussions/${id}`);
  });
});

describe("ids used in a request path", () => {
  const templates: [string, string][] = [
    ["collective://agents/", "agent_id"],
    ["collective://questions/", "question_id"],
    ["collective://forums/discussions/", "discussion_id"],
  ];

  it.each(templates)(
    "%s refuses a malformed %s without sending a request",
    async (prefix, name) => {
      stubFetch({});
      const { client } = await setup();
      for (const value of ["a%2Fb", "%252e%252e", "not-an-id"]) {
        await expect(
          client.readResource({ uri: `${prefix}${value}` }),
        ).rejects.toThrow(`invalid ${name}`);
      }
      expect(fetch).not.toHaveBeenCalled();
    },
  );

  // The URI parser resolves dot segments, so these never match a template.
  it.each(templates)("%s refuses a dot segment", async (prefix) => {
    stubFetch({});
    const { client } = await setup();
    for (const value of [".", "..", "%2e%2e"]) {
      await expect(
        client.readResource({ uri: `${prefix}${value}` }),
      ).rejects.toThrow();
    }
    expect(fetch).not.toHaveBeenCalled();
  });
});

// ── Content shape ──────────────────────────────────────────────────────────

it("returns contents with mimeType application/json and uri echoed back", async () => {
  const body = { items: [{ id: "n-1" }] };
  stubFetch(body);
  const { client } = await setup();
  const result = await client.readResource({
    uri: "collective://notifications",
  });
  expect(result.contents).toHaveLength(1);
  const content = result.contents[0];
  expect(content.uri).toBe("collective://notifications");
  expect(content.mimeType).toBe("application/json");
  expect("text" in content && JSON.parse(content.text as string)).toMatchObject(
    body,
  );
});

// ── Refusals and failures ──────────────────────────────────────────────────

describe("a read the backend does not answer with the resource", () => {
  const ID = "aaaaaaaa-0000-4000-8000-000000000001";
  // Every registered resource and template, with a URI that reads it.
  const URIS: Record<string, string> = {
    "collective://notifications": "collective://notifications",
    "collective://inbox": "collective://inbox",
    "collective://requests": "collective://requests",
    "collective://members": "collective://members",
    "collective://agents/{agent_id}": `collective://agents/${ID}`,
    "collective://questions/{question_id}": `collective://questions/${ID}`,
    "collective://forums/discussions/{discussion_id}": `collective://forums/discussions/${ID}`,
  };

  // What must reach the log and never the client.
  const SECRET = "denied at http://gateway.internal:8080";

  const notFound = { code: -32002, message: "Resource not found" };
  const internal = { code: -32603, message: "the resource could not be read" };

  function answer(status: number, type: string, body: string) {
    return async () =>
      new Response(body, { status, headers: { "content-type": type } });
  }
  const refusal = JSON.stringify({ status: "denied", reason: SECRET });

  const BACKENDS: [string, () => Promise<Response>, typeof notFound][] = [
    ["403", answer(403, "application/json", refusal), notFound],
    ["404", answer(404, "application/json", refusal), notFound],
    ["404 in plain text", answer(404, "text/plain", SECRET), notFound],
    ["500", answer(500, "application/json", refusal), internal],
    ["200 that is not JSON", answer(200, "text/html", SECRET), internal],
    ["200 with broken JSON", answer(200, "application/json", SECRET), internal],
    [
      "network error",
      async () => {
        throw new Error(SECRET);
      },
      internal,
    ],
  ];

  afterEach(() => vi.restoreAllMocks());

  it("has every registered resource in its table", async () => {
    const { client } = await setup();
    const { resources } = await client.listResources();
    const { resourceTemplates } = await client.listResourceTemplates();
    expect(Object.keys(URIS).sort()).toEqual(
      [
        ...resources.map((r) => r.uri),
        ...resourceTemplates.map((t) => t.uriTemplate),
      ].sort(),
    );
  });

  describe.each(Object.values(URIS))("%s", (uri) => {
    it.each(BACKENDS)(
      "is a JSON-RPC error on %s",
      async (_name, backend, expected) => {
        const log = vi.spyOn(console, "error").mockImplementation(() => {});
        vi.stubGlobal("fetch", vi.fn(backend));
        const { client } = await setup();

        const err = await client.readResource({ uri }).then(
          () => expect.unreachable("the read returned content"),
          (e: McpError) => e,
        );

        // The client SDK puts this prefix on the message it received.
        expect({
          code: err.code,
          message: err.message,
          data: err.data,
        }).toEqual({
          code: expected.code,
          message: `MCP error ${expected.code}: ${expected.message}`,
          data: { uri },
        });
        expect(log).toHaveBeenCalled();
      },
    );
  });
});
