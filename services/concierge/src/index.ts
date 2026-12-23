// Concierge service.
//
// Responsibilities:
//   - GET /v1/concierge/discover?q=…       → search registry for matching agents
//   - POST /v1/concierge/probe             → capability-probe agents in parallel
//   - POST /v1/concierge/broker            → broker a call to the gateway on the caller's behalf
//   - GET /v1/members            → proxy registry /v1/members for the chat tool layer
//   - POST /v1/concierge/chat              → orchestrated front door: discover→probe→broker with Claude (ADR-0061)
//   - GET /v1/inbox, /v1/questions, etc.  → proxied question/notification surfaces (routes_inbox.ts)
//   - GET /v1/forums, etc.       → proxied forum/discussion surfaces (routes_forums.ts)
//
// Authentication: validates Authorization: Bearer <jwt> against Keycloak's
// JWKS, extracts partner_id from the custom claim, and forwards the same
// Bearer token upstream (gateway + registry also validate independently).
//
// The concierge owns no database connection (ADR-0034). Every write goes
// through the gateway; every read goes through the registry.

import Fastify, { type FastifyBaseLogger } from "fastify";
import {
  createRemoteJWKSet,
  decodeJwt,
  jwtVerify,
  type JWTPayload,
} from "jose";
import { CallerRefused, resolveLLMConfig } from "./llm_config.js";
import {
  runChatLoop,
  defaultMcpClientFactory,
  defaultConfirmationChecker,
  ASK_KEYS,
  type ChatTurn,
  type ChatImage,
} from "./chat.js";
import { makeProvider } from "./provider.js";
import { classifyPrimarySkill, type SkillSummary } from "./classify_skill.js";
import {
  detectDiscoverGap,
  detectProbeGap,
  type DemandSignal,
} from "./demand.js";
import { registerInboxRoutes } from "./routes_inbox.js";
import { registerForumRoutes } from "./routes_forums.js";
import { registerMyContextRoutes } from "./routes_my_context.js";
import { registerUpdateProfileRoutes } from "./routes_update_profile.js";
import { registerWorkspaceDefaultsRoutes } from "./routes_workspace_defaults.js";
import { registerEscalateEngagementRoutes } from "./routes_escalate_engagement.js";
import { registerUsageRoutes } from "./routes_usage.js";
import { registerNotificationPrefsRoutes } from "./routes_notification_prefs.js";
import { registerInviteOrAssignRoleRoutes } from "./routes_invite_or_assign_role.js";
import { registerGrantAgentAclRoutes } from "./routes_grant_agent_acl.js";
import { registerToolConfirmRoutes } from "./routes_tool_confirm.js";
import { classifyLLMError } from "./errors.js";
import { agentIdSegment } from "./upstream_path.js";

const REGISTRY_URL = process.env.REGISTRY_URL ?? "http://localhost:7101";
const GATEWAY_URL = process.env.GATEWAY_URL ?? "http://localhost:7100";
const COLLECTIVE_MCP_URL =
  process.env.COLLECTIVE_MCP_URL ?? "http://localhost:7201";
const ANTHROPIC_API_KEY = process.env.ANTHROPIC_API_KEY ?? "";
const OPENAI_API_KEY = process.env.OPENAI_API_KEY ?? "";
const ANTHROPIC_API_BASE = process.env.ANTHROPIC_API_BASE ?? "";
const OPENAI_API_BASE = process.env.OPENAI_API_BASE ?? "";
// The model when the gateway's /v1/llm/config can't be reached (ADR-0119): the
// collective/platform default is authoritative, this is only the offline floor.
const CONCIERGE_FALLBACK_MODEL =
  process.env.CONCIERGE_FALLBACK_MODEL ?? "claude-sonnet-4-6";
const OIDC_AUDIENCE = process.env.OIDC_AUDIENCE ?? "collective-platform";
const PORT = Number(process.env.CONCIERGE_PORT ?? 7200);
// Issue #507 — the concierge journey eval harness drives the real /v1/chat
// HTTP surface from OUTSIDE this process and needs the tool-use transcript
// (chat.ts's ToolTraceEntry[]) to assert discover/probe/broker actually
// occurred and to deterministically check the safeguards envelope on each
// interact result. Opt-in and default OFF: every other caller (the web UI)
// sees the unchanged response shape.
const CONCIERGE_EVAL_TRANSCRIPT = process.env.CONCIERGE_EVAL_TRANSCRIPT === "1";

// ADR-0104: build a per-issuer JWKS map from OIDC_ISSUER_URLS (comma-
// separated) or fall back to the single OIDC_ISSUER_URL.
function parseIssuerURLs(): string[] {
  const multi = process.env.OIDC_ISSUER_URLS;
  if (multi)
    return multi
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
  return [process.env.OIDC_ISSUER_URL ?? "http://localhost:8080/realms/c0"];
}
const JWKS_BY_ISSUER = new Map(
  parseIssuerURLs().map((iss) => [
    iss,
    createRemoteJWKSet(new URL(`${iss}/protocol/openid-connect/certs`)),
  ]),
);

interface CollectiveClaims extends JWTPayload {
  partner_id?: string;
  partner_role?: string;
  collective_id?: string;
  preferred_username?: string;
}

const fastify = Fastify({ logger: { level: "info" } });

fastify.decorateRequest("partnerId", "");
fastify.decorateRequest("collectiveSlug", "");
fastify.decorateRequest("rawToken", "");
fastify.decorateRequest("username", "");

// Auth preHandler — enforces JWT on every /v1/* request.
fastify.addHook("preHandler", async (req, reply) => {
  if (!req.url.startsWith("/v1/")) return;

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
    const jwks = JWKS_BY_ISSUER.get(iss);
    if (!jwks) {
      reply.code(401).send({ status: "denied", reason: "untrusted issuer" });
      return reply;
    }
    const { payload } = await jwtVerify(token, jwks, {
      issuer: iss,
      audience: OIDC_AUDIENCE,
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
    reply.code(401).send({ status: "denied", reason: `invalid token: ${msg}` });
    return reply;
  }
});

fastify.get("/health", async (_req, reply) => {
  try {
    const res = await fetch(`${REGISTRY_URL}/health`);
    if (!res.ok) {
      reply.code(503);
      return { service: "concierge", status: "registry_unreachable" };
    }
  } catch (err) {
    reply.code(503);
    return { service: "concierge", status: "registry_unreachable" };
  }
  return { service: "concierge", status: "ok" };
});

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
  token: string,
  signal: DemandSignal,
  log: typeof fastify.log,
): Promise<void> {
  try {
    const res = await fetch(`${GATEWAY_URL}/v1/demand/signals`, {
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

fastify.get<{ Querystring: { q?: string; owner?: string } }>(
  "/v1/concierge/discover",
  async (req, reply) => {
    const q = (req.query.q ?? "").trim();
    // ADR-0127: owner narrows discovery to one Partner's agents by username, so
    // the model can resolve "@quillfox's joke agent" without juggling UUIDs. The
    // registry ANDs it onto the visibility filter — it can only narrow.
    const owner = (req.query.owner ?? "").trim();
    const params = new URLSearchParams();
    if (q) params.set("q", q);
    if (owner) params.set("owner", owner);
    const upstream = await fetch(`${REGISTRY_URL}/v1/agents?${params}`, {
      headers: { Authorization: `Bearer ${req.rawToken}` },
    });
    if (!upstream.ok) {
      reply.code(502);
      return {
        status: "error",
        reason: `registry returned ${upstream.status}`,
      };
    }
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
    const gap = detectDiscoverGap(q, results.length);
    if (gap) await emitDemandSignal(req.rawToken, gap, req.log);

    return { results, caller: req.partnerId };
  },
);

// Collective-wide unmatched-demand report (FR24). ?since=YYYY-MM-DD and ?limit=N pass through.
fastify.get<{ Querystring: { since?: string; limit?: string } }>(
  "/v1/gaps",
  async (req, reply) => {
    const params = new URLSearchParams();
    if (req.query.since) params.set("since", req.query.since);
    if (req.query.limit) params.set("limit", req.query.limit);
    const qs = params.toString();
    const upstream = await fetch(
      `${GATEWAY_URL}/v1/demand/report${qs ? `?${qs}` : ""}`,
      { headers: { Authorization: `Bearer ${req.rawToken}` } },
    );
    reply.code(upstream.status);
    return await upstream.json();
  },
);

// Per-Partner opt-in suggestions from recurring unmatched demand (FR25).
fastify.get<{ Querystring: { min?: string; limit?: string } }>(
  "/v1/suggestions",
  async (req, reply) => {
    const params = new URLSearchParams();
    if (req.query.min) params.set("min", req.query.min);
    if (req.query.limit) params.set("limit", req.query.limit);
    const qs = params.toString();
    const upstream = await fetch(
      `${GATEWAY_URL}/v1/suggestions${qs ? `?${qs}` : ""}`,
      { headers: { Authorization: `Bearer ${req.rawToken}` } },
    );
    reply.code(upstream.status);
    return await upstream.json();
  },
);

interface BrokerRequest {
  agent_id: string;
  engagement_level?: "probe" | "assistant" | "question" | "consultancy";
  payload?: unknown;
}

// extractUserText pulls the Partner's own request text out of an interact
// payload for the classifier prompt — reuses the same recognised-key list
// stampConversation checks for the persisted "question" field, so both
// mechanisms agree on what counts as "the user's ask".
function extractUserText(payload: unknown): string {
  if (!payload || typeof payload !== "object") return "";
  const rec = payload as Record<string, unknown>;
  for (const key of ASK_KEYS) {
    const v = rec[key];
    if (typeof v === "string" && v.trim() !== "") return v;
  }
  return "";
}

// resolvePrimarySkillHint classifies a brokered assistant dispatch against
// the target agent's enabled skills (ADR-0159 slice 2, #504) — the gateway
// RE-VERIFIES whatever comes back, so any failure here degrades silently to
// "no hint" (slice 1's conservative rule), never blocking the dispatch.
async function resolvePrimarySkillHint(
  agentId: string,
  payload: unknown,
  token: string,
  log: FastifyBaseLogger,
): Promise<string | undefined> {
  const segment = agentIdSegment(agentId);
  if (!segment) return undefined;
  try {
    const res = await fetch(`${GATEWAY_URL}/v1/agents/${segment}/skills`, {
      headers: { Authorization: `Bearer ${token}` },
    });
    if (!res.ok) return undefined;
    const skills = (await res.json()) as SkillSummary[];
    if (skills.length === 0) return undefined;
    if (skills.length === 1) return skills[0].id; // free, deterministic — no LLM call

    const userText = extractUserText(payload);
    if (!userText) return undefined;

    const { vendor, model } = await resolveLLMConfig(
      GATEWAY_URL,
      CONCIERGE_FALLBACK_MODEL,
      token,
      log,
    );
    const provider = makeProvider(vendor, {
      anthropic: ANTHROPIC_API_KEY,
      openai: OPENAI_API_KEY,
      anthropicBaseURL: ANTHROPIC_API_BASE || undefined,
      openaiBaseURL: OPENAI_API_BASE || undefined,
    });
    if (!provider) return undefined;

    const result = await classifyPrimarySkill(
      userText,
      skills,
      provider,
      model,
    );
    if (result?.usage) {
      // Best-effort cost metering (ADR-0117), same rail chat.ts's orchestration
      // loop uses — never block the dispatch on it.
      fetch(`${GATEWAY_URL}/v1/llm/usage`, {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${token}`,
        },
        body: JSON.stringify({
          vendor: provider.vendor,
          model: result.model,
          input_tokens: result.usage.input,
          cache_write_tokens: result.usage.cacheWrite,
          cache_read_tokens: result.usage.cacheRead,
          output_tokens: result.usage.output,
        }),
      }).catch((err) =>
        log.warn({ err }, "primary-skill classifier usage report failed"),
      );
    }
    return result?.skillId;
  } catch (err) {
    log.warn(
      { err },
      "primary-skill classification failed; falling back to conservative routing",
    );
    return undefined;
  }
}

fastify.post<{ Body: BrokerRequest }>(
  "/v1/concierge/broker",
  async (req, reply) => {
    const { agent_id, engagement_level = "assistant", payload = {} } = req.body;
    if (!agent_id) {
      reply.code(400);
      return { status: "denied", reason: "missing agent_id" };
    }

    // Classification only applies to a real dispatch (assistant) — probe/
    // question/consultancy never reach the skill-routing tier.
    const primarySkillId =
      engagement_level === "assistant"
        ? await resolvePrimarySkillHint(
            agent_id,
            payload,
            req.rawToken,
            req.log,
          )
        : undefined;

    const gatewayRes = await fetch(`${GATEWAY_URL}/v1/interactions`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${req.rawToken}`,
      },
      body: JSON.stringify({
        agent_id,
        engagement_level,
        payload,
        ...(primarySkillId ? { primary_skill_id: primarySkillId } : {}),
      }),
    });
    const body = await gatewayRes.json();
    reply.code(gatewayRes.status);
    return body;
  },
);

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

fastify.post<{ Body: ProbeRequest }>(
  "/v1/concierge/probe",
  async (req, reply) => {
    const { query = "", agent_ids } = req.body ?? {};
    const authHeaders = { Authorization: `Bearer ${req.rawToken}` };

    let candidates: DiscoveredAgent[] = [];
    if (agent_ids && agent_ids.length > 0) {
      const fetched = await Promise.all(
        agent_ids.map(async (id) => {
          const segment = agentIdSegment(id);
          if (!segment) return null;
          const r = await fetch(`${REGISTRY_URL}/v1/agents/${segment}`, {
            headers: authHeaders,
          });
          return r.ok ? ((await r.json()) as DiscoveredAgent) : null;
        }),
      );
      candidates = fetched.filter((a): a is DiscoveredAgent => a !== null);
    } else {
      const upstream = await fetch(`${REGISTRY_URL}/v1/agents`, {
        headers: authHeaders,
      });
      if (!upstream.ok) {
        reply.code(502);
        return {
          status: "error",
          reason: `registry returned ${upstream.status}`,
        };
      }
      // ADR-0139: registry /v1/agents now returns a bare JSON array.
      const body = await upstream.json();
      candidates = Array.isArray(body)
        ? (body as DiscoveredAgent[])
        : ((body as { results?: DiscoveredAgent[] }).results ?? []);
    }

    const probes: ProbeCandidateResult[] = await Promise.all(
      candidates.map(async (agent) => {
        const gw = await fetch(`${GATEWAY_URL}/v1/interactions`, {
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
    if (gap) await emitDemandSignal(req.rawToken, gap, req.log);

    return { query, caller: req.partnerId, candidates: probes };
  },
);

// Member listing proxy — lets the /v1/concierge/chat tool layer read collective peers.
// Forwards the query string as-is (e.g. ?skill=... from the list_members
// tool's expertise search, #572) — without this the registry's skill filter
// is unreachable from a live conversation even though it works correctly
// when called directly.
fastify.get("/v1/members", async (req, reply) => {
  const qs = req.raw.url?.split("?")[1];
  const upstream = await fetch(
    `${REGISTRY_URL}/v1/members${qs ? `?${qs}` : ""}`,
    { headers: { Authorization: `Bearer ${req.rawToken}` } },
  );
  reply.code(upstream.status);
  return await upstream.json();
});

fastify.get<{ Params: { id: string } }>(
  "/v1/agents/:id",
  async (req, reply) => {
    const segment = agentIdSegment(req.params.id);
    if (!segment) {
      reply.code(400);
      return { status: "error", reason: "invalid agent_id" };
    }
    const upstream = await fetch(`${REGISTRY_URL}/v1/agents/${segment}`, {
      headers: { Authorization: `Bearer ${req.rawToken}` },
    });
    reply.code(upstream.status);
    return await upstream.json();
  },
);

// Orchestrated front door (ADR-0061) — discover → probe → broker via the model.
interface ChatRequest {
  messages: ChatTurn[];
  image?: ChatImage;
  // ADR-0078: the web chat panel passes the session-held conversation grouping
  // key so the concierge stamps it into any ask its tool layer brokers during
  // this chat session. Absent for non-grouped callers.
  conversation_id?: string;
}

// fetchIdentityPrimer (ADR-0167) resolves the Partner's effective Concierge
// identity primer — their custom system prompt if set, else their bio.
// Fails open: any error/non-200 returns undefined so the chat loop falls
// back to today's behaviour (no primer) rather than blocking the reply.
async function fetchIdentityPrimer(
  token: string,
  log: FastifyBaseLogger,
): Promise<string | undefined> {
  try {
    const res = await fetch(`${REGISTRY_URL}/v1/me/concierge-settings`, {
      headers: { Authorization: `Bearer ${token}` },
    });
    if (!res.ok) return undefined;
    const body = (await res.json()) as { effective_primer?: string };
    return body.effective_primer || undefined;
  } catch (err) {
    log.warn({ err }, "concierge-settings lookup failed — no identity primer");
    return undefined;
  }
}

fastify.post<{ Body: ChatRequest }>(
  "/v1/concierge/chat",
  async (req, reply) => {
    const { messages, image, conversation_id: conversationId } = req.body ?? {};
    if (!Array.isArray(messages) || messages.length === 0) {
      reply.code(400);
      return { status: "error", reason: "messages array required" };
    }

    // Resolve which (vendor, model) to run for this collective (ADR-0119): the
    // collective default → platform default, via the gateway. The key is this
    // service's per-vendor PLATFORM key — concierge spend is collective-borne.
    let llmConfig;
    try {
      llmConfig = await resolveLLMConfig(
        GATEWAY_URL,
        CONCIERGE_FALLBACK_MODEL,
        req.rawToken,
        req.log,
      );
    } catch (err) {
      if (!(err instanceof CallerRefused)) throw err;
      reply.code(err.status);
      return { status: "denied", reason: err.message };
    }
    const { vendor, model } = llmConfig;
    const provider = makeProvider(vendor, {
      anthropic: ANTHROPIC_API_KEY,
      openai: OPENAI_API_KEY,
      anthropicBaseURL: ANTHROPIC_API_BASE || undefined,
      openaiBaseURL: OPENAI_API_BASE || undefined,
    });
    if (!provider) {
      // Fail honest: no platform key for the resolved vendor (ADR-0119 §6) — we
      // can still point the Partner at Discover, but not converse.
      return {
        result: {
          reply: `I'm running without an API key for ${vendor} — I can see the collective's published agents and members, but I can't have a conversation right now. Check the Discover page for what's available.`,
        },
      };
    }

    const mcpFactory = defaultMcpClientFactory(COLLECTIVE_MCP_URL);
    const checkConfirmation = defaultConfirmationChecker(GATEWAY_URL);
    const identityPrimer = await fetchIdentityPrimer(req.rawToken, req.log);

    try {
      const outcome = await runChatLoop(
        messages,
        req.rawToken,
        mcpFactory,
        provider,
        model,
        req.log,
        image,
        conversationId,
        (usage) => {
          // Best-effort cost metering (ADR-0117) — never block the reply on it.
          fetch(`${GATEWAY_URL}/v1/llm/usage`, {
            method: "POST",
            headers: {
              "Content-Type": "application/json",
              Authorization: `Bearer ${req.rawToken}`,
            },
            body: JSON.stringify(usage),
          }).catch((err) => req.log.warn({ err }, "llm.usage report failed"));
        },
        checkConfirmation,
        identityPrimer,
        req.username,
      );
      // ADR-0168: a hand-off to a discovered agent the Partner doesn't own
      // pauses here instead of returning a reply — the web layer renders a
      // confirm/decline card and only a Confirm dispatches the real call.
      if ("confirmation" in outcome) {
        return {
          result: {
            confirmation: {
              confirmation_id: outcome.confirmation.confirmationId,
              agent_name: outcome.confirmation.agentName,
              agent_owner_username: outcome.confirmation.agentOwnerUsername,
              teaser: outcome.confirmation.teaser,
            },
            ...(CONCIERGE_EVAL_TRANSCRIPT
              ? { tool_trace: outcome.toolTrace }
              : {}),
          },
        };
      }
      // #575: a confirm-gated propose tool (update_my_profile today) completed
      // and returned a diff — pause here instead of returning a reply so the
      // web layer renders a structured diff card with Confirm/Discard actions.
      if ("diffCard" in outcome) {
        return {
          result: {
            diff_card: {
              tool: outcome.diffCard.tool,
              title: outcome.diffCard.title,
              fields: outcome.diffCard.fields,
              confirm_token: outcome.diffCard.confirmToken,
            },
          },
        };
      }
      return {
        result: {
          reply: outcome.text,
          agent_name: outcome.agentName,
          owner_username: outcome.agentOwnerUsername,
          ...(CONCIERGE_EVAL_TRANSCRIPT
            ? { tool_trace: outcome.toolTrace }
            : {}),
        },
      };
    } catch (err) {
      req.log.error({ err }, "chat loop failed");
      const classified = classifyLLMError(err);
      if (classified) {
        reply.code(classified.code);
        return { status: "error", reason: classified.reason };
      }
      reply.code(502);
      return {
        status: "error",
        reason: "orchestration failed — try again in a moment",
      };
    }
  },
);

// Register route groups extracted to separate files.
registerInboxRoutes(fastify, GATEWAY_URL);
registerForumRoutes(fastify, GATEWAY_URL);
registerMyContextRoutes(fastify, REGISTRY_URL, GATEWAY_URL);
registerUpdateProfileRoutes(fastify, REGISTRY_URL);
registerWorkspaceDefaultsRoutes(fastify, REGISTRY_URL);
registerEscalateEngagementRoutes(fastify, REGISTRY_URL, GATEWAY_URL);
registerUsageRoutes(fastify, GATEWAY_URL);
registerNotificationPrefsRoutes(fastify, REGISTRY_URL);
registerInviteOrAssignRoleRoutes(fastify, REGISTRY_URL);
registerGrantAgentAclRoutes(fastify, REGISTRY_URL);
registerToolConfirmRoutes(fastify, defaultMcpClientFactory(COLLECTIVE_MCP_URL));

const start = async () => {
  try {
    await fastify.listen({ port: PORT, host: "0.0.0.0" });
    fastify.log.info(
      `concierge ready  port=${PORT}  gateway=${GATEWAY_URL}  registry=${REGISTRY_URL}  mcp=${COLLECTIVE_MCP_URL}  issuers=${[...JWKS_BY_ISSUER.keys()].join(",")}`,
    );
  } catch (err) {
    fastify.log.error(err);
    process.exit(1);
  }
};

start();
