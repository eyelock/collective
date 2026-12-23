import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import Fastify, { type FastifyInstance } from "fastify";
import {
  createLocalJWKSet,
  exportJWK,
  generateKeyPair,
  SignJWT,
  type JWTVerifyGetKey,
} from "jose";
import {
  DEFAULT_REFUSED_LIMIT,
  refusedLimitFrom,
  registerAuth,
  type RefusedLimit,
} from "./auth.js";

const ISSUER = "http://issuer.test/realms/c0";
const AUDIENCE = "collective-platform";
const ADDRESS = "10.0.0.1";

let jwks: JWTVerifyGetKey;
let valid: string;
let expired: string;
let forged: string;
let expiredUnknownKey: string;
let apps: FastifyInstance[] = [];

beforeAll(async () => {
  const trusted = await generateKeyPair("RS256");
  const other = await generateKeyPair("RS256");
  const jwk = {
    ...(await exportJWK(trusted.publicKey)),
    kid: "k1",
    alg: "RS256",
  };
  jwks = createLocalJWKSet({ keys: [jwk] });
  const sign = (key: CryptoKey, expiry: string | number) =>
    new SignJWT({ collective_id: "c0" })
      .setProtectedHeader({ alg: "RS256", kid: "k1" })
      .setIssuer(ISSUER)
      .setAudience(AUDIENCE)
      .setSubject("partner-1")
      .setExpirationTime(expiry)
      .sign(key);
  valid = await sign(trusted.privateKey, "1h");
  expired = await sign(trusted.privateKey, Math.floor(Date.now() / 1000) - 60);
  forged = await sign(other.privateKey, "1h");
  expiredUnknownKey = await sign(
    other.privateKey,
    Math.floor(Date.now() / 1000) - 60,
  );
});

afterEach(async () => {
  vi.useRealTimers();
  await Promise.all(apps.map((app) => app.close()));
  apps = [];
});

async function build(limit: Partial<RefusedLimit> = {}) {
  const app = Fastify();
  apps.push(app);
  await registerAuth(app, new Map([[ISSUER, jwks]]), AUDIENCE, {
    ...DEFAULT_REFUSED_LIMIT,
    max: 3,
    ...limit,
  });
  app.get("/health", async () => ({ status: "ok" }));
  app.get("/v1/members", async (req) => ({ caller: req.partnerId }));
  return app;
}

function get(
  app: FastifyInstance,
  {
    url = "/v1/members",
    token,
    from = ADDRESS,
    headers = {},
  }: {
    url?: string;
    token?: string;
    from?: string;
    headers?: Record<string, string>;
  } = {},
) {
  return app.inject({
    url,
    remoteAddress: from,
    headers: token ? { ...headers, authorization: `Bearer ${token}` } : headers,
  });
}

// spend uses up an address's refused requests and returns the next answer.
async function spend(app: FastifyInstance, from = ADDRESS) {
  for (let i = 0; i < 3; i++) {
    expect((await get(app, { from })).statusCode).toBe(401);
  }
  return get(app, { from });
}

describe("concierge limit on refused requests", () => {
  it("answers 429 once an address has used up its refused requests", async () => {
    const res = await spend(await build());
    expect(res.statusCode).toBe(429);
    expect(res.json()).toEqual({
      status: "denied",
      reason: "too many refused requests",
    });
    expect(Number(res.headers["retry-after"])).toBeGreaterThan(0);
    expect(Number(res.headers["retry-after"])).toBeLessThanOrEqual(60);
  });

  it.each([
    ["an empty token", " "],
    ["text that is not a token", "not-a-token"],
    ["a token signed by another key", "forged"],
  ])("counts %s", async (_name, kind) => {
    const app = await build();
    const token = kind === "forged" ? forged : kind;
    const statuses = [];
    for (let i = 0; i < 4; i++) {
      statuses.push((await get(app, { token })).statusCode);
    }
    expect(statuses).toEqual([401, 401, 401, 429]);
  });

  it("never limits a signed-in caller at an address that is over", async () => {
    const app = await build();
    expect((await spend(app)).statusCode).toBe(429);
    for (let i = 0; i < 10; i++) {
      const res = await get(app, { token: valid });
      expect(res.statusCode).toBe(200);
      expect(res.json()).toEqual({ caller: "partner-1" });
    }
  });

  it("does not count a signed-in caller's requests", async () => {
    const app = await build();
    for (let i = 0; i < 10; i++) await get(app, { token: valid });
    expect((await get(app)).statusCode).toBe(401);
  });

  it("never limits /health", async () => {
    const app = await build();
    expect((await spend(app)).statusCode).toBe(429);
    for (let i = 0; i < 10; i++) {
      expect((await get(app, { url: "/health" })).statusCode).toBe(200);
    }
  });

  it("answers an expired session 401, so the user can sign in again", async () => {
    const app = await build();
    expect((await spend(app)).statusCode).toBe(429);
    for (let i = 0; i < 10; i++) {
      expect((await get(app, { token: expired })).statusCode).toBe(401);
    }
  });

  it("answers 401 to an expired session signed by a key it no longer has", async () => {
    const app = await build();
    expect((await spend(app)).statusCode).toBe(429);
    const res = await get(app, { token: expiredUnknownKey });
    expect(res.statusCode).toBe(401);
  });

  it("does not count an expired session", async () => {
    const app = await build();
    for (let i = 0; i < 10; i++) await get(app, { token: expired });
    expect((await get(app)).statusCode).toBe(401);
  });

  it("gives the budget back after the window", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    const app = await build({ windowSeconds: 30 });
    expect((await spend(app)).statusCode).toBe(429);
    vi.setSystemTime(Date.now() + 29_000);
    expect((await get(app)).statusCode).toBe(429);
    vi.setSystemTime(Date.now() + 1_000);
    expect((await get(app)).statusCode).toBe(401);
  });

  it("counts each address on its own", async () => {
    const app = await build();
    expect((await spend(app)).statusCode).toBe(429);
    expect((await get(app, { from: "10.0.0.2" })).statusCode).toBe(401);
  });

  it("does not take the address from a forwarded header", async () => {
    const app = await build();
    expect((await spend(app)).statusCode).toBe(429);
    const res = await get(app, {
      headers: {
        "x-forwarded-for": "10.9.9.9",
        "x-real-ip": "10.9.9.9",
        forwarded: "for=10.9.9.9",
      },
    });
    expect(res.statusCode).toBe(429);
  });

  it("holds a bounded number of addresses", async () => {
    const app = await build({ addresses: 2 });
    expect((await spend(app)).statusCode).toBe(429);
    await get(app, { from: "10.0.0.2" });
    await get(app, { from: "10.0.0.3" });
    // The first address was dropped to make room, so it starts again.
    expect((await get(app)).statusCode).toBe(401);
  });
});

describe("refusedLimitFrom", () => {
  it("has defaults", () => {
    expect(refusedLimitFrom({})).toEqual({
      max: 60,
      windowSeconds: 60,
      addresses: 5000,
    });
  });

  it("reads the limit and the window", () => {
    expect(
      refusedLimitFrom({
        CONCIERGE_REFUSED_LIMIT: "5",
        CONCIERGE_REFUSED_WINDOW_SECONDS: "10",
      }),
    ).toEqual({ max: 5, windowSeconds: 10, addresses: 5000 });
  });

  it.each(["", "0", "-1", "1.5", "many", "Infinity"])("ignores %j", (value) => {
    expect(
      refusedLimitFrom({
        CONCIERGE_REFUSED_LIMIT: value,
        CONCIERGE_REFUSED_WINDOW_SECONDS: value,
      }),
    ).toEqual(DEFAULT_REFUSED_LIMIT);
  });
});
