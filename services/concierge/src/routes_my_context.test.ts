import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import Fastify from "fastify";
import { registerMyContextRoutes } from "./routes_my_context.js";

const REGISTRY = "http://fake-registry";
const GATEWAY = "http://fake-gateway";
const TOKEN = "test-bearer-token";

function buildApp() {
  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = TOKEN;
  });
  registerMyContextRoutes(app, REGISTRY, GATEWAY);
  return app;
}

// mockFetchByUrl responds per URL prefix so projects/tasks/reviews/consultancies
// can each be stubbed independently within one test.
function mockFetchByUrl(responses: Record<string, unknown>) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      for (const [prefix, body] of Object.entries(responses)) {
        if (url.startsWith(prefix)) {
          return { ok: true, status: 200, json: async () => body };
        }
      }
      return { ok: false, status: 500, json: async () => ({}) };
    }),
  );
}

afterEach(() => {
  vi.restoreAllMocks();
});

describe("GET /v1/me/context (summary)", () => {
  beforeEach(() => {
    mockFetchByUrl({
      [`${REGISTRY}/v1/projects`]: { projects: [{ slug: "a" }, { slug: "b" }] },
      [`${GATEWAY}/v1/tickets`]: [
        { status: "todo" },
        { status: "done" },
        { status: "in_progress" },
      ],
      [`${GATEWAY}/v1/reviews`]: { threads: [{ id: "r1" }] },
      [`${GATEWAY}/v1/consultancies`]: { engagements: [] },
    });
  });

  it("returns cheap counts only, tasks_open excluding done", async () => {
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/me/context" });
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual({
      projects: 2,
      tasks_open: 2,
      reviews_open: 1,
      consultancies_active: 0,
      context_cache_ttl_seconds: 600,
    });
  });

  it("uses the Partner's configured TTL when concierge-settings has one", async () => {
    mockFetchByUrl({
      [`${REGISTRY}/v1/me/concierge-settings`]: {
        context_cache_ttl_seconds: 120,
      },
      [`${REGISTRY}/v1/projects`]: { projects: [] },
      [`${GATEWAY}/v1/tickets`]: [],
      [`${GATEWAY}/v1/reviews`]: { threads: [] },
      [`${GATEWAY}/v1/consultancies`]: { engagements: [] },
    });
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/me/context" });
    expect(res.json().context_cache_ttl_seconds).toBe(120);
  });

  it("leaves out a failed area's count, names it and sends no cache time", async () => {
    mockFetchByUrl({
      [`${GATEWAY}/v1/tickets`]: [{ status: "todo" }],
      [`${GATEWAY}/v1/reviews`]: { threads: [] },
      [`${GATEWAY}/v1/consultancies`]: { engagements: [] },
      // registry/projects deliberately unstubbed → 500 → unavailable
    });
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/me/context" });
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual({
      tasks_open: 1,
      reviews_open: 0,
      consultancies_active: 0,
      unavailable: ["projects"],
    });
  });

  it("names every area when all of them fail", async () => {
    mockFetchByUrl({});
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/me/context" });
    expect(res.json()).toEqual({
      unavailable: ["projects", "tasks", "reviews", "consultancies"],
    });
  });
});

describe("GET /v1/me/context?area=X (drill-down)", () => {
  it("returns full detail for just the requested area", async () => {
    mockFetchByUrl({
      [`${REGISTRY}/v1/projects`]: { projects: [{ slug: "only-this-one" }] },
    });
    const app = buildApp();
    const res = await app.inject({
      method: "GET",
      url: "/v1/me/context?area=projects",
    });
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual({
      area: "projects",
      projects: [{ slug: "only-this-one" }],
      context_cache_ttl_seconds: 600,
    });
  });

  it.each(["projects", "tasks", "reviews", "consultancies"])(
    "answers a failed %s as an error, not an empty list, with no cache time",
    async (area) => {
      mockFetchByUrl({});
      const app = buildApp();
      const res = await app.inject({
        method: "GET",
        url: `/v1/me/context?area=${area}`,
      });
      expect(res.statusCode).toBe(502);
      expect(res.json()).toEqual({
        status: "error",
        reason: `${area} could not be read; try again shortly`,
      });
    },
  );

  it("treats an unreachable service and a body that is not JSON as failed", async () => {
    for (const fetchStub of [
      async () => {
        throw new Error("connection refused");
      },
      async () => ({
        ok: true,
        status: 200,
        json: async () => {
          throw new SyntaxError("not JSON");
        },
      }),
    ]) {
      vi.stubGlobal("fetch", vi.fn(fetchStub));
      const app = buildApp();
      const res = await app.inject({
        method: "GET",
        url: "/v1/me/context?area=tasks",
      });
      expect(res.statusCode).toBe(502);
    }
  });

  it("rejects an unknown area with 400", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "GET",
      url: "/v1/me/context?area=bogus",
    });
    expect(res.statusCode).toBe(400);
  });

  it.each([
    "area=%3Cscript%3E",
    "area=__proto__",
    "area=constructor",
    "area=",
    "area=tasks&area=tasks",
  ])("refuses ?%s without calling upstream or echoing it", async (query) => {
    mockFetchByUrl({});
    const app = buildApp();
    const res = await app.inject({
      method: "GET",
      url: `/v1/me/context?${query}`,
    });
    expect(res.statusCode).toBe(400);
    expect(res.json()).toEqual({
      status: "error",
      reason: "area must be one of: projects, tasks, reviews, consultancies",
    });
    expect(fetch).not.toHaveBeenCalled();
  });
});
