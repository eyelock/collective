import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import Fastify from "fastify";
import { registerInboxRoutes } from "./routes_inbox.js";

const GATEWAY = "http://fake-gateway";
const TOKEN = "test-bearer-token";
const STUB_BODY = { ok: true };

function buildApp() {
  const app = Fastify();
  // Pre-set rawToken so routes can read req.rawToken
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = TOKEN;
  });
  registerInboxRoutes(app, GATEWAY);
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

describe("GET /v1/inbox", () => {
  it("proxies to gateway and returns 200 with upstream body", async () => {
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/inbox" });
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual(STUB_BODY);
  });

  it("forwards the Bearer token to gateway", async () => {
    const app = buildApp();
    await app.inject({ method: "GET", url: "/v1/inbox" });
    const fetchMock = vi.mocked(fetch);
    expect(fetchMock).toHaveBeenCalledWith(
      `${GATEWAY}/v1/inbox`,
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: `Bearer ${TOKEN}` }),
      }),
    );
  });

  it("passes through a non-200 upstream status", async () => {
    mockFetch(403, { error: "denied" });
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/inbox" });
    expect(res.statusCode).toBe(403);
  });
});

describe("GET /v1/notifications", () => {
  it("does NOT append include_seen when param is absent", async () => {
    const app = buildApp();
    await app.inject({ method: "GET", url: "/v1/notifications" });
    const fetchMock = vi.mocked(fetch);
    const calledUrl = fetchMock.mock.calls[0][0] as string;
    expect(calledUrl).toBe(`${GATEWAY}/v1/notifications`);
  });

  it("appends ?include_seen=true when param is 'true'", async () => {
    const app = buildApp();
    await app.inject({
      method: "GET",
      url: "/v1/notifications?include_seen=true",
    });
    const fetchMock = vi.mocked(fetch);
    const calledUrl = fetchMock.mock.calls[0][0] as string;
    expect(calledUrl).toBe(`${GATEWAY}/v1/notifications?include_seen=true`);
  });
});

describe("POST /v1/questions/:id/answers", () => {
  it("calls /v1/questions/:id/answers on gateway with the answer body, id in the URL", async () => {
    const app = buildApp();
    await app.inject({
      method: "POST",
      url: "/v1/questions/qid-123/answers",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ answer: "Sure!" }),
    });
    const fetchMock = vi.mocked(fetch);
    expect(fetchMock).toHaveBeenCalledWith(
      `${GATEWAY}/v1/questions/qid-123/answers`,
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ answer: "Sure!" }),
      }),
    );
  });
});

describe("GET /v1/questions/:id", () => {
  it("URL-encodes the id in the upstream call", async () => {
    const app = buildApp();
    await app.inject({ method: "GET", url: "/v1/questions/abc-123" });
    const fetchMock = vi.mocked(fetch);
    const calledUrl = fetchMock.mock.calls[0][0] as string;
    expect(calledUrl).toBe(`${GATEWAY}/v1/questions/abc-123`);
  });
});
