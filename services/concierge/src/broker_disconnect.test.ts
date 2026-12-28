// The broker route ends its gateway request when its own caller disconnects.
// The route lives in index.ts, which listens on import, so this drives the real
// server over loopback with one stub standing in for the gateway, the registry
// and the token issuer.
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";
import http from "node:http";
import net from "node:net";
import type { AddressInfo } from "node:net";
import { exportJWK, generateKeyPair, SignJWT } from "jose";

const AGENT = "11111111-1111-4111-8111-111111111111";

interface Held {
  res: http.ServerResponse;
  closed: Promise<void>;
}

let stub: http.Server;
let url: string;
let token: string;
let jwk: object;
// Requests the stub holds open until the test answers them.
const interactions: Held[] = [];
const skillLookups: Held[] = [];
let holdSkills = false;

function hold(list: Held[], res: http.ServerResponse) {
  list.push({
    res,
    closed: new Promise((resolve) => res.once("close", () => resolve())),
  });
}

async function freePort(): Promise<number> {
  const server = net.createServer();
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  const { port } = server.address() as AddressInfo;
  await new Promise((r) => server.close(r));
  return port;
}

// broker calls the route as a caller that can hang up.
function broker(signal?: AbortSignal) {
  return fetch(`${url}/v1/concierge/broker`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Authorization: `Bearer ${token}`,
    },
    body: JSON.stringify({ agent_id: AGENT, payload: { query: "hello" } }),
    signal,
  });
}

beforeAll(async () => {
  const { publicKey, privateKey } = await generateKeyPair("RS256");
  jwk = { ...(await exportJWK(publicKey)), kid: "k", alg: "RS256" };

  stub = http.createServer((req, res) => {
    if (req.url?.endsWith("/certs"))
      return res.end(JSON.stringify({ keys: [jwk] }));
    if (req.url === "/v1/interactions") return hold(interactions, res);
    if (req.url?.endsWith("/skills") && holdSkills)
      return hold(skillLookups, res);
    res.end("[]");
  });
  await new Promise<void>((r) => stub.listen(0, "127.0.0.1", r));
  const base = `http://127.0.0.1:${(stub.address() as AddressInfo).port}`;
  const issuer = `${base}/realms/c0`;

  token = await new SignJWT({ partner_id: "p", collective_id: "c0" })
    .setProtectedHeader({ alg: "RS256", kid: "k" })
    .setIssuer(issuer)
    .setAudience("collective-platform")
    .setSubject("p")
    .setExpirationTime("5m")
    .sign(privateKey);

  const port = await freePort();
  url = `http://127.0.0.1:${port}`;
  vi.stubEnv("CONCIERGE_PORT", String(port));
  vi.stubEnv("GATEWAY_URL", base);
  vi.stubEnv("REGISTRY_URL", base);
  vi.stubEnv("OIDC_ISSUER_URL", issuer);
  vi.stubEnv("OIDC_ISSUER_URLS", "");
  vi.stubEnv("OIDC_AUDIENCE", "collective-platform");
  await import("./index.js");
  await vi.waitFor(async () => expect((await fetch(`${url}/health`)).ok));
});

afterAll(() => {
  vi.unstubAllEnvs();
  stub.closeAllConnections();
  stub.close();
});

describe("POST /v1/concierge/broker", () => {
  it("returns the gateway's answer to a caller that waits", async () => {
    const answer = broker();
    await vi.waitFor(() => expect(interactions).toHaveLength(1));
    const held = interactions.pop()!;
    held.res.statusCode = 201;
    held.res.end(JSON.stringify({ status: "ok" }));

    const res = await answer;
    expect(res.status).toBe(201);
    expect(await res.json()).toEqual({ status: "ok" });
  });

  it("ends the gateway request when the caller disconnects", async () => {
    const caller = new AbortController();
    const answer = broker(caller.signal).catch(() => "gone");
    await vi.waitFor(() => expect(interactions).toHaveLength(1));
    const held = interactions.pop()!;

    caller.abort();

    await held.closed;
    expect(held.res.writableFinished).toBe(false);
    expect(await answer).toBe("gone");
  });

  it("never sends the gateway request for a caller that has already left", async () => {
    holdSkills = true;
    const caller = new AbortController();
    const answer = broker(caller.signal).catch(() => "gone");
    await vi.waitFor(() => expect(skillLookups).toHaveLength(1));

    caller.abort();
    await answer;
    // Give the concierge time to see the disconnect before the lookup returns.
    await new Promise((r) => setTimeout(r, 100));
    skillLookups.pop()!.res.end("[]");
    await new Promise((r) => setTimeout(r, 200));

    expect(interactions).toHaveLength(0);
    holdSkills = false;
  });
});
