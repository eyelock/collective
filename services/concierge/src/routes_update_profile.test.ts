import { describe, it, expect, vi, afterEach } from "vitest";
import Fastify from "fastify";
import { registerUpdateProfileRoutes } from "./routes_update_profile.js";

const REGISTRY = "http://fake-registry";
const TOKEN = "test-bearer-token";
const USERNAME = "sam";

function buildApp() {
  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = TOKEN;
    (req as any).username = USERNAME;
  });
  registerUpdateProfileRoutes(app, REGISTRY);
  return app;
}

const CURRENT_PROFILE = {
  partner_id: "p-1",
  username: USERNAME,
  display_name: "Sam",
  availability: "available",
  skills: ["go", "postgres"],
  contact: "sam@example.com",
  bio: "Backend engineer.",
  profile_visibility: "collective",
};

function mockGetProfile(profile: unknown = CURRENT_PROFILE, ok = true) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => ({
      ok,
      status: ok ? 200 : 404,
      json: async () => profile,
    })),
  );
}

afterEach(() => vi.restoreAllMocks());

describe("GET /v1/me/profile", () => {
  it("returns the caller's current bio and skills", async () => {
    mockGetProfile();
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/me/profile" });
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual({
      bio: CURRENT_PROFILE.bio,
      skills: CURRENT_PROFILE.skills,
    });
  });

  it("502s when the current profile can't be loaded", async () => {
    mockGetProfile({}, false);
    const app = buildApp();
    const res = await app.inject({ method: "GET", url: "/v1/me/profile" });
    expect(res.statusCode).toBe(502);
  });
});

describe("POST /v1/concierge/proposals/profile", () => {
  it("diffs a bio patch against the current profile without writing", async () => {
    mockGetProfile();
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/profile",
      payload: { patch: { bio: "Backend engineer, ex-fintech." } },
    });
    expect(res.statusCode).toBe(200);
    const body = res.json();
    expect(body.diff.bio).toEqual({
      from: "Backend engineer.",
      to: "Backend engineer, ex-fintech.",
    });
    // GET only — never a PUT.
    expect(
      vi
        .mocked(fetch)
        .mock.calls.every(([, opts]: any) => opts?.method !== "PUT"),
    ).toBe(true);
  });

  it("omits unchanged fields from the diff", async () => {
    mockGetProfile();
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/profile",
      payload: { patch: { bio: CURRENT_PROFILE.bio } },
    });
    expect(res.json().diff).toEqual({});
  });

  it("rejects a field outside the bio/skills whitelist with a named error", async () => {
    mockGetProfile();
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/profile",
      payload: { patch: { contact: "new@example.com" } },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("contact");
  });

  it("502s when the current profile can't be loaded", async () => {
    mockGetProfile({}, false);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/profile",
      payload: { patch: { bio: "x" } },
    });
    expect(res.statusCode).toBe(502);
  });
});

describe("POST /v1/concierge/proposals/profile/confirm", () => {
  it("PUTs the merged profile, preserving availability/contact untouched", async () => {
    let putBody: unknown;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, opts?: RequestInit) => {
        if (opts?.method === "PUT") {
          putBody = JSON.parse(opts.body as string);
          return {
            ok: true,
            status: 200,
            json: async () => ({ status: "ok" }),
          };
        }
        return { ok: true, status: 200, json: async () => CURRENT_PROFILE };
      }),
    );
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/profile/confirm",
      payload: { patch: { skills: ["go", "postgres", "kubernetes"] } },
    });
    expect(res.statusCode).toBe(200);
    expect(putBody).toEqual({
      availability: CURRENT_PROFILE.availability,
      skills: ["go", "postgres", "kubernetes"],
      contact: CURRENT_PROFILE.contact,
      bio: CURRENT_PROFILE.bio,
    });
  });

  it("rejects a field outside the whitelist without ever calling PUT", async () => {
    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => CURRENT_PROFILE,
    }));
    vi.stubGlobal("fetch", fetchMock);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/profile/confirm",
      payload: { patch: { display_name: "New Name" } },
    });
    expect(res.statusCode).toBe(400);
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
