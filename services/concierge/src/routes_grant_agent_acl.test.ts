import { describe, it, expect, vi, afterEach } from "vitest";
import Fastify from "fastify";
import { registerGrantAgentAclRoutes } from "./routes_grant_agent_acl.js";

const REGISTRY = "http://fake-registry";
const TOKEN = "test-bearer-token";
const USERNAME = "sam";

function buildApp() {
  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = TOKEN;
    (req as any).username = USERNAME;
  });
  registerGrantAgentAclRoutes(app, REGISTRY);
  return app;
}

const AGENTS = [
  { agent_id: "11111111-1111-4111-8111-111111111111", name: "faq-bot" },
  { agent_id: "22222222-2222-4222-8222-222222222222", name: "dup" },
  { agent_id: "33333333-3333-4333-8333-333333333333", name: "dup" },
];

const MEMBERS = [
  { partner_id: "p-kai", username: "kai" },
  { partner_id: "p-sam", username: "sam" },
];

const CURRENT_ACLS = [{ subject: "partner:p-someone-else", level: "bounded" }];

function mockRegistry(opts: {
  agents?: unknown;
  agentsOk?: boolean;
  members?: unknown;
  membersOk?: boolean;
  acls?: unknown;
  aclsOk?: boolean;
  previewStatus?: number;
  previewDiff?: unknown;
  writeStatus?: number;
  writeBody?: unknown;
  onWrite?: (url: string, body: unknown) => void;
  onPreview?: (url: string, body: unknown) => void;
}) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (!init || init.method === undefined) {
        if (url.includes("/agents") && url.includes("/workspaces/")) {
          return {
            ok: opts.agentsOk ?? true,
            status: opts.agentsOk === false ? 404 : 200,
            json: async () => ({ agents: opts.agents ?? AGENTS }),
          };
        }
        if (url.endsWith("/members")) {
          // GET /v1/members is a bare array (ADR-0139), not a {members: [...]} envelope.
          return {
            ok: opts.membersOk ?? true,
            status: opts.membersOk === false ? 404 : 200,
            json: async () => opts.members ?? MEMBERS,
          };
        }
        if (url.match(/\/agents\/[^/]+\/acls$/)) {
          return {
            ok: opts.aclsOk ?? true,
            status: opts.aclsOk === false ? 404 : 200,
            json: async () => ({ acls: opts.acls ?? CURRENT_ACLS }),
          };
        }
      }
      if (init?.method === "POST" && url.endsWith("/preview")) {
        opts.onPreview?.(url, JSON.parse(init.body as string));
        return {
          ok: (opts.previewStatus ?? 200) < 400,
          status: opts.previewStatus ?? 200,
          json: async () => ({
            agent_id: "11111111-1111-4111-8111-111111111111",
            diff: opts.previewDiff ?? [
              {
                partner_id: "p-kai",
                username: "kai",
                before_level: "denied",
                after_level: "full",
                changed: true,
              },
            ],
          }),
        };
      }
      if (init?.method === "PUT") {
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

describe("POST /v1/concierge/proposals/grant-agent-acl", () => {
  it("rejects a missing agent_name", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: { subject_type: "open", level: "full" },
      },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("agent_name");
  });

  it("rejects a field outside the whitelist", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: { patch: { agent_name: "faq-bot", bogus: "x" } },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("bogus");
  });

  it("rejects an invalid subject_type", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: { agent_name: "faq-bot", subject_type: "role", level: "full" },
      },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("role");
  });

  it("requires partner_username when subject_type is 'partner'", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: {
          agent_name: "faq-bot",
          subject_type: "partner",
          level: "full",
        },
      },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("partner_username");
  });

  it("rejects an invalid level", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: { agent_name: "faq-bot", subject_type: "open", level: "root" },
      },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("root");
  });

  it("404s when no agent matches agent_name in the caller's OWN workspace", async () => {
    mockRegistry({});
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: {
          agent_name: "nonexistent",
          subject_type: "open",
          level: "full",
        },
      },
    });
    expect(res.statusCode).toBe(404);
    expect(res.json().reason).toContain("own workspace");
  });

  it("404s (ambiguous) when more than one of the caller's own agents shares the name", async () => {
    mockRegistry({});
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: { agent_name: "dup", subject_type: "open", level: "full" },
      },
    });
    expect(res.statusCode).toBe(404);
    expect(res.json().reason).toContain("more than one");
  });

  it("a Partner cannot grant an ACL on an agent they don't manage — agent_name resolves ONLY within the caller's own workspace, so a stranger's agent (never returned by GET /v1/workspaces/{caller}/agents) simply can't be named", async () => {
    // AGENTS is what GET /v1/workspaces/sam/agents (the caller's OWN
    // workspace) returns — "someone-elses-agent" never appears in it, the
    // same way it never would for real if it belongs to a different
    // Partner's workspace. There is no parameter on this tool that lets the
    // caller address a workspace other than their own.
    mockRegistry({});
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: {
          agent_name: "someone-elses-agent",
          subject_type: "open",
          level: "full",
        },
      },
    });
    expect(res.statusCode).toBe(404);
    expect(res.json().reason).toContain("own workspace");
  });

  it("names the agent, subject, and level explicitly in the diff — never silent about who is affected (open)", async () => {
    mockRegistry({});
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: { agent_name: "faq-bot", subject_type: "open", level: "full" },
      },
    });
    expect(res.statusCode).toBe(200);
    const body = res.json();
    expect(body.diff.agent).toEqual({ from: "(none)", to: "faq-bot" });
    expect(body.diff.subject).toEqual({
      from: "(none)",
      to: "everyone (open)",
    });
    expect(body.diff.level).toEqual({ from: "(none)", to: "full" });
    expect(body.diff.partners_affected).toEqual({ from: "0", to: "1" });
    expect(body.patch.agent_id).toBe("11111111-1111-4111-8111-111111111111");
    expect(body.patch.subject).toBe("open");
  });

  it("resolves a partner subject by username, without exposing a UUID input", async () => {
    mockRegistry({});
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: {
          agent_name: "faq-bot",
          subject_type: "partner",
          partner_username: "kai",
          level: "bounded",
        },
      },
    });
    expect(res.statusCode).toBe(200);
    const body = res.json();
    expect(body.diff.subject).toEqual({ from: "(none)", to: "kai" });
    expect(body.patch.subject).toBe("partner:p-kai");
  });

  it("shows the existing level for the subject as 'from', when one already exists", async () => {
    mockRegistry({
      acls: [{ subject: "partner:p-kai", level: "denied" }],
    });
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: {
          agent_name: "faq-bot",
          subject_type: "partner",
          partner_username: "kai",
          level: "full",
        },
      },
    });
    expect(res.statusCode).toBe(200);
    expect(res.json().diff.level).toEqual({ from: "denied", to: "full" });
  });

  it("404s when the named partner isn't visible to the caller", async () => {
    mockRegistry({});
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: {
          agent_name: "faq-bot",
          subject_type: "partner",
          partner_username: "ghost",
          level: "full",
        },
      },
    });
    expect(res.statusCode).toBe(404);
  });

  it("calls the registry's own preview endpoint rather than reimplementing diff logic", async () => {
    let seenBody: unknown;
    mockRegistry({ onPreview: (_u, body) => (seenBody = body) });
    const app = buildApp();
    await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: { agent_name: "faq-bot", subject_type: "open", level: "full" },
      },
    });
    expect(seenBody).toEqual({
      acls: [
        { subject: "partner:p-someone-else", level: "bounded" },
        { subject: "open", level: "full" },
      ],
      reason: undefined,
    });
  });

  it("surfaces a 403 from the preview endpoint verbatim — an agent the caller doesn't actually manage never reaches the write path", async () => {
    mockRegistry({
      previewStatus: 403,
    });
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: { agent_name: "faq-bot", subject_type: "open", level: "full" },
      },
    });
    expect(res.statusCode).toBe(403);
  });
});

describe("POST /v1/concierge/proposals/grant-agent-acl/confirm", () => {
  it("PUTs the merged ACL set to /v1/agents/{id}/acls", async () => {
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
      url: "/v1/concierge/proposals/grant-agent-acl/confirm",
      payload: {
        patch: {
          agent_name: "faq-bot",
          subject_type: "partner",
          partner_username: "kai",
          level: "full",
          agent_id: "11111111-1111-4111-8111-111111111111",
          subject: "partner:p-kai",
        },
      },
    });
    expect(res.statusCode).toBe(200);
    expect(seenUrl).toBe(
      `${REGISTRY}/v1/agents/11111111-1111-4111-8111-111111111111/acls`,
    );
    expect(seenBody).toEqual({
      acls: [
        { subject: "partner:p-someone-else", level: "bounded" },
        { subject: "partner:p-kai", level: "full" },
      ],
      reason: undefined,
    });
  });

  it("re-resolves agent_id and subject by name if a direct confirm call omits them", async () => {
    let seenUrl = "";
    let seenBody: unknown;
    mockRegistry({ onWrite: (u, body) => ((seenUrl = u), (seenBody = body)) });
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl/confirm",
      payload: {
        patch: {
          agent_name: "faq-bot",
          subject_type: "open",
          level: "full",
        },
      },
    });
    expect(res.statusCode).toBe(200);
    expect(seenUrl).toBe(
      `${REGISTRY}/v1/agents/11111111-1111-4111-8111-111111111111/acls`,
    );
    expect(seenBody).toEqual({
      acls: [
        { subject: "partner:p-someone-else", level: "bounded" },
        { subject: "open", level: "full" },
      ],
      reason: undefined,
    });
  });

  it("cannot grant an ACL beyond what the underlying endpoint's own authorization allows: a 403 from the registry (caller doesn't manage this agent) is surfaced verbatim, not bypassed or retried", async () => {
    mockRegistry({
      writeStatus: 403,
      writeBody: { status: "denied", reason: "forbidden" },
    });
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl/confirm",
      payload: {
        patch: {
          agent_name: "faq-bot",
          subject_type: "open",
          level: "full",
          agent_id: "11111111-1111-4111-8111-111111111111",
          subject: "open",
        },
      },
    });
    // The route mirrors whatever status/body the registry's own RBAC check
    // returned — it never substitutes an elevated call or a different path.
    expect(res.statusCode).toBe(403);
    expect(res.json()).toEqual({ status: "denied", reason: "forbidden" });
  });

  it("rejects a field outside the whitelist without ever calling the registry", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/grant-agent-acl/confirm",
      payload: {
        patch: { agent_name: "faq-bot", bogus: "x" },
      },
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
    registerGrantAgentAclRoutes(app, REGISTRY);
    return app;
  }

  it.each([
    [
      "POST",
      "/v1/concierge/proposals/grant-agent-acl",
      { agent_name: "faq-bot", subject_type: "open", level: "full" },
      502,
    ],
    [
      "POST",
      "/v1/concierge/proposals/grant-agent-acl/confirm",
      { agent_name: "faq-bot", subject_type: "open", level: "full" },
      404,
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
      url: "/v1/concierge/proposals/grant-agent-acl",
      payload: {
        patch: { agent_name: "faq-bot", subject_type: "open", level: "full" },
      },
    });
    expect(fetchMock.mock.calls[0][0]).toContain("/sam.lee");
  });
});

describe("agent_id in upstream paths", () => {
  it("confirm answers 400 for any other value", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const app = buildApp();
    for (const agent_id of ["not-an-id", "..", "two/parts"]) {
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/grant-agent-acl/confirm",
        payload: {
          patch: {
            agent_name: "faq-bot",
            subject_type: "open",
            level: "full",
            agent_id,
          },
        },
      });
      expect(res.statusCode).toBe(400);
      expect(res.json().reason).toBe("invalid agent_id");
    }
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it.each(["not-an-id", ".."])(
    "propose sends nothing further for a listed id of %s",
    async (agent_id) => {
      mockRegistry({ agents: [{ agent_id, name: "faq-bot" }] });
      const res = await buildApp().inject({
        method: "POST",
        url: "/v1/concierge/proposals/grant-agent-acl",
        payload: {
          patch: { agent_name: "faq-bot", subject_type: "open", level: "full" },
        },
      });
      expect(res.statusCode).toBe(502);
      expect(vi.mocked(fetch)).toHaveBeenCalledTimes(1);
    },
  );
});
