// How a tool reports what happened (docs/protocol/mcp-tools.md). A call that did
// what was asked gives an ordinary result. Every "no" (a denial, a refusal or a
// failure) has isError: true and a {status, reason} body. Every tool builds its
// result here.
import { InvalidIdError } from "./ids.js";

export type ToolResult = {
  content: Array<{ type: "text"; text: string }>;
  isError?: boolean;
};

export function ok(data: unknown): ToolResult {
  return { content: [{ type: "text", text: JSON.stringify(data, null, 2) }] };
}

export function fail(reason: string, status = "error"): ToolResult {
  return {
    content: [{ type: "text", text: JSON.stringify({ status, reason }) }],
    isError: true,
  };
}

// refusalBody words an upstream answer that was not a success. The reason is the
// platform's own. A server error without a `reason` field may carry exception
// text in `message`, so only a generic sentence stands in for it.
export function refusalBody(
  httpStatus: number,
  body: unknown,
): { status: string; reason: string } {
  const b = (body ?? {}) as Record<string, unknown>;
  const said = [b.reason, ...(httpStatus < 500 ? [b.message, b.error] : [])];
  return {
    status:
      typeof b.status === "string" && b.status !== "ok" ? b.status : "error",
    reason:
      said.find((s): s is string => typeof s === "string" && s !== "") ??
      `the request failed (HTTP ${httpStatus})`,
  };
}

// respond turns a backend response and its body into the tool result. `render`
// runs only on a success, so a refusal is never reshaped into a list, cached or
// given a confirm token.
export function respond(
  r: Response,
  body: unknown,
  render: (body: unknown) => ToolResult = ok,
): ToolResult {
  if (r.ok) return render(body);
  const { status, reason } = refusalBody(r.status, body);
  return fail(reason, status);
}

const NO_ANSWER =
  "the platform could not be reached or gave an unreadable answer";

// failureReason words a thrown error for the client. The error itself can hold
// internal addresses and body snippets, so it goes to the process log only. A
// malformed id is the caller's own mistake and is named.
export function failureReason(tool: string, err: unknown): string {
  if (err instanceof InvalidIdError) return err.message;
  console.error(`mcp-tools: ${tool} failed:`, err);
  return NO_ANSWER;
}
