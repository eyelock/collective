// Translates known LLM provider error shapes into actionable HTTP responses
// so the /v1/concierge/chat catch block avoids swallowing structured upstream errors as
// a generic 502 Bad Gateway (#373).

export interface ClassifiedError {
  code: number;
  reason: string;
}

// classifyLLMError inspects err for a known structured provider error and
// returns the appropriate HTTP status + human-readable reason. Returns null
// for unknown shapes (genuine upstream failure → caller emits 502).
//
// Detection uses duck-typing against the Anthropic SDK's APIError shape
// (.status: number, .message: string). The same shape works for any provider
// that follows that convention.
export function classifyLLMError(err: unknown): ClassifiedError | null {
  if (typeof err !== "object" || err === null) return null;
  const e = err as { status?: unknown; message?: unknown };
  if (typeof e.status !== "number") return null;

  const msg = typeof e.message === "string" ? e.message.toLowerCase() : "";

  // 400 with credit language → 402. Anthropic surfaces this as BadRequestError
  // with a message containing "credit balance is too low" (confirmed production
  // log 2026-06-27, v0.5.23).
  if (
    e.status === 400 &&
    (msg.includes("credit balance") || msg.includes("billing"))
  ) {
    return {
      code: 402,
      reason:
        "This collective's AI credits are exhausted — contact your administrator.",
    };
  }

  // 401 → authentication failure (bad or revoked API key).
  if (e.status === 401) {
    return {
      code: 503,
      reason:
        "The collective's AI provider is misconfigured — contact your administrator.",
    };
  }

  // 429 → rate limit.
  if (e.status === 429) {
    return { code: 429, reason: "Too many requests — try again shortly." };
  }

  // Other 4xx: understood but unclassified — sanitised 400.
  if (e.status >= 400 && e.status < 500) {
    return {
      code: 400,
      reason: "The AI provider rejected this request — try again shortly.",
    };
  }

  // 5xx or network errors: genuine upstream failure, caller emits 502.
  return null;
}
