import { describe, it, expect, vi, afterEach } from "vitest";
import Fastify from "fastify";
import { registerWorkspaceDefaultsRoutes } from "./routes_workspace_defaults.js";

const REGISTRY = "http://fake-registry";
const TOKEN = "test-bearer-token";
const USERNAME = "sam";

function buildApp() {
  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = TOKEN;
    (req as any).username = USERNAME;
  });
  registerWorkspaceDefaultsRoutes(app, REGISTRY);
  return app;
}

const CURRENT_WORKSPACE = {
  workspace_id: "w-1",
  slug: USERNAME,
  display_name: "Sam",
  description: "",
  public: false,
  timezone: "Europe/London",
  default_engagement_level: "assistant",
};

function mockGetWorkspace(workspace: unknown = CURRENT_WORKSPACE, ok = true) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => ({
      ok,
      status: ok ? 200 : 404,
      json: async () => workspace,
    })),
  );
}

afterEach(() => vi.restoreAllMocks());

describe("GET /v1/me/workspace-defaults", () => {
  it("returns the caller's current timezone and default_engagement_level", async () => {
    mockGetWorkspace();
    const app = buildApp();
    const res = await app.inject({
      method: "GET",
      url: "/v1/me/workspace-defaults",
    });
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual({
      timezone: CURRENT_WORKSPACE.timezone,
      default_engagement_level: CURRENT_WORKSPACE.default_engagement_level,
    });
  });

  it("502s when the current workspace can't be loaded", async () => {
    mockGetWorkspace({}, false);
    const app = buildApp();
    const res = await app.inject({
      method: "GET",
      url: "/v1/me/workspace-defaults",
    });
    expect(res.statusCode).toBe(502);
  });
});

describe("POST /v1/concierge/proposals/workspace-defaults", () => {
  it("diffs a timezone patch against the current workspace without writing", async () => {
    mockGetWorkspace();
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/workspace-defaults",
      payload: { patch: { timezone: "America/New_York" } },
    });
    expect(res.statusCode).toBe(200);
    const body = res.json();
    expect(body.diff.timezone).toEqual({
      from: "Europe/London",
      to: "America/New_York",
    });
    // GET only — never a PATCH.
    expect(
      vi
        .mocked(fetch)
        .mock.calls.every(([, opts]: any) => opts?.method !== "PATCH"),
    ).toBe(true);
  });

  it("omits unchanged fields from the diff", async () => {
    mockGetWorkspace();
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/workspace-defaults",
      payload: { patch: { timezone: CURRENT_WORKSPACE.timezone } },
    });
    expect(res.json().diff).toEqual({});
  });

  it("rejects a field outside the whitelist with a named error", async () => {
    mockGetWorkspace();
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/workspace-defaults",
      payload: { patch: { display_name: "New Name" } },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("display_name");
  });

  it("rejects an invalid default_engagement_level with a named error", async () => {
    mockGetWorkspace();
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/workspace-defaults",
      payload: { patch: { default_engagement_level: "consultancy" } },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("consultancy");
  });

  it("502s when the current workspace can't be loaded", async () => {
    mockGetWorkspace({}, false);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/workspace-defaults",
      payload: { patch: { timezone: "x" } },
    });
    expect(res.statusCode).toBe(502);
  });
});

describe("POST /v1/concierge/proposals/workspace-defaults/confirm", () => {
  it("PATCHes only the whitelisted patch fields", async () => {
    let patchBody: unknown;
    let patchUrl: string | undefined;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, opts?: RequestInit) => {
        if (opts?.method === "PATCH") {
          patchUrl = url;
          patchBody = JSON.parse(opts.body as string);
          return {
            ok: true,
            status: 200,
            json: async () => ({ status: "ok" }),
          };
        }
        return { ok: true, status: 200, json: async () => CURRENT_WORKSPACE };
      }),
    );
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/workspace-defaults/confirm",
      payload: { patch: { default_engagement_level: "review" } },
    });
    expect(res.statusCode).toBe(200);
    expect(patchUrl).toBe(`${REGISTRY}/v1/workspaces/${USERNAME}`);
    expect(patchBody).toEqual({ default_engagement_level: "review" });
  });

  it("rejects a field outside the whitelist without ever calling PATCH", async () => {
    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => CURRENT_WORKSPACE,
    }));
    vi.stubGlobal("fetch", fetchMock);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/workspace-defaults/confirm",
      payload: { patch: { display_name: "New Name" } },
    });
    expect(res.statusCode).toBe(400);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("rejects an invalid default_engagement_level without ever calling PATCH", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/workspace-defaults/confirm",
      payload: { patch: { default_engagement_level: "consultancy" } },
    });
    expect(res.statusCode).toBe(400);
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

describe("usernames in upstream paths", () => {
  function appFor(username: string) {
    const app = Fastify();
    app.addHook("preHandler", async (req) => {
      (req as any).rawToken = TOKEN;
      (req as any).username = username;
    });
    registerWorkspaceDefaultsRoutes(app, REGISTRY);
    return app;
  }

  it.each([
    ["GET", "/v1/me/workspace-defaults", null, 502],
    [
      "POST",
      "/v1/concierge/proposals/workspace-defaults",
      { timezone: "UTC" },
      502,
    ],
    [
      "POST",
      "/v1/concierge/proposals/workspace-defaults/confirm",
      { timezone: "UTC" },
      400,
    ],
  ])(
    "%s %s sends nothing upstream for a dot segment",
    async (method, url, patch, status) => {
      const fetchMock = vi.fn();
      vi.stubGlobal("fetch", fetchMock);
      for (const username of ["", ".", ".."]) {
        const res = await appFor(username).inject({
          method: method as "GET" | "POST",
          url: url as string,
          ...(patch ? { payload: { patch } } : {}),
        });
        expect(res.statusCode).toBe(status);
      }
      expect(fetchMock).not.toHaveBeenCalled();
    },
  );

  it("keeps a username containing dots", async () => {
    const fetchMock = vi.fn(async (_url: string) => ({
      ok: false,
      status: 404,
      json: async () => ({}),
    }));
    vi.stubGlobal("fetch", fetchMock);
    await appFor("sam.lee").inject({
      method: "GET",
      url: "/v1/me/workspace-defaults",
    });
    expect(fetchMock.mock.calls[0][0]).toContain("/sam.lee");
  });
});
