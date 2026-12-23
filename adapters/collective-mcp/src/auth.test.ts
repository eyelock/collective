import { describe, it, expect, vi, beforeEach } from "vitest";
import { type IncomingMessage } from "node:http";
import { jwtVerify } from "jose";
import {
  parseIssuerURLs,
  buildJwksByIssuer,
  makeValidateBearer,
} from "./auth.js";

// Keep decodeJwt + createRemoteJWKSet real (decode is a pure base64 read; the keyset is
// lazy and never fetched in these tests), but stub jwtVerify so we can assert the
// allowlist gate runs BEFORE any cryptographic verification — the cross-realm forgery
// guarantee (ADR-0104) — without standing up real Keycloak keys.
vi.mock("jose", async (importOriginal) => {
  const actual = await importOriginal<typeof import("jose")>();
  return { ...actual, jwtVerify: vi.fn() };
});

const C0 = "https://c0.example.test/realms/c0";
const C1 = "https://c1.example.test/realms/c1";
const AUD = "collective-platform";

// unsignedJwt builds a decodable-but-unverified token: real header/payload segments, a
// throwaway signature. decodeJwt only reads the payload, so this is enough to exercise the
// issuer gate without minting a real signature.
function unsignedJwt(payload: Record<string, unknown>): string {
  const seg = (o: unknown) =>
    Buffer.from(JSON.stringify(o)).toString("base64url");
  return `${seg({ alg: "none", typ: "JWT" })}.${seg(payload)}.sig`;
}

function reqWith(authorization?: string): IncomingMessage {
  return { headers: authorization ? { authorization } : {} } as IncomingMessage;
}

describe("parseIssuerURLs", () => {
  it("splits OIDC_ISSUER_URLS, trimming whitespace and dropping empties", () => {
    expect(parseIssuerURLs({ OIDC_ISSUER_URLS: ` ${C0} , ${C1} ,, ` })).toEqual(
      [C0, C1],
    );
  });

  it("falls back to the single OIDC_ISSUER_URL when the list is unset", () => {
    expect(parseIssuerURLs({ OIDC_ISSUER_URL: C0 })).toEqual([C0]);
  });

  it("prefers OIDC_ISSUER_URLS over OIDC_ISSUER_URL when both are set", () => {
    expect(
      parseIssuerURLs({ OIDC_ISSUER_URLS: C1, OIDC_ISSUER_URL: C0 }),
    ).toEqual([C1]);
  });

  it("uses the dev default when neither is set", () => {
    expect(parseIssuerURLs({})).toEqual(["http://localhost:8080/realms/c0"]);
  });
});

describe("buildJwksByIssuer", () => {
  it("keys a JWKS entry per trusted issuer without fetching", () => {
    const map = buildJwksByIssuer([C0, C1]);
    expect(map.has(C0)).toBe(true);
    expect(map.has(C1)).toBe(true);
    expect(map.has("https://evil.example.test/realms/x")).toBe(false);
  });
});

describe("makeValidateBearer", () => {
  const verify = vi.mocked(jwtVerify);

  beforeEach(() => {
    verify.mockReset();
  });

  it("rejects a token from an untrusted issuer BEFORE any crypto", async () => {
    // c0-only verifier; a c1-realm token must never validate (ADR-0104 invariant).
    const validate = makeValidateBearer(buildJwksByIssuer([C0]), AUD);
    const token = unsignedJwt({ iss: C1, partner_id: "p-c1" });
    expect(await validate(reqWith(`Bearer ${token}`))).toBeNull();
    expect(verify).not.toHaveBeenCalled();
  });

  it("verifies a trusted issuer's token against that issuer's keyset", async () => {
    verify.mockResolvedValue({
      payload: { iss: C1, partner_id: "p-c1" },
    } as unknown as Awaited<ReturnType<typeof jwtVerify>>);
    const jwks = buildJwksByIssuer([C0, C1]);
    const validate = makeValidateBearer(jwks, AUD);
    const token = unsignedJwt({ iss: C1, partner_id: "p-c1" });

    const result = await validate(reqWith(`Bearer ${token}`));

    expect(result).toEqual({ token, partnerId: "p-c1" });
    expect(verify).toHaveBeenCalledWith(token, jwks.get(C1), {
      issuer: C1,
      audience: AUD,
    });
  });

  it("falls back to the sub claim when partner_id is absent", async () => {
    verify.mockResolvedValue({
      payload: { iss: C0, sub: "user-sub" },
    } as unknown as Awaited<ReturnType<typeof jwtVerify>>);
    const validate = makeValidateBearer(buildJwksByIssuer([C0]), AUD);
    const result = await validate(
      reqWith(`Bearer ${unsignedJwt({ iss: C0, sub: "user-sub" })}`),
    );
    expect(result).toEqual({
      token: expect.any(String),
      partnerId: "user-sub",
    });
  });

  it("rejects when the verified token carries no partner_id or sub", async () => {
    verify.mockResolvedValue({
      payload: { iss: C0 },
    } as unknown as Awaited<ReturnType<typeof jwtVerify>>);
    const validate = makeValidateBearer(buildJwksByIssuer([C0]), AUD);
    expect(
      await validate(reqWith(`Bearer ${unsignedJwt({ iss: C0 })}`)),
    ).toBeNull();
  });

  it("rejects a token with no iss claim", async () => {
    const validate = makeValidateBearer(buildJwksByIssuer([C0]), AUD);
    expect(
      await validate(reqWith(`Bearer ${unsignedJwt({ partner_id: "p" })}`)),
    ).toBeNull();
    expect(verify).not.toHaveBeenCalled();
  });

  it("rejects a malformed (undecodable) token", async () => {
    const validate = makeValidateBearer(buildJwksByIssuer([C0]), AUD);
    expect(await validate(reqWith("Bearer not-a-jwt"))).toBeNull();
    expect(verify).not.toHaveBeenCalled();
  });

  it("rejects a missing or non-Bearer Authorization header", async () => {
    const validate = makeValidateBearer(buildJwksByIssuer([C0]), AUD);
    expect(await validate(reqWith(undefined))).toBeNull();
    expect(await validate(reqWith("Basic abc"))).toBeNull();
    expect(await validate(reqWith("Bearer "))).toBeNull();
  });
});
