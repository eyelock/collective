import { describe, it, expect, vi, afterEach } from "vitest";
import Fastify from "fastify";
import { registerEscalateEngagementRoutes } from "./routes_escalate_engagement.js";

const REGISTRY = "http://fake-registry";
const GATEWAY = "http://fake-gateway";
const TOKEN = "test-bearer-token";
const PARTNER_ID = "p-self";

function buildApp() {
  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = TOKEN;
    (req as any).partnerId = PARTNER_ID;
    (req as any).username = "sam";
  });
  registerEscalateEngagementRoutes(app, REGISTRY, GATEWAY);
  return app;
}

const OWN_AGENT = {
  agent_id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  name: "sam-helper",
  owner_partner: PARTNER_ID,
  owner_username: "sam",
};

const STRANGER_AGENT = {
  agent_id: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
  name: "tell-me-a-joke",
  owner_partner: "p-kai",
  owner_username: "kai",
};

function mockAgentLookup(agent: unknown = OWN_AGENT, ok = true) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.includes("/v1/agents/")) {
        return { ok, status: ok ? 200 : 404, json: async () => agent };
      }
      return { ok: true, status: 200, json: async () => ({ status: "ok" }) };
    }),
  );
}

afterEach(() => vi.restoreAllMocks());

describe("POST /v1/concierge/proposals/escalate-engagement", () => {
  it("rejects a missing target_level", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/escalate-engagement",
      payload: {
        patch: {
          agent_id: "11111111-1111-4111-8111-111111111111",
          topic: "t",
          text: "m",
        },
      },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("target_level");
  });

  it("rejects a field outside the whitelist", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/escalate-engagement",
      payload: { patch: { target_level: "review", extra_field: "x" } },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("extra_field");
  });

  it("requires agent_id/topic/text to open a review", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/escalate-engagement",
      payload: { patch: { target_level: "review" } },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("agent_id");
  });

  it("requires use_case for a consultancy intent", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/escalate-engagement",
      payload: { patch: { target_level: "consultancy" } },
    });
    expect(res.statusCode).toBe(400);
    expect(res.json().reason).toContain("use_case");
  });

  it("404s when the target agent doesn't exist", async () => {
    mockAgentLookup(undefined, false);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/escalate-engagement",
      payload: {
        patch: {
          target_level: "review",
          agent_id: "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
          topic: "t",
          text: "m",
        },
      },
    });
    expect(res.statusCode).toBe(404);
  });

  describe("self-owned target agent", () => {
    it("marks agent_owner as 'you' in the diff for a review on the caller's own agent", async () => {
      mockAgentLookup(OWN_AGENT);
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/escalate-engagement",
        payload: {
          patch: {
            target_level: "review",
            agent_id: OWN_AGENT.agent_id,
            topic: "pricing",
            text: "can we go deeper?",
          },
        },
      });
      expect(res.statusCode).toBe(200);
      expect(res.json().diff.agent_owner).toEqual({
        from: "(none)",
        to: "you",
      });
    });
  });

  describe("cross-Partner target agent", () => {
    it("marks agent_owner with the real owner's username, explicitly flagged 'not you', for a review", async () => {
      mockAgentLookup(STRANGER_AGENT);
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/escalate-engagement",
        payload: {
          patch: {
            target_level: "review",
            agent_id: STRANGER_AGENT.agent_id,
            topic: "pricing",
            text: "can we go deeper?",
          },
        },
      });
      expect(res.statusCode).toBe(200);
      expect(res.json().diff.agent_owner).toEqual({
        from: "(none)",
        to: "kai — not you",
      });
    });

    it("marks agent_owner the same way for a consultancy intent naming a stranger's agent", async () => {
      mockAgentLookup(STRANGER_AGENT);
      const app = buildApp();
      const res = await app.inject({
        method: "POST",
        url: "/v1/concierge/proposals/escalate-engagement",
        payload: {
          patch: {
            target_level: "consultancy",
            agent_id: STRANGER_AGENT.agent_id,
            use_case: "need sustained help",
          },
        },
      });
      expect(res.statusCode).toBe(200);
      expect(res.json().diff.agent_owner).toEqual({
        from: "(none)",
        to: "kai — not you",
      });
    });
  });

  it("omits agent_owner for a consultancy intent naming no agent", async () => {
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/escalate-engagement",
      payload: {
        patch: { target_level: "consultancy", use_case: "need help" },
      },
    });
    expect(res.statusCode).toBe(200);
    expect(res.json().diff.agent_owner).toBeUndefined();
  });
});

describe("POST /v1/concierge/proposals/escalate-engagement/confirm", () => {
  it("dispatches a review to POST /v1/interactions with engagement_level=review", async () => {
    let interactBody: unknown;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, opts?: RequestInit) => {
        interactBody = JSON.parse(opts!.body as string);
        expect(url).toBe(`${GATEWAY}/v1/interactions`);
        return {
          ok: true,
          status: 200,
          json: async () => ({ status: "ok", thread_id: "th-1" }),
        };
      }),
    );
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/escalate-engagement/confirm",
      payload: {
        patch: {
          target_level: "review",
          agent_id: STRANGER_AGENT.agent_id,
          topic: "pricing",
          text: "can we go deeper?",
        },
      },
    });
    expect(res.statusCode).toBe(200);
    expect(interactBody).toEqual({
      agent_id: STRANGER_AGENT.agent_id,
      engagement_level: "review",
      payload: { topic: "pricing", text: "can we go deeper?" },
    });
  });

  it("carries source_kind/source_id through when continuing from a prior ask", async () => {
    let interactBody: any;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        interactBody = JSON.parse(opts!.body as string);
        return { ok: true, status: 200, json: async () => ({ status: "ok" }) };
      }),
    );
    const app = buildApp();
    await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/escalate-engagement/confirm",
      payload: {
        patch: {
          target_level: "review",
          agent_id: STRANGER_AGENT.agent_id,
          topic: "pricing",
          text: "continuing our chat",
          source_kind: "ask",
          source_id: "q-1",
        },
      },
    });
    expect(interactBody.payload.source_kind).toBe("ask");
    expect(interactBody.payload.source_id).toBe("q-1");
  });

  it("dispatches a consultancy intent to POST /v1/consultancies", async () => {
    let intentBody: unknown;
    let intentUrl: string | undefined;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, opts?: RequestInit) => {
        intentUrl = url;
        intentBody = JSON.parse(opts!.body as string);
        return {
          ok: true,
          status: 200,
          json: async () => ({ status: "ok", intent_id: "i-1" }),
        };
      }),
    );
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/escalate-engagement/confirm",
      payload: {
        patch: { target_level: "consultancy", use_case: "need help" },
      },
    });
    expect(res.statusCode).toBe(200);
    expect(intentUrl).toBe(`${GATEWAY}/v1/consultancies`);
    expect(intentBody).toEqual({
      agent_id: undefined,
      use_case: "need help",
      expected_value: undefined,
    });
  });

  it("rejects a field outside the whitelist without ever calling the gateway", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/escalate-engagement/confirm",
      payload: { patch: { target_level: "review", bogus: "x" } },
    });
    expect(res.statusCode).toBe(400);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("rejects an incomplete review patch without ever calling the gateway", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const app = buildApp();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/proposals/escalate-engagement/confirm",
      payload: {
        patch: {
          target_level: "review",
          agent_id: "11111111-1111-4111-8111-111111111111",
        },
      },
    });
    expect(res.statusCode).toBe(400);
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

describe("agent_id in upstream paths", () => {
  it.each(["", "/confirm"])(
    "escalate-engagement%s answers 400 for any other value",
    async (suffix) => {
      const fetchMock = vi.fn();
      vi.stubGlobal("fetch", fetchMock);
      const app = buildApp();
      for (const agent_id of ["not-an-id", "..", "two/parts"]) {
        const res = await app.inject({
          method: "POST",
          url: `/v1/concierge/proposals/escalate-engagement${suffix}`,
          payload: {
            patch: { target_level: "consultancy", agent_id, use_case: "help" },
          },
        });
        expect(res.statusCode).toBe(400);
        expect(res.json().reason).toBe("invalid agent_id");
      }
      expect(fetchMock).not.toHaveBeenCalled();
    },
  );
});
