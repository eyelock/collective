// Values that become part of an upstream request path are checked here first.

const AGENT_ID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

// agentIdSegment returns the path segment for an agent id (a UUID), or null
// when the value is anything else. Callers must not build the path on null.
export function agentIdSegment(value: unknown): string | null {
  if (typeof value !== "string" || !AGENT_ID.test(value)) return null;
  return encodeURIComponent(value);
}
