import { describe, it, expect, vi, afterEach } from "vitest";
import Fastify from "fastify";
import { registerDiscoverRoutes } from "./routes_discover.js";

const REGISTRY = "http://fake-registry";
const GATEWAY = "http://fake-gateway";
const TOKEN = "test-bearer-token";

const ID_A = "11111111-1111-4111-8111-111111111111";
const ID_B = "22222222-2222-4222-8222-222222222222";

const agent = (id: string) => ({ agent_id: id, name: `agent-${id}` });

function buildApp() {
  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = TOKEN;
    (req as any).partnerId = "partner-1";
  });
  registerDiscoverRoutes(app, REGISTRY, GATEWAY);
  return app;
}

// Answers each registry URL with what `registry` returns for it. The gateway
// accepts every probe with a "cannot handle", which is a demand gap, so a
// route that goes on after a refusal is seen calling it.
function mockFetch(
  registry: (path: string) => { status: number; body?: unknown },
) {
  const mock = vi.fn(async (url: string) => {
    const { status, body } = url.startsWith(REGISTRY)
      ? registry(url.slice(REGISTRY.length))
      : { status: 200, body: { status: "ok", result: { can_handle: false } } };
    return {
      ok: status >= 200 && status < 300,
      status,
      json: async () => body ?? {},
    };
  });
  vi.stubGlobal("fetch", mock);
  return mock;
}

function gatewayCalls(mock: ReturnType<typeof mockFetch>) {
  return mock.mock.calls.filter(([url]) => url.startsWith(GATEWAY));
}

afterEach(() => {
  vi.unstubAllGlobals();
});

const ROUTES = [
  {
    name: "discover",
    request: {
      method: "GET" as const,
      url: "/v1/concierge/discover?q=joke",
    },
  },
  {
    name: "probe without agent_ids",
    request: {
      method: "POST" as const,
      url: "/v1/concierge/probe",
      payload: { query: "joke" },
    },
  },
  {
    name: "probe with agent_ids",
    request: {
      method: "POST" as const,
      url: "/v1/concierge/probe",
      payload: { query: "joke", agent_ids: [ID_A, ID_B] },
    },
  },
];

describe.each(ROUTES)("$name: registry refusal", ({ request }) => {
  it.each([
    [401, 401, { status: "denied", reason: "account not active" }],
    [503, 503, { status: "denied", reason: "account check unavailable" }],
    [500, 502, { status: "error", reason: "registry returned 500" }],
  ])(
    "answers a registry %i with %i and calls the gateway for nothing",
    async (registryStatus, status, body) => {
      const mock = mockFetch(() => ({ status: registryStatus }));
      const res = await buildApp().inject(request);
      expect(res.statusCode).toBe(status);
      expect(res.json()).toEqual(body);
      expect(gatewayCalls(mock)).toEqual([]);
    },
  );
});

describe("probe with agent_ids: one lookup of several fails", () => {
  const request = {
    method: "POST" as const,
    url: "/v1/concierge/probe",
    payload: { query: "joke", agent_ids: [ID_A, ID_B] },
  };
  const lookups = (statusA: number, statusB: number) =>
    mockFetch((path) =>
      path.endsWith(ID_A)
        ? { status: statusA, body: agent(ID_A) }
        : { status: statusB, body: agent(ID_B) },
    );

  it.each([
    [200, 401, 401],
    [200, 503, 503],
    [200, 500, 502],
    [503, 401, 401],
    [500, 503, 503],
  ])(
    "lookups of %i and %i answer %i and probe no agent",
    async (statusA, statusB, status) => {
      const mock = lookups(statusA, statusB);
      const res = await buildApp().inject(request);
      expect(res.statusCode).toBe(status);
      expect(gatewayCalls(mock)).toEqual([]);
    },
  );

  it.each([404, 403])(
    "skips an agent whose lookup answers %i",
    async (status) => {
      lookups(200, status);
      const res = await buildApp().inject(request);
      expect(res.statusCode).toBe(200);
      expect(res.json().candidates.map((c: any) => c.agent.agent_id)).toEqual([
        ID_A,
      ]);
    },
  );
});
