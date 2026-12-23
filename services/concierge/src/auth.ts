// Bearer-token authentication for every concierge route.
//
// The check is decided by the route the router MATCHED, never by the raw URL:
// the router percent-decodes before matching, so one route has many spellings
// (/v1/members, /%76%31/members, ...). Every route needs a token unless it is
// listed in PUBLIC_ROUTES, so a new route is closed until someone opens it. An
// unmatched path has no route and is refused too.
import "./fastify-types.js";
import type { FastifyInstance } from "fastify";
import {
  decodeJwt,
  jwtVerify,
  type JWTPayload,
  type JWTVerifyGetKey,
} from "jose";

const PUBLIC_ROUTES: ReadonlySet<string> = new Set(["/health"]);

interface CollectiveClaims extends JWTPayload {
  partner_id?: string;
  partner_role?: string;
  collective_id?: string;
  preferred_username?: string;
}

// registerAuth must be called before any route is registered. It runs at
// onRequest, so a refused caller's body is never read or parsed.
export function registerAuth(
  fastify: FastifyInstance,
  jwksByIssuer: ReadonlyMap<string, JWTVerifyGetKey>,
  audience: string,
): void {
  fastify.addHook("onRequest", async (req, reply) => {
    const route = req.routeOptions.url;
    if (route !== undefined && PUBLIC_ROUTES.has(route)) return;

    const header = req.headers.authorization;
    if (!header || !header.startsWith("Bearer ")) {
      reply.code(401).send({
        status: "denied",
        reason: "missing Authorization: Bearer header",
      });
      return reply;
    }
    const token = header.slice("Bearer ".length).trim();
    if (!token) {
      reply.code(401).send({ status: "denied", reason: "empty bearer token" });
      return reply;
    }

    try {
      // ADR-0104 three-step: read iss without verifying, allowlist-gate, then
      // verify against that issuer's keyset only.
      const unverified = decodeJwt(token);
      const iss = unverified.iss;
      if (!iss) {
        reply
          .code(401)
          .send({ status: "denied", reason: "token missing iss claim" });
        return reply;
      }
      const jwks = jwksByIssuer.get(iss);
      if (!jwks) {
        reply.code(401).send({ status: "denied", reason: "untrusted issuer" });
        return reply;
      }
      const { payload } = await jwtVerify(token, jwks, {
        issuer: iss,
        audience,
      });
      const claims = payload as CollectiveClaims;
      const partnerId = claims.partner_id ?? claims.sub;
      if (!partnerId) {
        reply.code(401).send({
          status: "denied",
          reason: "token has no partner_id or sub claim",
        });
        return reply;
      }
      const collectiveSlug = claims.collective_id;
      if (!collectiveSlug) {
        reply.code(401).send({
          status: "denied",
          reason: "token missing collective_id claim",
        });
        return reply;
      }
      req.partnerId = partnerId;
      req.collectiveSlug = collectiveSlug;
      req.rawToken = token;
      req.username = claims.preferred_username ?? "";
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      reply
        .code(401)
        .send({ status: "denied", reason: `invalid token: ${msg}` });
      return reply;
    }
  });
}
