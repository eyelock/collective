// routes_escalate_engagement.ts — #569 (ADR-0170 candidate backlog): the
// propose/confirm backing for the escalate_engagement MCP tool. Mirrors
// routes_workspace_defaults.ts's propose/confirm shape, but unlike every
// prior slice in this epic (update_my_profile, set_notification_prefs,
// set_workspace_defaults) this one is NOT self-data-only — it opens a
// review thread or records a consultancy intent with a *different*
// Partner's agent, reusing existing gateway endpoints rather than building
// new ones:
//   - review    → POST /v1/interactions {engagement_level: "review"}
//                 (services/gateway/reviews.go, handleReviewInteraction)
//   - consultancy → POST /v1/consultancies
//                 (services/gateway/reviews.go, handleConsultancyIntent)
//
// Consent-gate design decision (see PR body for the full reasoning): this
// does NOT touch ADR-0168's checkConfirmation gate (services/concierge/src/
// chat.ts) — that gate covers a structurally different call path
// (engagement_level=assistant via the front-door discover→probe→interact
// loop) and conflating the two risks breaking working code for no real
// gain. Instead, the SAME #575 diff-card mechanism every other slice in
// this epic uses is reused unchanged — but the diff this route computes
// always includes an explicit `agent_owner` row, so a cross-Partner
// escalation is never silent about whose agent is being engaged: the
// Partner sees "kai — not you" (or "you") on the confirm card before they
// ever click Confirm. That is the same "never silent, explicit human
// confirm before the write" property ADR-0168 established, achieved with
// the mechanism this epic already has rather than a second gate.
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import { answersRefusal, throwIfRefused } from "./caller_refused.js";
import type { FastifyInstance } from "fastify/types/instance";
import { uuidSegment } from "./upstream_path.js";

export interface EscalateEngagementPatch {
  target_level?: string;
  agent_id?: string;
  topic?: string;
  text?: string;
  use_case?: string;
  expected_value?: string;
  source_kind?: string;
  source_id?: string;
}

const WHITELIST: ReadonlyArray<keyof EscalateEngagementPatch> = [
  "target_level",
  "agent_id",
  "topic",
  "text",
  "use_case",
  "expected_value",
  "source_kind",
  "source_id",
];

const VALID_TARGET_LEVELS = new Set(["review", "consultancy"]);

interface AgentView {
  agent_id: string;
  name: string;
  owner_partner: string;
  owner_username: string;
}

function invalidField(patch: Record<string, unknown>): string | undefined {
  return Object.keys(patch).find(
    (k) => !WHITELIST.includes(k as keyof EscalateEngagementPatch),
  );
}

// validatePatch checks the level-specific required fields. Returns a
// human-readable reason string, or undefined when valid. Deliberately
// lenient about extra/irrelevant fields for the *other* level — the
// diff/dispatch step below only reads what its own level needs.
function validatePatch(patch: EscalateEngagementPatch): string | undefined {
  if (!patch.target_level) {
    return "target_level is required — must be 'review' or 'consultancy'";
  }
  if (!VALID_TARGET_LEVELS.has(patch.target_level)) {
    return `"${patch.target_level}" isn't a valid target_level — must be 'review' or 'consultancy'`;
  }
  if (patch.agent_id && uuidSegment(patch.agent_id) === null) {
    return "invalid agent_id";
  }
  if (patch.target_level === "review") {
    if (!patch.agent_id) return "agent_id is required to open a review";
    if (!patch.topic?.trim()) return "topic is required to open a review";
    if (!patch.text?.trim())
      return "text (the opening message) is required to open a review";
    if (
      (patch.source_kind || patch.source_id) &&
      !(patch.source_kind && patch.source_id)
    ) {
      return "source_kind and source_id must be provided together";
    }
  } else {
    if (!patch.use_case?.trim())
      return "use_case is required to record a consultancy intent";
  }
  return undefined;
}

async function fetchAgent(
  registryUrl: string,
  agentId: string,
  token: string,
): Promise<AgentView | undefined> {
  const segment = uuidSegment(agentId);
  if (segment === null) return undefined;
  const res = await fetch(`${registryUrl}/v1/agents/${segment}`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  throwIfRefused(res.status);
  if (!res.ok) return undefined;
  return (await res.json()) as AgentView;
}

export function registerEscalateEngagementRoutes(
  fastify: FastifyInstance,
  registryUrl: string,
  gatewayUrl: string,
): void {
  // POST /v1/concierge/proposals/escalate-engagement — diffs the requested escalation
  // and, when a target agent is named, resolves + surfaces its owner so the
  // confirm card is never silent about a cross-Partner hand-off. Never
  // writes, never dispatches.
  fastify.post<{ Body: { patch?: Record<string, unknown> } }>(
    "/v1/concierge/proposals/escalate-engagement",
    answersRefusal,
    async (req, reply) => {
      const raw = (req.body?.patch ?? {}) as Record<string, unknown>;
      const bad = invalidField(raw);
      if (bad) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${bad}" isn't a recognized field — allowed: ${WHITELIST.join(", ")}`,
        };
      }
      const patch = raw as EscalateEngagementPatch;
      const reason = validatePatch(patch);
      if (reason) {
        reply.code(400);
        return { status: "error", reason };
      }

      let agent: AgentView | undefined;
      if (patch.agent_id) {
        agent = await fetchAgent(registryUrl, patch.agent_id, req.rawToken);
        if (!agent) {
          reply.code(404);
          return { status: "error", reason: "target agent not found" };
        }
      }
      const isOwn = agent ? agent.owner_partner === req.partnerId : undefined;

      const diff: Record<string, { from: unknown; to: unknown }> = {};
      if (patch.target_level === "review") {
        diff.action = {
          from: "(none)",
          to: `Open a review with ${agent!.name}`,
        };
        diff.agent_owner = {
          from: "(none)",
          to: isOwn ? "you" : `${agent!.owner_username} — not you`,
        };
        diff.topic = { from: "(none)", to: patch.topic };
        diff.message = { from: "(none)", to: patch.text };
        if (patch.source_kind && patch.source_id) {
          diff.continuing_from = {
            from: "(none)",
            to: `${patch.source_kind} ${patch.source_id}`,
          };
        }
      } else {
        diff.action = {
          from: "(none)",
          to: agent
            ? `Record a consultancy intent for ${agent.name}`
            : "Record a consultancy intent (no specific agent)",
        };
        if (agent) {
          diff.agent_owner = {
            from: "(none)",
            to: isOwn ? "you" : `${agent.owner_username} — not you`,
          };
        }
        diff.use_case = { from: "(none)", to: patch.use_case };
        if (patch.expected_value) {
          diff.expected_value = { from: "(none)", to: patch.expected_value };
        }
      }
      return { diff, patch };
    },
  );

  // POST /v1/concierge/proposals/escalate-engagement/confirm — performs the actual dispatch:
  // opens the review thread (POST /v1/interactions, engagement_level=review) or
  // records the consultancy intent (POST /v1/consultancies). Both are
  // existing gateway endpoints (ADR-0170's "reuse over rebuild" house
  // style) — this route is only the whitelist + dispatch boundary, exactly
  // like update_my_profile/set_workspace_defaults reuse their registry
  // endpoints.
  fastify.post<{ Body: { patch?: Record<string, unknown> } }>(
    "/v1/concierge/proposals/escalate-engagement/confirm",
    async (req, reply) => {
      const raw = (req.body?.patch ?? {}) as Record<string, unknown>;
      const bad = invalidField(raw);
      if (bad) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${bad}" isn't a recognized field — allowed: ${WHITELIST.join(", ")}`,
        };
      }
      const patch = raw as EscalateEngagementPatch;
      const reason = validatePatch(patch);
      if (reason) {
        reply.code(400);
        return { status: "error", reason };
      }

      const jsonHeaders = {
        "Content-Type": "application/json",
        Authorization: `Bearer ${req.rawToken}`,
      };

      if (patch.target_level === "review") {
        const res = await fetch(`${gatewayUrl}/v1/interactions`, {
          method: "POST",
          headers: jsonHeaders,
          body: JSON.stringify({
            agent_id: patch.agent_id,
            engagement_level: "review",
            payload: {
              topic: patch.topic,
              text: patch.text,
              ...(patch.source_kind && patch.source_id
                ? { source_kind: patch.source_kind, source_id: patch.source_id }
                : {}),
            },
          }),
        });
        reply.code(res.status);
        return await res.json();
      }

      const res = await fetch(`${gatewayUrl}/v1/consultancies`, {
        method: "POST",
        headers: jsonHeaders,
        body: JSON.stringify({
          agent_id: patch.agent_id,
          use_case: patch.use_case,
          expected_value: patch.expected_value,
        }),
      });
      reply.code(res.status);
      return await res.json();
    },
  );
}
