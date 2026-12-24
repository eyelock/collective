// routes_discover.ts — GET /v1/concierge/discover (search the registry) and
// POST /v1/concierge/probe (capability-probe agents in parallel).
import "./fastify-types.js";
import type { FastifyBaseLogger, FastifyInstance, FastifyReply } from "fastify";
import {
  detectDiscoverGap,
  detectProbeGap,
  type DemandSignal,
} from "./demand.js";
import { uuidSegment } from "./upstream_path.js";

interface DiscoveredAgent {
  agent_id: string;
  name: string;
  description: string | null;
  classification: string;
  owner_partner: string;
  owner_username: string;
  is_template?: boolean;
  hidden_at?: string | null;
}

// Report an unmatched-demand signal to the gateway (Phase 3 #7 — FR24/FR25).
// Best-effort — failures are logged and swallowed so they never break the
// discover/probe response the caller actually asked for.
async function emitDemandSignal(
  gatewayUrl: string,
  token: string,
  signal: DemandSignal,
  log: FastifyBaseLogger,
): Promise<void> {
  try {
    const res = await fetch(`${gatewayUrl}/v1/demand/signals`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${token}`,
      },
      body: JSON.stringify(signal),
    });
    if (!res.ok) {
      log.warn(
        { status: res.status, signal_type: signal.signal_type },
        "demand-signal rejected by gateway",
      );
    }
  } catch (err) {
    log.warn({ err }, "demand-signal emit failed");
  }
}

// Answers for registry calls that failed. A refused caller (401), then an
// account check that could not be made (503), are passed on in the chat route's
// words (CallerRefused in llm_config.ts). Anything else is a 502.
function registryFailure(reply: FastifyReply, statuses: number[]) {
  if (statuses.includes(401)) {
    reply.code(401);
    return { status: "denied", reason: "account not active" };
  }
  if (statuses.includes(503)) {
    reply.code(503);
    return { status: "denied", reason: "account check unavailable" };
  }
  reply.code(502);
  return { status: "error", reason: `registry returned ${statuses[0]}` };
}

interface ProbeRequest {
  query?: string;
  agent_ids?: string[];
}

interface ProbeCandidateResult {
  agent: DiscoveredAgent;
  http_status: number;
  status?: string;
  result?: { can_handle?: boolean; confidence?: number; reason?: string };
  reason?: string;
  agent_name?: string;
}

export function registerDiscoverRoutes(
  fastify: FastifyInstance,
  registryUrl: string,
  gatewayUrl: string,
): void {
  fastify.get<{
    Querystring: { q?: string; owner?: string; record_demand?: string };
  }>("/v1/concierge/discover", async (req, reply) => {
    const q = (req.query.q ?? "").trim();
    // ADR-0127: owner narrows discovery to one Partner's agents by username, so
    // the model can resolve "@quillfox's joke agent" without juggling UUIDs. The
    // registry ANDs it onto the visibility filter — it can only narrow.
    const owner = (req.query.owner ?? "").trim();
    const params = new URLSearchParams();
    if (q) params.set("q", q);
    if (owner) params.set("owner", owner);
    const upstream = await fetch(`${registryUrl}/v1/agents?${params}`, {
      headers: { Authorization: `Bearer ${req.rawToken}` },
    });
    if (!upstream.ok) return registryFailure(reply, [upstream.status]);
    const body = await upstream.json();
    // ADR-0139: registry /v1/agents now returns a bare JSON array.
    const agentList: DiscoveredAgent[] = Array.isArray(body)
      ? (body as DiscoveredAgent[])
      : (((body as Record<string, unknown>).results as DiscoveredAgent[]) ??
        []);

    // ADR-0095: templates are copy sources, not browsable agents (they render
    // in the admin console only), and a partner-hidden copy drops from every
    // discovery surface. Both still resolve by id — this is visibility only.
    const results = agentList.filter((a) => !a.is_template && !a.hidden_at);
    const gap = detectDiscoverGap(
      q,
      results.length,
      req.query.record_demand !== "false",
    );
    if (gap) await emitDemandSignal(gatewayUrl, req.rawToken, gap, req.log);

    return { results, caller: req.partnerId };
  });

  fastify.post<{ Body: ProbeRequest }>(
    "/v1/concierge/probe",
    async (req, reply) => {
      const { query = "", agent_ids } = req.body ?? {};
      const authHeaders = { Authorization: `Bearer ${req.rawToken}` };

      let candidates: DiscoveredAgent[] = [];
      if (agent_ids && agent_ids.length > 0) {
        const failed: number[] = [];
        const fetched = await Promise.all(
          agent_ids.map(async (id) => {
            const segment = uuidSegment(id);
            if (!segment) return null;
            const r = await fetch(`${registryUrl}/v1/agents/${segment}`, {
              headers: authHeaders,
            });
            if (r.ok) return (await r.json()) as DiscoveredAgent;
            // An agent that is not there, or not visible, is no candidate.
            if (r.status !== 404 && r.status !== 403) failed.push(r.status);
            return null;
          }),
        );
        if (failed.length > 0) return registryFailure(reply, failed);
        candidates = fetched.filter((a): a is DiscoveredAgent => a !== null);
      } else {
        const upstream = await fetch(`${registryUrl}/v1/agents`, {
          headers: authHeaders,
        });
        if (!upstream.ok) return registryFailure(reply, [upstream.status]);
        // ADR-0139: registry /v1/agents now returns a bare JSON array.
        const body = await upstream.json();
        candidates = Array.isArray(body)
          ? (body as DiscoveredAgent[])
          : ((body as { results?: DiscoveredAgent[] }).results ?? []);
      }

      const probes: ProbeCandidateResult[] = await Promise.all(
        candidates.map(async (agent) => {
          const gw = await fetch(`${gatewayUrl}/v1/interactions`, {
            method: "POST",
            headers: {
              "Content-Type": "application/json",
              Authorization: `Bearer ${req.rawToken}`,
            },
            body: JSON.stringify({
              agent_id: agent.agent_id,
              engagement_level: "probe",
              payload: { query },
            }),
          });
          const body = (await gw.json()) as Record<string, unknown>;
          return {
            agent,
            http_status: gw.status,
            ...body,
          } as ProbeCandidateResult;
        }),
      );

      probes.sort((a, b) => {
        const ac = a.http_status === 200 ? (a.result?.confidence ?? 0) : -1;
        const bc = b.http_status === 200 ? (b.result?.confidence ?? 0) : -1;
        return bc - ac;
      });

      const gap = detectProbeGap(
        query,
        probes.map((p) => ({ http_status: p.http_status, result: p.result })),
      );
      if (gap) await emitDemandSignal(gatewayUrl, req.rawToken, gap, req.log);

      return { query, caller: req.partnerId, candidates: probes };
    },
  );
}
