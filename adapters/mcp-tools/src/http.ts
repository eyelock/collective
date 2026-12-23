// Shared HTTP helpers for the MCP tool/resource catalogue.

// readJson reads a fetch Response as JSON, but first asserts the upstream
// actually returned JSON. A misrouted call — e.g. an MCP server addressing a
// mesh peer via the public edge, where /v1/* lands on a service that lacks the
// route — receives Go's plain-text "404 page not found". Calling r.json() on
// that throws an opaque "Unexpected non-whitespace character after JSON at
// position 4" that reads like a serialization bug and hides the real cause
// (ADR-0113). Surfacing the status, content-type, and a body snippet names it.
//
// Structured upstream errors (a concierge 4xx with an application/json body)
// pass straight through unchanged — handlers already branch on those.
export async function readJson(r: Response): Promise<unknown> {
  const contentType = r.headers?.get("content-type") ?? "";
  if (!contentType.includes("application/json")) {
    const snippet = (await r.text()).trim().slice(0, 200);
    throw new Error(
      `expected JSON but got HTTP ${r.status} (${contentType || "no content-type"})` +
        (snippet ? `: ${snippet}` : ""),
    );
  }
  return r.json();
}
