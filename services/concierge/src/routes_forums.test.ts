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
    await app.inject({ method: "GET", url: "/v1/forums/f-abc-123" });
    const fetchMock = vi.mocked(fetch);
    const calledUrl = fetchMock.mock.calls[0][0] as string;
    expect(calledUrl).toBe(`${GATEWAY}/v1/forums/f-abc-123`);
  });
});

describe("POST /v1/forums/:id/discussions", () => {
  it("POSTs to the gateway with topic and text in body", async () => {
    const app = buildApp();
    await app.inject({
      method: "POST",
      url: "/v1/forums/f-123/discussions",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ topic: "Build tools", text: "What do you use?" }),
    });
    const fetchMock = vi.mocked(fetch);
    expect(fetchMock).toHaveBeenCalledWith(
      `${GATEWAY}/v1/forums/f-123/discussions`,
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
    await app.inject({ method: "GET", url: "/v1/discussions/d-456" });
    const fetchMock = vi.mocked(fetch);
    const calledUrl = fetchMock.mock.calls[0][0] as string;
    expect(calledUrl).toBe(`${GATEWAY}/v1/discussions/d-456`);
  });
});

describe("POST /v1/discussions/:id/messages", () => {
  it("POSTs message text to the gateway", async () => {
    const app = buildApp();
    await app.inject({
      method: "POST",
      url: "/v1/discussions/d-456/messages",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ text: "hello!" }),
    });
    const fetchMock = vi.mocked(fetch);
    expect(fetchMock).toHaveBeenCalledWith(
      `${GATEWAY}/v1/discussions/d-456/messages`,
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ text: "hello!" }),
      }),
    );
  });
});
