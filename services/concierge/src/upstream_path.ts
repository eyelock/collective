// Values that become part of an upstream request path are checked here first.
// Callers must not build the path on null.
import type { FastifyReply } from "fastify";

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

// uuidSegment returns the path segment for a record id (a UUID), or null when
// the value is anything else.
export function uuidSegment(value: unknown): string | null {
  if (typeof value !== "string" || !UUID.test(value)) return null;
  return encodeURIComponent(value);
}

// nameSegment returns the path segment for a username or workspace slug, or
// null when the value cannot be a segment of its own: empty, "." or "..".
export function nameSegment(value: unknown): string | null {
  if (typeof value !== "string") return null;
  if (value === "" || value === "." || value === "..") return null;
  return encodeURIComponent(value);
}

// invalidValue answers 400 for a value that failed one of the checks above.
export function invalidValue(reply: FastifyReply, name: string) {
  reply.code(400);
  return { status: "error", reason: `invalid ${name}` };
}
