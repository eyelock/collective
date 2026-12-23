import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type { FastifyInstance } from "fastify";

// index.ts starts its server on import, so capture the instance and keep it
// off the network; requests are driven with inject().
const captured = vi.hoisted(() => ({ app: undefined as unknown }));

vi.mock("fastify", async (importOriginal) => {
  const real = await importOriginal<typeof import("fastify")>();
  return {
    ...real,
    default: (options: object) => {
      const app = real.default(options);
      app.listen = (async () => "") as typeof app.listen;
      captured.app = app;
      return app;
    },
  };
});

vi.mock("jose", () => ({
  createRemoteJWKSet: () => ({}),
  decodeJwt: () => ({ iss: "http://localhost:8080/realms/c0" }),
  jwtVerify: async () => ({
    payload: { partner_id: "partner", collective_id: "c0" },
  }),
}));

const AGENT = "3f2b8c1a-9d4e-4f6a-8b2c-1e5d7a9c0b34";
const OTHER_VALUES = ["not-an-id", "two/parts", `${AGENT}-extra`, "1234"];
const headers = { authorization: "Bearer token" };

let app: FastifyInstance;
let calls: string[];

beforeAll(async () => {
  await import("./index.js");
  app = captured.app as FastifyInstance;
  await app.ready();
});

function stubUpstream(): void {
  calls = [];
  vi.stubGlobal("fetch", async (url: string) => {
    calls.push(new URL(url).pathname);
    return new Response("[]", { status: 200 });
  });
}

afterEach(() => vi.unstubAllGlobals());

describe("agent ids in upstream paths", () => {
  it("broker looks up skills only for a well-formed id", async () => {
    for (const id of OTHER_VALUES) {
      stubUpstream();
      await app.inject({
        method: "POST",
        url: "/v1/concierge/broker",
        headers,
        payload: { agent_id: id },
      });
      // The gateway still receives the request and answers for itself.
      expect(calls).toEqual(["/v1/interactions"]);
    }

    stubUpstream();
    await app.inject({
      method: "POST",
      url: "/v1/concierge/broker",
      headers,
      payload: { agent_id: AGENT },
    });
    expect(calls).toEqual([`/v1/agents/${AGENT}/skills`, "/v1/interactions"]);
  });

  it("probe fetches only well-formed ids", async () => {
    stubUpstream();
    const res = await app.inject({
      method: "POST",
      url: "/v1/concierge/probe",
      headers,
      payload: { agent_ids: [...OTHER_VALUES, AGENT] },
    });
    expect(res.statusCode).toBe(200);
    expect(calls.filter((p) => p !== "/v1/demand/signals")).toEqual([
      `/v1/agents/${AGENT}`,
      "/v1/interactions",
    ]);
  });

  it("the agent proxy answers 400 for any other value", async () => {
    stubUpstream();
    const res = await app.inject({
      method: "GET",
      url: "/v1/agents/not-an-id",
      headers,
    });
    expect(res.statusCode).toBe(400);
    expect(res.json()).toEqual({ status: "error", reason: "invalid agent_id" });
    expect(calls).toEqual([]);

    await app.inject({ method: "GET", url: `/v1/agents/${AGENT}`, headers });
    expect(calls).toEqual([`/v1/agents/${AGENT}`]);
  });
});
