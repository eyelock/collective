import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import Fastify from "fastify";
import { registerForumRoutes } from "./routes_forums.js";

const GATEWAY = "http://fake-gateway";
const TOKEN = "test-bearer-token";
const STUB_BODY = { ok: true };

function buildApp() {
  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = TOKEN;
  });
  registerForumRoutes(app, GATEWAY);
  return app;
}

function mockFetch(status: number, body: unknown) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => ({
      status,
      json: async () => body,
    })),
  );
}

beforeEach(() => {
  mockFetch(200, STUB_BODY);
});
afterEach(() => {
  vi.restoreAllMocks();
});

describe("GET /v1/forums", () => {
  it("proxies to gateway and returns 200", async () => {
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/forums" });
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual(STUB_BODY);
  });

  it("forwards the Bearer token", async () => {
    const app = buildApp();
    await app.inject({ method: "GET", url: "/v1/forums" });
    const fetchMock = vi.mocked(fetch);
    expect(fetchMock).toHaveBeenCalledWith(
      `${GATEWAY}/v1/forums`,
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: `Bearer ${TOKEN}` }),
      }),
    );
  });

  it("passes through a non-200 status", async () => {
    mockFetch(404, { error: "not found" });
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/forums" });
    expect(res.statusCode).toBe(404);
  });
});

describe("GET /v1/forums/:id", () => {
  it("URL-encodes the forum id in the upstream call", async () => {
    const app = buildApp();
    await app.inject({
      method: "GET",
      url: "/v1/forums/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    });
    const fetchMock = vi.mocked(fetch);
    const calledUrl = fetchMock.mock.calls[0][0] as string;
    expect(calledUrl).toBe(
      `${GATEWAY}/v1/forums/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa`,
    );
  });
});

describe("POST /v1/forums/:id/discussions", () => {
  it("POSTs to the gateway with topic and text in body", async () => {
    const app = buildApp();
    await app.inject({
      method: "POST",
      url: "/v1/forums/bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb/discussions",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ topic: "Build tools", text: "What do you use?" }),
    });
    const fetchMock = vi.mocked(fetch);
    expect(fetchMock).toHaveBeenCalledWith(
      `${GATEWAY}/v1/forums/bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb/discussions`,
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({
          topic: "Build tools",
          text: "What do you use?",
        }),
      }),
    );
  });
});

describe("GET /v1/discussions/:id", () => {
  it("proxies to the gateway discussion endpoint", async () => {
    const app = buildApp();
    await app.inject({
      method: "GET",
      url: "/v1/discussions/dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    });
    const fetchMock = vi.mocked(fetch);
    const calledUrl = fetchMock.mock.calls[0][0] as string;
    expect(calledUrl).toBe(
      `${GATEWAY}/v1/discussions/dddddddd-dddd-4ddd-8ddd-dddddddddddd`,
    );
  });
});

describe("POST /v1/discussions/:id/messages", () => {
  it("POSTs message text to the gateway", async () => {
    const app = buildApp();
    await app.inject({
      method: "POST",
      url: "/v1/discussions/dddddddd-dddd-4ddd-8ddd-dddddddddddd/messages",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ text: "hello!" }),
    });
    const fetchMock = vi.mocked(fetch);
    expect(fetchMock).toHaveBeenCalledWith(
      `${GATEWAY}/v1/discussions/dddddddd-dddd-4ddd-8ddd-dddddddddddd/messages`,
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ text: "hello!" }),
      }),
    );
  });
});

describe("ids in upstream paths", () => {
  it.each([
    ["GET", "/v1/forums/:id", "forum_id"],
    ["POST", "/v1/forums/:id/discussions", "forum_id"],
    ["GET", "/v1/discussions/:id", "discussion_id"],
    ["POST", "/v1/discussions/:id/messages", "discussion_id"],
  ])("%s %s answers 400 for any other value", async (method, url, name) => {
    const app = buildApp();
    for (const id of ["not-an-id", "..%2Fother", "1234"]) {
      const res = await app.inject({
        method: method as "GET" | "POST",
        url: url.replace(":id", id),
      });
      expect(res.statusCode).toBe(400);
      expect(res.json()).toEqual({
        status: "error",
        reason: `invalid ${name}`,
      });
    }
    expect(vi.mocked(fetch)).not.toHaveBeenCalled();
  });
});
