import { describe, it, expect, vi, afterEach } from "vitest";
import Fastify from "fastify";
import { registerUsageRoutes } from "./routes_usage.js";

const GATEWAY = "http://fake-gateway";
const TOKEN = "test-bearer-token";

function buildApp() {
  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = TOKEN;
  });
  registerUsageRoutes(app, GATEWAY);
  return app;
}

afterEach(() => {
  vi.restoreAllMocks();
});

describe("GET /v1/me/usage", () => {
  it("proxies to GET /v1/me/usage on the gateway, forwarding the caller's token", async () => {
    const fetchMock = vi.fn(async (url: string, init: any) => {
      expect(url).toBe(`${GATEWAY}/v1/me/usage`);
      expect(init.headers.Authorization).toBe(`Bearer ${TOKEN}`);
      return {
        ok: true,
        status: 200,
        json: async () => ({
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
        }),
      };
    });
    vi.stubGlobal("fetch", fetchMock);

    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/me/usage" });

    expect(res.statusCode).toBe(200);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const body = res.json();
    expect(body.daily_aggregates).toHaveLength(1);
    expect(body.llm_usage[0].computed_cost).toBe(0.01);
  });

  it("does not accept or forward a partner filter — always proxies the same self-scoped path", async () => {
    const fetchMock = vi.fn(async (url: string) => {
      expect(url).toBe(`${GATEWAY}/v1/me/usage`);
      return { ok: true, status: 200, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    const app = buildApp();
    // Even if a caller tried to smuggle a partner filter via query string, the
    // route ignores request query params entirely and always hits the fixed
    // self-scoped gateway path.
    const res = await app.inject({
      method: "GET",
      url: "/v1/me/usage?partner=someone-else",
    });
    expect(res.statusCode).toBe(200);
    expect(fetchMock).toHaveBeenCalledWith(
      `${GATEWAY}/v1/me/usage`,
      expect.anything(),
    );
  });

  it("relays a gateway error status", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({
        ok: false,
        status: 500,
        json: async () => ({ status: "error", reason: "query failed" }),
      })),
    );
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/me/usage" });
    expect(res.statusCode).toBe(500);
  });

  it("returns 502 when the gateway is unreachable", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        throw new Error("connection refused");
      }),
    );
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/me/usage" });
    expect(res.statusCode).toBe(502);
  });
});
