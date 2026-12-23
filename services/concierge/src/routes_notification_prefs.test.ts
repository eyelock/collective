import { describe, it, expect, vi, afterEach } from "vitest";
import Fastify from "fastify";
import { registerNotificationPrefsRoutes } from "./routes_notification_prefs.js";

const REGISTRY = "http://fake-registry";
const TOKEN = "test-bearer-token";
const USERNAME = "sam";

function buildApp() {
  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = TOKEN;
    (req as any).username = USERNAME;
  });
  registerNotificationPrefsRoutes(app, REGISTRY);
  return app;
}

function mockGetPreferences(
  preferences: Record<string, unknown> = {
    "notifications.digest_frequency": "daily",
  },
  ok = true,
) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => ({
      ok,
      status: ok ? 200 : 404,
      json: async () => ({ preferences }),
    })),
  );
}

afterEach(() => vi.restoreAllMocks());

describe("GET /v1/me/notification-prefs", () => {
  it("returns the caller's current digest_frequency", async () => {
    mockGetPreferences();
    const app = buildApp();
    const res = await app.inject({
      method: "GET",
      url: "/v1/me/notification-prefs",
    });
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual({ digest_frequency: "daily" });
  });

  it("defaults to realtime when the preference is unset", async () => {
    mockGetPreferences({});
    const app = buildApp();
    const res = await app.inject({
      method: "GET",
      url: "/v1/me/notification-prefs",
    });
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual({ digest_frequency: "realtime" });
  });

  it("502s when the current preferences can't be loaded", async () => {
    mockGetPreferences({}, false);
    const app = buildApp();
    const res = await app.inject({
      method: "GET",
      url: "/v1/me/notification-prefs",
    });
    expect(res.statusCode).toBe(502);
  });
});

describe("POST /v1/concierge/proposals/notification-prefs", () => {
  it("diffs a digest_frequency patch against the current preference without writing", async () => {
    mockGetPreferences();
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/notification-prefs",
      payload: { patch: { digest_frequency: "off" } },
    });
    expect(res.statusCode).toBe(200);
    const body = res.json();
    expect(body.diff.digest_frequency).toEqual({ from: "daily", to: "off" });
    // GET only — never a PUT.
    expect(
      vi
        .mocked(fetch)
        .mock.calls.every(([, opts]: any) => opts?.method !== "PUT"),
    ).toBe(true);
  });

  it("omits unchanged fields from the diff", async () => {
    mockGetPreferences();
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/notification-prefs",
      payload: { patch: { digest_frequency: "daily" } },
    });
    expect(res.json().diff).toEqual({});
  });

  it("rejects a field outside the whitelist with a named error", async () => {
    mockGetPreferences();
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/notification-prefs",
      payload: { patch: { channel: "email" } },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("channel");
  });

  it("rejects an invalid digest_frequency with a named error", async () => {
    mockGetPreferences();
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/notification-prefs",
      payload: { patch: { digest_frequency: "weekly" } },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("weekly");
  });

  it("502s when the current preferences can't be loaded", async () => {
    mockGetPreferences({}, false);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/notification-prefs",
      payload: { patch: { digest_frequency: "off" } },
    });
    expect(res.statusCode).toBe(502);
  });
});

describe("POST /v1/concierge/proposals/notification-prefs/confirm", () => {
  it("PUTs only the whitelisted preference key", async () => {
    let putBody: unknown;
    let putUrl: string | undefined;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, opts?: RequestInit) => {
        if (opts?.method === "PUT") {
          putUrl = url;
          putBody = JSON.parse(opts.body as string);
          return {
            ok: true,
            status: 200,
            json: async () => ({ status: "ok" }),
          };
        }
        return {
          ok: true,
          status: 200,
          json: async () => ({
            preferences: { "notifications.digest_frequency": "daily" },
          }),
        };
      }),
    );
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/notification-prefs/confirm",
      payload: { patch: { digest_frequency: "off" } },
    });
    expect(res.statusCode).toBe(200);
    expect(putUrl).toBe(`${REGISTRY}/v1/me/preferences`);
    expect(putBody).toEqual({
      preferences: { "notifications.digest_frequency": "off" },
    });
  });

  it("rejects a field outside the whitelist without ever calling PUT", async () => {
    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => ({ preferences: {} }),
    }));
    vi.stubGlobal("fetch", fetchMock);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/notification-prefs/confirm",
      payload: { patch: { channel: "email" } },
    });
    expect(res.statusCode).toBe(400);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("rejects an invalid digest_frequency without ever calling PUT", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/notification-prefs/confirm",
      payload: { patch: { digest_frequency: "weekly" } },
    });
    expect(res.statusCode).toBe(400);
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
