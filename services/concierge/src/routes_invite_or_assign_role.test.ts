import { describe, it, expect, vi, afterEach } from "vitest";
import Fastify from "fastify";
import { registerInviteOrAssignRoleRoutes } from "./routes_invite_or_assign_role.js";

const REGISTRY = "http://fake-registry";
const TOKEN = "test-bearer-token";
const USERNAME = "sam";

function buildApp() {
  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = TOKEN;
    (req as any).username = USERNAME;
  });
  registerInviteOrAssignRoleRoutes(app, REGISTRY);
  return app;
}

const CARDS = [
  {
    card_id: "c-1",
    name: "Jane Doe",
    contact: "jane@example.com",
    status: "active",
  },
  { card_id: "c-2", name: "dup", contact: "a@example.com", status: "active" },
  { card_id: "c-3", name: "dup", contact: "b@example.com", status: "active" },
];

const MEMBERS = [
  {
    partner_id: "p-kai",
    username: "kai",
    role_slug: "associate",
    role_name: "Associate",
  },
  {
    partner_id: "p-sam",
    username: "sam",
    role_slug: "workspace.owner",
    role_name: "Workspace Owner",
  },
];

function mockRegistry(opts: {
  cards?: unknown;
  cardsOk?: boolean;
  members?: unknown;
  membersOk?: boolean;
  writeStatus?: number;
  writeBody?: unknown;
  onWrite?: (url: string, body: unknown) => void;
}) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (!init || init.method === undefined) {
        if (url.includes("/cards")) {
          // GET /v1/workspaces/{slug}/cards is a bare array (ADR-0139), not a
          // {cards: [...]} envelope.
          return {
            ok: opts.cardsOk ?? true,
            status: opts.cardsOk === false ? 404 : 200,
            json: async () => opts.cards ?? CARDS,
          };
        }
        if (url.includes("/members")) {
          return {
            ok: opts.membersOk ?? true,
            status: opts.membersOk === false ? 404 : 200,
            json: async () => ({ members: opts.members ?? MEMBERS }),
          };
        }
      }
      if (init?.method === "POST") {
        opts.onWrite?.(url, JSON.parse(init.body as string));
        return {
          ok: (opts.writeStatus ?? 200) < 400,
          status: opts.writeStatus ?? 200,
          json: async () => opts.writeBody ?? { status: "ok" },
        };
      }
      return { ok: true, status: 200, json: async () => ({}) };
    }),
  );
}

afterEach(() => vi.restoreAllMocks());

describe("POST /v1/concierge/proposals/invite-or-assign-role", () => {
  it("rejects a missing action", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/invite-or-assign-role",
      payload: { patch: {} },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("action");
  });

  it("rejects a field outside the whitelist", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/invite-or-assign-role",
      payload: { patch: { action: "invite", bogus: "x" } },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("bogus");
  });

  describe("action=invite", () => {
    it("requires card_name", async () => {
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/invite-or-assign-role",
        payload: { patch: { action: "invite" } },
      });
      expect(res.statusCode).toBe(400);
      expect(res.json().reason).toContain("card_name");
    });

    it("diffs a card by name, resolving it to a card_id without exposing a UUID input", async () => {
      mockRegistry({});
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/invite-or-assign-role",
        payload: { patch: { action: "invite", card_name: "Jane Doe" } },
      });
      expect(res.statusCode).toBe(200);
      const body = res.json();
      expect(body.diff.contact).toEqual({
        from: "(none)",
        to: "jane@example.com",
      });
      expect(body.diff.role).toEqual({ from: "(none)", to: "associate" });
      expect(body.diff.workspace).toEqual({ from: "(none)", to: USERNAME });
      expect(body.patch.card_id).toBe("c-1");
    });

    it("404s when no card matches the name", async () => {
      mockRegistry({});
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/invite-or-assign-role",
        payload: { patch: { action: "invite", card_name: "Nobody" } },
      });
      expect(res.statusCode).toBe(404);
    });

    it("404s (ambiguous) when more than one card shares the name", async () => {
      mockRegistry({});
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/invite-or-assign-role",
        payload: { patch: { action: "invite", card_name: "dup" } },
      });
      expect(res.statusCode).toBe(404);
      expect(res.json().reason).toContain("more than one");
    });
  });

  describe("action=assign_role", () => {
    it("requires username and role_slug", async () => {
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/invite-or-assign-role",
        payload: { patch: { action: "assign_role" } },
      });
      expect(res.statusCode).toBe(400);
      expect(res.json().reason).toContain("username");
    });

    it("rejects role_slug='workspace.owner' — ownership transfer stays human-only (ADR-0170)", async () => {
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/invite-or-assign-role",
        payload: {
          patch: {
            action: "assign_role",
            username: "kai",
            role_slug: "workspace.owner",
          },
        },
      });
      expect(res.statusCode).toBe(400);
      expect(res.json().reason).toContain("workspace.owner");
    });

    it("rejects an arbitrary/unknown role_slug the same way", async () => {
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/invite-or-assign-role",
        payload: {
          patch: {
            action: "assign_role",
            username: "kai",
            role_slug: "made_up_role",
          },
        },
      });
      expect(res.statusCode).toBe(400);
    });

    it("names the real affected member explicitly in the diff — never silent about who is changing (mirrors #569's precedent)", async () => {
      mockRegistry({});
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/invite-or-assign-role",
        payload: {
          patch: {
            action: "assign_role",
            username: "kai",
            role_slug: "workspace.co_admin",
          },
        },
      });
      expect(res.statusCode).toBe(200);
      const body = res.json();
      expect(body.diff.member).toEqual({ from: "(none)", to: "kai" });
      expect(body.diff.role).toEqual({
        from: "associate",
        to: "workspace.co_admin",
      });
    });

    it("404s when the named username isn't a member of the caller's workspace", async () => {
      mockRegistry({});
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/invite-or-assign-role",
        payload: {
          patch: {
            action: "assign_role",
            username: "ghost",
            role_slug: "workspace.co_admin",
          },
        },
      });
      expect(res.statusCode).toBe(404);
    });
  });
});

describe("POST /v1/concierge/proposals/invite-or-assign-role/confirm", () => {
  it("invite: POSTs the resolved card_id to /v1/workspaces/{slug}/invitations", async () => {
    let seenUrl = "";
    let seenBody: unknown;
    mockRegistry({
      onWrite: (url, body) => {
        seenUrl = url;
        seenBody = body;
      },
    });
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/invite-or-assign-role/confirm",
      payload: {
        patch: { action: "invite", card_name: "Jane Doe", card_id: "c-1" },
      },
    });
    expect(res.statusCode).toBe(200);
    expect(seenUrl).toBe(`${REGISTRY}/v1/workspaces/${USERNAME}/invitations`);
    expect(seenBody).toEqual({ card_id: "c-1" });
  });

  it("invite: re-resolves card_id by name if a direct confirm call omits it", async () => {
    let seenBody: unknown;
    mockRegistry({ onWrite: (_u, body) => (seenBody = body) });
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/invite-or-assign-role/confirm",
      payload: { patch: { action: "invite", card_name: "Jane Doe" } },
    });
    expect(res.statusCode).toBe(200);
    expect(seenBody).toEqual({ card_id: "c-1" });
  });

  it("assign_role: POSTs username/role_slug to /v1/workspaces/{slug}/members", async () => {
    let seenUrl = "";
    let seenBody: unknown;
    mockRegistry({
      onWrite: (url, body) => {
        seenUrl = url;
        seenBody = body;
      },
    });
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/invite-or-assign-role/confirm",
      payload: {
        patch: {
          action: "assign_role",
          username: "kai",
          role_slug: "workspace.co_admin",
        },
      },
    });
    expect(res.statusCode).toBe(200);
    expect(seenUrl).toBe(`${REGISTRY}/v1/workspaces/${USERNAME}/members`);
    expect(seenBody).toEqual({
      username: "kai",
      role_slug: "workspace.co_admin",
    });
  });

  it("rejects role_slug='workspace.owner' without ever calling the registry", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/invite-or-assign-role/confirm",
      payload: {
        patch: {
          action: "assign_role",
          username: "kai",
          role_slug: "workspace.owner",
        },
      },
    });
    expect(res.statusCode).toBe(400);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("cannot grant a role beyond what the underlying endpoint's own authorization allows: a 403 from the registry (caller isn't the workspace owner) is surfaced verbatim, not bypassed or retried with a different credential", async () => {
    mockRegistry({
      writeStatus: 403,
      writeBody: { status: "denied", reason: "forbidden" },
    });
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/invite-or-assign-role/confirm",
      payload: {
        patch: {
          action: "assign_role",
          username: "kai",
          role_slug: "workspace.co_admin",
        },
      },
    });
    // The route mirrors whatever status/body the registry's own RBAC check
    // returned — it never substitutes an elevated call or a different path.
    expect(res.statusCode).toBe(403);
    expect(res.json()).toEqual({ status: "denied", reason: "forbidden" });
  });
});

describe("usernames in upstream paths", () => {
  function appFor(username: string) {
    const app = Fastify();
    app.addHook("preHandler", async (req) => {
      (req as any).rawToken = TOKEN;
      (req as any).username = username;
    });
    registerInviteOrAssignRoleRoutes(app, REGISTRY);
    return app;
  }

  it.each([
    [
      "POST",
      "/v1/concierge/proposals/invite-or-assign-role",
      { action: "invite", card_name: "Jane Doe" },
      502,
    ],
    [
      "POST",
      "/v1/concierge/proposals/invite-or-assign-role",
      {
        action: "assign_role",
        username: "kai",
        role_slug: "workspace.co_admin",
      },
      502,
    ],
    [
      "POST",
      "/v1/concierge/proposals/invite-or-assign-role/confirm",
      { action: "invite", card_name: "Jane Doe" },
      400,
    ],
    [
      "POST",
      "/v1/concierge/proposals/invite-or-assign-role/confirm",
      {
        action: "assign_role",
        username: "kai",
        role_slug: "workspace.co_admin",
      },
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
      method: "POST",
      url: "/v1/concierge/proposals/invite-or-assign-role",
      payload: { patch: { action: "invite", card_name: "Jane Doe" } },
    });
    expect(fetchMock.mock.calls[0][0]).toContain("/sam.lee");
  });
});
