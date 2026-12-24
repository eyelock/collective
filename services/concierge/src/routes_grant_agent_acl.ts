// routes_grant_agent_acl.ts — #571 (ADR-0170 candidate backlog, closing open
// question 5): the propose/confirm backing for the grant_agent_acl MCP tool.
// Mirrors routes_invite_or_assign_role.ts's shape (#570, the closest
// cross-Partner-relevant precedent): a chat-driven propose/confirm pair over
// existing registry endpoints — no new registry endpoint, no new ACL
// semantics, no new subject shape. `validACLSubject`
// (services/registry/agent_acls.go) already defines what a subject may be
// ('open', 'collective', 'partner:<uuid>') and this route reuses that set
// verbatim rather than inventing a chat-only shape.
//
// Authorization, structurally, not just by convention:
//   1. agent_name is resolved ONLY within the caller's own workspace
//      (GET /v1/workspaces/{slug}/agents, slug = caller's own username,
//      ADR-0017/0134) — a Partner literally cannot name an agent they don't
//      manage from this tool; there is no "as another Partner" parameter.
//   2. The actual write goes through the SAME registry endpoints
//      (GET/PUT /v1/agents/{id}/acls, services/registry/agent_acls.go) a
//      Partner would hit directly via the `setup-agents` local CLI flow —
//      handlePutAgentACLs's own requireAgentManage gate (agent:acl_edit on
//      the agent's workspace) is the sole authorization check, never
//      substituted or bypassed here. Even if #1 were somehow circumvented,
//      #2 still rejects a grant on an agent the caller doesn't manage.
//
// Alongside, not replacing `setup-agents` (ADR-0170 open question 5): this
// is the "quick grant while chatting" path — one subject, one level, no
// existing-ACL browsing. `setup-agents`'s local CLI flow
// (.agents/plugins/collective-partner/agents/setup-agents.md) remains the
// power-user path with full context (listing existing agents, previewing a
// whole proposed ACL set, seeing every current rule at once) — this tool
// does not attempt to replicate that, it reuses the SAME preview endpoint
// that flow already calls before applying (POST /v1/agents/{id}/acls/preview,
// handlePreviewACLs) so the two front-ends share one diff mechanism, not two.
//
// Consent-gate design decision (mirrors #569/#570's PR body reasoning): does
// NOT extend ADR-0168's checkConfirmation (services/concierge/src/chat.ts) —
// that gate is wired specifically to the engagement_level=assistant
// front-door discover→probe→interact loop, a structurally different call
// path. Instead, the diff always names the real agent and the real subject
// (a specific partner username, "everyone", or "the collective") explicitly,
// plus how many partners' effective access would actually change (drawn from
// handlePreviewACLs's own per-partner projection) — an "open"/"collective"
// grant can affect many partners at once, and this is where that blast
// radius becomes visible before the write happens, not after.
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import { answersRefusal, throwIfRefused } from "./caller_refused.js";
import type { FastifyInstance } from "fastify/types/instance";
import { invalidValue, nameSegment, uuidSegment } from "./upstream_path.js";

export interface GrantAgentAclPatch {
  agent_name?: string;
  subject_type?: string;
  partner_username?: string;
  level?: string;
  reason?: string;
  agent_id?: string;
  subject?: string;
}

const WHITELIST: ReadonlyArray<keyof GrantAgentAclPatch> = [
  "agent_name",
  "subject_type",
  "partner_username",
  "level",
  "reason",
];

const VALID_SUBJECT_TYPES = new Set(["open", "collective", "partner"]);

// Mirrors the CHECK-constraint values services/registry/agent_acls.go
// validates on PUT — kept in lock-step so this route never accepts a level
// the registry would reject anyway.
const VALID_LEVELS = new Set(["full", "bounded", "denied"]);

interface AgentView {
  agent_id: string;
  name: string;
}

interface AclRow {
  subject: string;
  level: string;
}

interface MemberView {
  partner_id: string;
  username: string;
}

interface AclDiffRow {
  partner_id: string;
  username: string;
  before_level: string;
  after_level: string;
  changed: boolean;
}

function invalidField(patch: Record<string, unknown>): string | undefined {
  return Object.keys(patch).find(
    (k) => !WHITELIST.includes(k as keyof GrantAgentAclPatch),
  );
}

function validatePatch(patch: GrantAgentAclPatch): string | undefined {
  if (!patch.agent_name?.trim()) {
    return "agent_name is required — name one of your own agents";
  }
  if (!patch.subject_type) {
    return "subject_type is required — must be 'open', 'collective', or 'partner'";
  }
  if (!VALID_SUBJECT_TYPES.has(patch.subject_type)) {
    return `"${patch.subject_type}" isn't a valid subject_type — must be 'open', 'collective', or 'partner'`;
  }
  if (patch.subject_type === "partner" && !patch.partner_username?.trim()) {
    return "partner_username is required when subject_type is 'partner'";
  }
  if (!patch.level) {
    return "level is required — must be 'full', 'bounded', or 'denied'";
  }
  if (!VALID_LEVELS.has(patch.level)) {
    return `"${patch.level}" isn't a valid level — must be 'full', 'bounded', or 'denied'`;
  }
  return undefined;
}

function authHeaders(token: string): Record<string, string> {
  return { Authorization: `Bearer ${token}` };
}

function jsonHeaders(token: string): Record<string, string> {
  return { ...authHeaders(token), "Content-Type": "application/json" };
}

async function fetchOwnAgents(
  registryUrl: string,
  slug: string,
  token: string,
): Promise<AgentView[] | undefined> {
  const segment = nameSegment(slug);
  if (segment === null) return undefined;
  const res = await fetch(`${registryUrl}/v1/workspaces/${segment}/agents`, {
    headers: authHeaders(token),
  });
  throwIfRefused(res.status);
  if (!res.ok) return undefined;
  const body = (await res.json()) as { agents: AgentView[] };
  return body.agents;
}

async function fetchMembers(
  conciergeMembersUrl: string,
  token: string,
): Promise<MemberView[] | undefined> {
  const res = await fetch(conciergeMembersUrl, { headers: authHeaders(token) });
  throwIfRefused(res.status);
  if (!res.ok) return undefined;
  // GET /v1/members is a bare array (ADR-0139) — not a {members: [...]} envelope.
  return (await res.json()) as MemberView[];
}

async function fetchCurrentAcls(
  registryUrl: string,
  agentId: string,
  token: string,
): Promise<AclRow[] | undefined> {
  const segment = uuidSegment(agentId);
  if (segment === null) return undefined;
  const res = await fetch(`${registryUrl}/v1/agents/${segment}/acls`, {
    headers: authHeaders(token),
  });
  throwIfRefused(res.status);
  if (!res.ok) return undefined;
  const body = (await res.json()) as { acls: AclRow[] };
  return body.acls;
}

// upsertSubject replaces the row matching `subject` (if any) with the
// requested level, else appends a new row — the same "replace whole set"
// shape PUT /v1/agents/{id}/acls expects (there is no partial-ACL-update
// endpoint).
function upsertSubject(
  current: AclRow[],
  subject: string,
  level: string,
): AclRow[] {
  const out = current.filter((r) => r.subject !== subject);
  out.push({ subject, level });
  return out;
}

function findAgentByName(
  agents: AgentView[],
  name: string,
): { agent?: AgentView; reason?: string } {
  const matches = agents.filter(
    (a) => a.name.toLowerCase() === name.trim().toLowerCase(),
  );
  if (matches.length === 0) {
    return {
      reason: `no agent named "${name}" was found in your own workspace`,
    };
  }
  if (matches.length > 1) {
    return {
      reason: `more than one agent is named "${name}" — use the web UI to disambiguate`,
    };
  }
  return { agent: matches[0] };
}

function describeSubject(patch: GrantAgentAclPatch, subject: string): string {
  if (subject === "open") return "everyone (open)";
  if (subject === "collective") return "the collective";
  return patch.partner_username ?? subject;
}

export function registerGrantAgentAclRoutes(
  fastify: FastifyInstance,
  registryUrl: string,
): void {
  // POST /v1/concierge/proposals/grant-agent-acl — diffs the requested grant against one
  // of the caller's own agents. Never writes.
  fastify.post<{ Body: { patch?: Record<string, unknown> } }>(
    "/v1/concierge/proposals/grant-agent-acl",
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
      const patch = raw as GrantAgentAclPatch;
      const reason = validatePatch(patch);
      if (reason) {
        reply.code(400);
        return { status: "error", reason };
      }

      const slug = req.username; // a Partner's own workspace is always slugged by their username (ADR-0017/0134)
      const agents = await fetchOwnAgents(registryUrl, slug, req.rawToken);
      if (!agents) {
        reply.code(502);
        return { status: "error", reason: "could not load your agents" };
      }
      const { agent, reason: agentReason } = findAgentByName(
        agents,
        patch.agent_name!,
      );
      if (!agent) {
        reply.code(404);
        return { status: "error", reason: agentReason };
      }

      let subject: string;
      if (patch.subject_type === "open") {
        subject = "open";
      } else if (patch.subject_type === "collective") {
        subject = "collective";
      } else {
        const pool = await fetchMembers(
          `${registryUrl}/v1/members`,
          req.rawToken,
        );
        if (!pool) {
          reply.code(502);
          return { status: "error", reason: "could not load members" };
        }
        const member = pool.find(
          (m) =>
            m.username.toLowerCase() ===
            patch.partner_username!.trim().toLowerCase(),
        );
        if (!member) {
          reply.code(404);
          return {
            status: "error",
            reason: `"${patch.partner_username}" isn't a partner visible to you in this collective`,
          };
        }
        subject = `partner:${member.partner_id}`;
      }

      const current = await fetchCurrentAcls(
        registryUrl,
        agent.agent_id,
        req.rawToken,
      );
      if (!current) {
        reply.code(502);
        return {
          status: "error",
          reason: "could not load the agent's current ACLs",
        };
      }
      const proposed = upsertSubject(current, subject, patch.level!);
      const segment = uuidSegment(agent.agent_id);
      if (segment === null) return invalidValue(reply, "agent_id");

      const previewRes = await fetch(
        `${registryUrl}/v1/agents/${segment}/acls/preview`,
        {
          method: "POST",
          headers: jsonHeaders(req.rawToken),
          body: JSON.stringify({ acls: proposed, reason: patch.reason }),
        },
      );
      if (!previewRes.ok) {
        reply.code(previewRes.status);
        return await previewRes.json();
      }
      const previewBody = (await previewRes.json()) as {
        diff: AclDiffRow[];
      };
      const changedCount = previewBody.diff.filter((r) => r.changed).length;

      const existingRow = current.find((r) => r.subject === subject);
      const diff: Record<string, { from: unknown; to: unknown }> = {
        agent: { from: "(none)", to: agent.name },
        subject: { from: "(none)", to: describeSubject(patch, subject) },
        level: {
          from: existingRow?.level ?? "(none)",
          to: patch.level,
        },
        partners_affected: {
          from: "0",
          to: String(changedCount),
        },
      };

      return {
        diff,
        patch: { ...patch, agent_id: agent.agent_id, subject },
      };
    },
  );

  // POST /v1/concierge/proposals/grant-agent-acl/confirm — performs the actual write: replaces
  // the agent's ACL set via PUT /v1/agents/{id}/acls (services/registry/
  // agent_acls.go, handlePutAgentACLs), the SAME endpoint the `setup-agents`
  // local CLI flow calls and the SAME authorization gate
  // (requireAgentManage) — never bypassed or substituted here.
  fastify.post<{
    Body: {
      patch?: Record<string, unknown> & { agent_id?: string; subject?: string };
    };
  }>(
    "/v1/concierge/proposals/grant-agent-acl/confirm",
    answersRefusal,
    async (req, reply) => {
      const raw = (req.body?.patch ?? {}) as Record<string, unknown> & {
        agent_id?: string;
        subject?: string;
      };
      // agent_id/subject are round-tripped from propose (below) — allow them
      // through without treating them as out-of-whitelist chat-supplied fields.
      const { agent_id, subject: roundTrippedSubject, ...rest } = raw;
      const bad = invalidField(rest);
      if (bad) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${bad}" isn't a recognized field — allowed: ${WHITELIST.join(", ")}`,
        };
      }
      const patch = rest as GrantAgentAclPatch;
      const reason = validatePatch(patch);
      if (reason) {
        reply.code(400);
        return { status: "error", reason };
      }

      const slug = req.username;
      let agentId = agent_id;
      if (!agentId) {
        // Defensive re-resolve — a direct confirm call (bypassing propose, e.g.
        // a stale/hand-crafted request) still needs an agent_id looked up by
        // name, same as propose does.
        const agents = await fetchOwnAgents(registryUrl, slug, req.rawToken);
        const { agent, reason: agentReason } = findAgentByName(
          agents ?? [],
          patch.agent_name!,
        );
        if (!agent) {
          reply.code(404);
          return { status: "error", reason: agentReason };
        }
        agentId = agent.agent_id;
      }
      const segment = uuidSegment(agentId);
      if (segment === null) return invalidValue(reply, "agent_id");

      let subject = roundTrippedSubject;
      if (!subject) {
        if (patch.subject_type === "open") {
          subject = "open";
        } else if (patch.subject_type === "collective") {
          subject = "collective";
        } else {
          const members = await fetchMembers(
            `${registryUrl}/v1/members`,
            req.rawToken,
          );
          const member = (members ?? []).find(
            (m) =>
              m.username.toLowerCase() ===
              patch.partner_username!.trim().toLowerCase(),
          );
          if (!member) {
            reply.code(404);
            return {
              status: "error",
              reason: `"${patch.partner_username}" isn't a partner visible to you in this collective`,
            };
          }
          subject = `partner:${member.partner_id}`;
        }
      }

      // Re-fetch current ACLs fresh (not whatever propose saw) so a change
      // made between propose and confirm isn't silently clobbered.
      const current = await fetchCurrentAcls(
        registryUrl,
        agentId,
        req.rawToken,
      );
      if (!current) {
        reply.code(502);
        return {
          status: "error",
          reason: "could not load the agent's current ACLs",
        };
      }
      const proposed = upsertSubject(current, subject, patch.level!);

      const res = await fetch(`${registryUrl}/v1/agents/${segment}/acls`, {
        method: "PUT",
        headers: jsonHeaders(req.rawToken),
        body: JSON.stringify({ acls: proposed, reason: patch.reason }),
      });
      reply.code(res.status);
      return await res.json();
    },
  );
}
