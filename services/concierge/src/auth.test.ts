import http from "node:http";
import type { AddressInfo } from "node:net";
import { describe, it, expect, beforeAll, afterAll, beforeEach } from "vitest";
import Fastify, { type FastifyInstance } from "fastify";
import { createLocalJWKSet, exportJWK, generateKeyPair, SignJWT } from "jose";
import { registerAuth } from "./auth.js";

const ISSUER = "http://issuer.test/realms/c0";
const AUDIENCE = "collective-platform";

let app: FastifyInstance;
let port: number;
let token: string;
let reached: string[] = [];
let parsed = 0;

beforeAll(async () => {
  const { publicKey, privateKey } = await generateKeyPair("RS256");
  const jwk = { ...(await exportJWK(publicKey)), kid: "k1", alg: "RS256" };
  token = await new SignJWT({ collective_id: "c0" })
    .setProtectedHeader({ alg: "RS256", kid: "k1" })
    .setIssuer(ISSUER)
    .setAudience(AUDIENCE)
    .setSubject("partner-1")
    .setExpirationTime("1h")
    .sign(privateKey);

  app = Fastify();
  await registerAuth(
    app,
    new Map([[ISSUER, createLocalJWKSet({ keys: [jwk] })]]),
    AUDIENCE,
  );
  app.addContentTypeParser(
    "text/x-counted",
    { parseAs: "string" },
    (_req, body, done) => {
      parsed++;
      done(null, body);
    },
  );
  app.get("/health", async () => ({ status: "ok" }));
  app.get("/v1/members", async (req) => {
    reached.push(req.url);
    return { caller: req.partnerId };
  });
  app.post("/v1/concierge/chat", async (req) => {
    reached.push(req.url);
    return {};
  });
  app.get("/unprefixed", async (req) => {
    reached.push(req.url);
    return {};
  });
  await app.listen({ port: 0, host: "127.0.0.1" });
  port = (app.server.address() as AddressInfo).port;
});

afterAll(async () => {
  await app.close();
});

beforeEach(() => {
  reached = [];
  parsed = 0;
});

// A real socket, so the path reaches the router exactly as written here.
function send(
  path: string,
  opts: {
    method?: string;
    headers?: Record<string, string>;
    body?: string;
  } = {},
): Promise<{ status: number; body: string }> {
  return new Promise((resolve, reject) => {
    const req = http.request(
      {
        host: "127.0.0.1",
        port,
        path,
        method: opts.method ?? "GET",
        headers: opts.headers,
      },
      (res) => {
        let body = "";
        res.on("data", (chunk) => (body += chunk));
        res.on("end", () => resolve({ status: res.statusCode ?? 0, body }));
      },
    );
    req.on("error", reject);
    req.end(opts.body);
  });
}

const SPELLINGS = [
  "/v1/members",
  "/%76%31/members",
  "/v%31/members",
  "/%761/members",
  "/v1/%6Dembers",
  "/v1/members?x=1",
  "/%76%31/members?x=1",
];

describe("concierge auth", () => {
  it.each(SPELLINGS)("refuses %s without a token", async (path) => {
    const res = await send(path);
    expect(res.status).toBe(401);
    expect(reached).toEqual([]);
  });

  it.each(SPELLINGS)("serves %s with a valid token", async (path) => {
    const res = await send(path, {
      headers: { authorization: `Bearer ${token}` },
    });
    expect(res.status).toBe(200);
    expect(JSON.parse(res.body)).toEqual({ caller: "partner-1" });
  });

  it.each(["/v1/concierge/chat", "/%76%31/concierge/chat"])(
    "refuses POST %s without a token, before reading the body",
    async (path) => {
      const res = await send(path, {
        method: "POST",
        headers: { "content-type": "text/x-counted" },
        body: "hello",
      });
      expect(res.status).toBe(401);
      expect(parsed).toBe(0);
      expect(reached).toEqual([]);
    },
  );

  // The eval MCP tools come through here, so an evals token does not work over
  // MCP (ADR-0198).
  it("refuses an evals token, which is not a sign-in", async () => {
    const res = await send("/v1/members", {
      headers: { authorization: "Bearer cpt_abc" },
    });
    expect(res.status).toBe(401);
  });

  it("refuses the automatic HEAD route without a token", async () => {
    const res = await send("/%76%31/members", { method: "HEAD" });
    expect(res.status).toBe(401);
    expect(reached).toEqual([]);
  });

  it("is closed by default for a route outside /v1/", async () => {
    expect((await send("/unprefixed")).status).toBe(401);
    expect(reached).toEqual([]);
  });

  it("refuses an unmatched path without a token", async () => {
    expect((await send("/nothing")).status).toBe(401);
  });

  it.each(["/health", "/%68ealth"])("leaves %s public", async (path) => {
    expect((await send(path)).status).toBe(200);
  });
});
