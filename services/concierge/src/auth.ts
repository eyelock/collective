// Bearer-token authentication for every concierge route.
//
// The check is decided by the route the router MATCHED, never by the raw URL:
// the router percent-decodes before matching, so one route has many spellings
// (/v1/members, /%76%31/members, ...). Every route needs a token unless it is
// listed in PUBLIC_ROUTES, so a new route is closed until someone opens it. An
// unmatched path has no route and is refused too.
//
// Refused requests are limited per address. The limit is only consulted once a
// request is about to be refused, so a caller with a valid token is never
// counted or slowed, whoever else shares the address: behind the web UI every
// user arrives from the same one.
import "./fastify-types.js";
import rateLimit from "@fastify/rate-limit";
import type { FastifyInstance, FastifyReply, FastifyRequest } from "fastify";
import {
  decodeJwt,
  jwtVerify,
  type JWTPayload,
  type JWTVerifyGetKey,
} from "jose";

const PUBLIC_ROUTES: ReadonlySet<string> = new Set(["/health"]);

export interface RefusedLimit {
  // Refused requests one address may make in a window before it is answered 429.
  max: number;
  windowSeconds: number;
  // Addresses counted at once; the least recently seen is dropped beyond this.
  addresses: number;
}

export const DEFAULT_REFUSED_LIMIT: RefusedLimit = {
  max: 60,
  windowSeconds: 60,
  addresses: 5000,
};

// refusedLimitFrom reads the limit from the environment. A value that is not a
// positive whole number is ignored, so a typo cannot switch the limit off.
export function refusedLimitFrom(
  env: Record<string, string | undefined>,
): RefusedLimit {
  const read = (name: string, fallback: number): number => {
    const value = Number(env[name]);
    return Number.isSafeInteger(value) && value > 0 ? value : fallback;
  };
  return {
    max: read("CONCIERGE_REFUSED_LIMIT", DEFAULT_REFUSED_LIMIT.max),
    windowSeconds: read(
      "CONCIERGE_REFUSED_WINDOW_SECONDS",
      DEFAULT_REFUSED_LIMIT.windowSeconds,
    ),
    addresses: DEFAULT_REFUSED_LIMIT.addresses,
  };
}

interface CollectiveClaims extends JWTPayload {
  partner_id?: string;
  partner_role?: string;
  collective_id?: string;
  preferred_username?: string;
}

// registerAuth must be called before any route is registered. It runs at
// onRequest, so a refused caller's body is never read or parsed.
export async function registerAuth(
  fastify: FastifyInstance,
  jwksByIssuer: ReadonlyMap<string, JWTVerifyGetKey>,
  audience: string,
  refusedLimit: RefusedLimit = DEFAULT_REFUSED_LIMIT,
): Promise<void> {
  // global: false, so no route is limited just by existing: the hook below
  // counts, and only what it refuses. The address is the connection's own;
  // forwarded headers are not read.
  await fastify.register(rateLimit, {
    global: false,
    max: refusedLimit.max,
    timeWindow: refusedLimit.windowSeconds * 1000,
    cache: refusedLimit.addresses,
  });
  const countRefusal = fastify.createRateLimit();

  // refuse counts the request and answers it: 401, or 429 once its address has
  // used up the window's refused requests.
  async function refuse(
    req: FastifyRequest,
    reply: FastifyReply,
    reason: string,
  ): Promise<FastifyReply> {
    const count = await countRefusal(req);
    if (!count.isAllowed && count.isExceeded) {
      reply
        .code(429)
        .header("retry-after", count.ttlInSeconds)
        .send({ status: "denied", reason: "too many refused requests" });
      return reply;
    }
    reply.code(401).send({ status: "denied", reason });
    return reply;
  }

  fastify.addHook("onRequest", async (req, reply) => {
    const route = req.routeOptions.url;
    if (route !== undefined && PUBLIC_ROUTES.has(route)) return;

    const header = req.headers.authorization;
    if (!header || !header.startsWith("Bearer ")) {
      return refuse(req, reply, "missing Authorization: Bearer header");
    }
    const token = header.slice("Bearer ".length).trim();
    if (!token) {
      return refuse(req, reply, "empty bearer token");
    }

    try {
      // ADR-0104 three-step: read iss without verifying, allowlist-gate, then
      // verify against that issuer's keyset only.
      const unverified = decodeJwt(token);
      // A session that has run out is always answered 401, never counted: the
      // web UI sends the user to sign in again on a 401 only. The unverified
      // date is used to refuse, never to accept.
      if (
        typeof unverified.exp === "number" &&
        unverified.exp <= Math.floor(Date.now() / 1000)
      ) {
        reply.code(401).send({
          status: "denied",
          reason: 'invalid token: "exp" claim timestamp check failed',
        });
        return reply;
      }
      const iss = unverified.iss;
      if (!iss) {
        return refuse(req, reply, "token missing iss claim");
      }
      const jwks = jwksByIssuer.get(iss);
      if (!jwks) {
        return refuse(req, reply, "untrusted issuer");
      }
      const { payload } = await jwtVerify(token, jwks, {
        issuer: iss,
        audience,
      });
      const claims = payload as CollectiveClaims;
      const partnerId = claims.partner_id ?? claims.sub;
      if (!partnerId) {
        return refuse(req, reply, "token has no partner_id or sub claim");
      }
      const collectiveSlug = claims.collective_id;
      if (!collectiveSlug) {
        return refuse(req, reply, "token missing collective_id claim");
      }
      req.partnerId = partnerId;
      req.collectiveSlug = collectiveSlug;
      req.rawToken = token;
      req.username = claims.preferred_username ?? "";
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      return refuse(req, reply, `invalid token: ${msg}`);
    }
  });
}
