// Multi-realm OIDC bearer validation for collective-mcp (ADR-0104).
//
// Mirrors the concierge service's three-step verifier (services/concierge/src/index.ts):
// read the trusted issuer set from OIDC_ISSUER_URLS (comma-separated) with a single
// OIDC_ISSUER_URL fallback for dev; build one JWKS per issuer; on each request read the
// token's `iss` WITHOUT verifying, reject any issuer not on the allowlist BEFORE crypto,
// then verify against that issuer's keyset only with `iss` re-asserted.
//
// collective-mcp was the lone ADR-0104 surface still on the scalar issuer: a c1 partner's
// c1-issued token was rejected here (issuer mismatch with c0), which 401'd the concierge's
// MCP handshake on c1, dropped the chat loop into its no-tools fallback, and made the front
// door confabulate agents (issue #239).

import { type IncomingMessage } from "node:http";
import {
  createRemoteJWKSet,
  decodeJwt,
  jwtVerify,
  type JWTPayload,
} from "jose";
import { type AuthResult } from "./handler.js";

type JwksFn = ReturnType<typeof createRemoteJWKSet>;

const DEFAULT_ISSUER = "http://localhost:8080/realms/c0";

interface CollectiveClaims extends JWTPayload {
  partner_id?: string;
  collective_id?: string;
}

// parseIssuerURLs reads the trusted issuer set: OIDC_ISSUER_URLS (comma-separated) wins;
// otherwise the single OIDC_ISSUER_URL, or a dev default. Identical to the concierge so
// the two verifiers trust exactly the same realms.
export function parseIssuerURLs(
  env: NodeJS.ProcessEnv = process.env,
): string[] {
  const multi = env.OIDC_ISSUER_URLS;
  if (multi) {
    return multi
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
  }
  return [env.OIDC_ISSUER_URL ?? DEFAULT_ISSUER];
}

// buildJwksByIssuer maps each trusted issuer to its Keycloak JWKS endpoint. The keyset is
// fetched from the issuer's public certs URL (no internal-mesh rewrite) — same as the
// concierge, which already proves this resolves in prod.
export function buildJwksByIssuer(issuers: string[]): Map<string, JwksFn> {
  return new Map(
    issuers.map((iss) => [
      iss,
      createRemoteJWKSet(new URL(`${iss}/protocol/openid-connect/certs`)),
    ]),
  );
}

// makeValidateBearer returns the validateToken dependency the HTTP handler injects.
// Three-step (ADR-0104): read `iss` unverified → allowlist-gate before any crypto →
// verify against that issuer's keyset only with `iss` re-asserted. Returns null on any
// failure (the handler maps null to 401), so a token from an untrusted realm can never
// open a session.
export function makeValidateBearer(
  jwksByIssuer: Map<string, JwksFn>,
  audience: string,
): (req: IncomingMessage) => Promise<AuthResult | null> {
  return async (req) => {
    const header = req.headers["authorization"];
    if (!header?.startsWith("Bearer ")) return null;
    const token = header.slice("Bearer ".length).trim();
    if (!token) return null;
    try {
      const iss = decodeJwt(token).iss;
      if (!iss) return null;
      const jwks = jwksByIssuer.get(iss);
      if (!jwks) return null; // untrusted issuer — reject before any cryptographic op
      const { payload } = await jwtVerify(token, jwks, {
        issuer: iss,
        audience,
      });
      const claims = payload as CollectiveClaims;
      const partnerId = claims.partner_id ?? claims.sub;
      if (!partnerId) return null;
      return { token, partnerId };
    } catch {
      return null;
    }
  };
}
