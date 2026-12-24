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
      url: "/v1/questions/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa/answers",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ answer: "Sure!" }),
    });
    const fetchMock = vi.mocked(fetch);
    expect(fetchMock).toHaveBeenCalledWith(
      `${GATEWAY}/v1/questions/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa/answers`,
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
    await app.inject({
      method: "GET",
      url: "/v1/questions/bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    });
    const fetchMock = vi.mocked(fetch);
    const calledUrl = fetchMock.mock.calls[0][0] as string;
    expect(calledUrl).toBe(
      `${GATEWAY}/v1/questions/bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb`,
    );
  });
});

describe("ids in upstream paths", () => {
  it.each([
    ["GET", "/v1/interactions/:id", "interaction_id"],
    ["GET", "/v1/questions/:id", "question_id"],
    ["POST", "/v1/questions/:id/answers", "question_id"],
    ["POST", "/v1/notifications/:id/seen", "notification_id"],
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

describe("GET /v1/interactions/:id and POST /v1/notifications/:id/seen", () => {
  it("passes a well-formed id to the gateway", async () => {
    const app = buildApp();
    const id = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
    await app.inject({ method: "GET", url: `/v1/interactions/${id}` });
    await app.inject({ method: "POST", url: `/v1/notifications/${id}/seen` });
    expect(vi.mocked(fetch).mock.calls.map((c) => c[0])).toEqual([
      `${GATEWAY}/v1/interactions/${id}`,
      `${GATEWAY}/v1/notifications/${id}/seen`,
    ]);
  });
});
