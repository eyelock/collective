// How the Concierge reads and answers a refusal from an upstream service: the
// caller is not an active member (401), or that could not be checked (503).
// Every other failed call is left to the route that made it.
import type { FastifyReply, FastifyRequest } from "fastify";

export class CallerRefused extends Error {
  constructor(
    readonly status: 401 | 503,
    reason: string,
  ) {
    super(reason);
  }
}

// refusalIn picks the refusal among upstream statuses, 401 before 503.
export function refusalIn(statuses: number[]): CallerRefused | undefined {
  if (statuses.includes(401)) {
    return new CallerRefused(401, "account not active");
  }
  if (statuses.includes(503)) {
    return new CallerRefused(503, "account check unavailable");
  }
  return undefined;
}

export function throwIfRefused(status: number): void {
  const refused = refusalIn([status]);
  if (refused) throw refused;
}

export function refusalAnswer(reply: FastifyReply, refused: CallerRefused) {
  reply.code(refused.status);
  return { status: "denied", reason: refused.message };
}

// Route options that answer a CallerRefused thrown by a route's lookups. Any
// other error goes on to Fastify's default handling.
export const answersRefusal = {
  errorHandler(err: unknown, _req: FastifyRequest, reply: FastifyReply) {
    if (!(err instanceof CallerRefused)) return reply.send(err);
    return reply.send(refusalAnswer(reply, err));
  },
};
