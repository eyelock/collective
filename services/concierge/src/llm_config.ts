import type { FastifyBaseLogger } from "fastify";

// CallerRefused is the gateway refusing the caller (401), or being unable to
// say whether they are still an active member (503). Neither may fall back to
// a model call.
export class CallerRefused extends Error {
  constructor(
    readonly status: 401 | 503,
    reason: string,
  ) {
    super(reason);
  }
}

// resolveLLMConfig asks the gateway which (vendor, model) to run for the
// caller's collective (ADR-0119), falling back to the offline floor if the
// gateway can't be reached — a config blip never takes the front door down.
export async function resolveLLMConfig(
  gatewayURL: string,
  fallbackModel: string,
  token: string,
  log: Pick<FastifyBaseLogger, "warn">,
): Promise<{ vendor: string; model: string }> {
  const fallback = { vendor: "anthropic", model: fallbackModel };
  let res: Response;
  try {
    res = await fetch(`${gatewayURL}/v1/llm/config`, {
      headers: { Authorization: `Bearer ${token}` },
    });
  } catch (err) {
    log.warn({ err }, "llm-config resolve failed; using fallback");
    return fallback;
  }
  if (res.status === 401) throw new CallerRefused(401, "account not active");
  if (res.status === 503) {
    throw new CallerRefused(503, "account check unavailable");
  }
  if (!res.ok) {
    log.warn({ status: res.status }, "llm-config non-ok; using fallback");
    return fallback;
  }
  try {
    const cfg = (await res.json()) as { vendor?: string; model?: string };
    if (cfg.vendor && cfg.model) {
      return { vendor: cfg.vendor, model: cfg.model };
    }
  } catch (err) {
    log.warn({ err }, "llm-config resolve failed; using fallback");
  }
  return fallback;
}
