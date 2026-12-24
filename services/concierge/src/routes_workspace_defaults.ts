// routes_workspace_defaults.ts — #568 (ADR-0170 candidate backlog): the
// propose/confirm backing for the set_workspace_defaults MCP tool. Mirrors
// routes_update_profile.ts's shape exactly — this is the only place in the
// Concierge that calls the registry's workspace GET/PATCH
// (services/registry/workspaces.go) for this feature, so the model never
// talks to the registry directly and RBAC/tenant scoping stay the
// enforcement path (ADR-0031).
//
// A partner's own workspace slug is always their username (ADR-0017/0134 —
// "a partner workspace is slugged by username"), so no extra lookup is
// needed to find "my workspace" from the caller's own JWT-verified username.
//
// timezone and default_engagement_level are the only fields a chat
// conversation can change (the registry PATCH is a partial update, so no
// other workspace field is ever touched by this feature). Neither route
// writes on its own: propose only diffs and reports; confirm is the one call
// that performs the actual PATCH, and the caller (the MCP adapter, see
// adapters/mcp-tools/src/workspace_defaults_tokens.ts) is responsible for
// only invoking confirm after a Partner has explicitly approved the proposed
// diff.
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import { answersRefusal, throwIfRefused } from "./caller_refused.js";
import type { FastifyInstance } from "fastify/types/instance";
import { invalidValue, nameSegment } from "./upstream_path.js";

export interface WorkspaceDefaultsPatch {
  timezone?: string;
  default_engagement_level?: string;
}

const WHITELIST: ReadonlyArray<keyof WorkspaceDefaultsPatch> = [
  "timezone",
  "default_engagement_level",
];

// Mirrors registry's validEngagementLevels (services/registry/workspaces.go)
// — 'consultancy' is deliberately excluded, it is not a valid /v1/interactions
// engagement_level (collective-dev skill).
const VALID_ENGAGEMENT_LEVELS = new Set([
  "assistant",
  "probe",
  "question",
  "review",
]);

interface WorkspaceView {
  workspace_id: string;
  slug: string;
  display_name: string;
  description: string;
  public: boolean;
  timezone?: string;
  default_engagement_level: string;
}

function invalidField(patch: Record<string, unknown>): string | undefined {
  return Object.keys(patch).find(
    (k) => !WHITELIST.includes(k as keyof WorkspaceDefaultsPatch),
  );
}

function invalidEngagementLevel(
  patch: WorkspaceDefaultsPatch,
): string | undefined {
  if (
    patch.default_engagement_level !== undefined &&
    !VALID_ENGAGEMENT_LEVELS.has(patch.default_engagement_level)
  ) {
    return patch.default_engagement_level;
  }
  return undefined;
}

async function fetchWorkspace(
  registryUrl: string,
  username: string,
  token: string,
): Promise<WorkspaceView | undefined> {
  const slug = nameSegment(username);
  if (slug === null) return undefined;
  const res = await fetch(`${registryUrl}/v1/workspaces/${slug}`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  throwIfRefused(res.status);
  if (!res.ok) return undefined;
  return (await res.json()) as WorkspaceView;
}

export function registerWorkspaceDefaultsRoutes(
  fastify: FastifyInstance,
  registryUrl: string,
): void {
  // GET /v1/me/workspace-defaults — the read-side counterpart
  // set_workspace_defaults needs so the model has a deterministic way to
  // answer "what's my workspace timezone/default engagement level" (mirrors
  // ADR-0170's my_profile read tool, closing the same read/write asymmetry
  // for this feature before it ever ships).
  fastify.get(
    "/v1/me/workspace-defaults",
    answersRefusal,
    async (req, reply) => {
      const current = await fetchWorkspace(
        registryUrl,
        req.username,
        req.rawToken,
      );
      if (!current) {
        reply.code(502);
        return { status: "error", reason: "could not load current workspace" };
      }
      return {
        timezone: current.timezone ?? "",
        default_engagement_level: current.default_engagement_level,
      };
    },
  );

  // POST /v1/concierge/proposals/workspace-defaults — diffs a requested patch against
  // the caller's current workspace. Never writes.
  fastify.post<{ Body: { patch?: Record<string, unknown> } }>(
    "/v1/concierge/proposals/workspace-defaults",
    answersRefusal,
    async (req, reply) => {
      const patch = (req.body?.patch ?? {}) as Record<string, unknown>;
      const bad = invalidField(patch);
      if (bad) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${bad}" isn't editable via chat — only timezone and default_engagement_level can be changed here`,
        };
      }
      const typed = patch as WorkspaceDefaultsPatch;
      const badLevel = invalidEngagementLevel(typed);
      if (badLevel !== undefined) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${badLevel}" isn't a valid default_engagement_level — must be one of assistant, probe, question, review`,
        };
      }
      const current = await fetchWorkspace(
        registryUrl,
        req.username,
        req.rawToken,
      );
      if (!current) {
        reply.code(502);
        return { status: "error", reason: "could not load current workspace" };
      }
      const diff: Record<string, { from: unknown; to: unknown }> = {};
      const currentTimezone = current.timezone ?? "";
      if (typed.timezone !== undefined && typed.timezone !== currentTimezone) {
        diff.timezone = { from: currentTimezone, to: typed.timezone };
      }
      if (
        typed.default_engagement_level !== undefined &&
        typed.default_engagement_level !== current.default_engagement_level
      ) {
        diff.default_engagement_level = {
          from: current.default_engagement_level,
          to: typed.default_engagement_level,
        };
      }
      return { diff, patch: typed };
    },
  );

  // POST /v1/concierge/proposals/workspace-defaults/confirm — performs the actual PATCH. The
  // registry PATCH is a partial update, so only the whitelisted patch fields
  // are ever sent — nothing else on the workspace row is touched.
  fastify.post<{ Body: { patch?: Record<string, unknown> } }>(
    "/v1/concierge/proposals/workspace-defaults/confirm",
    async (req, reply) => {
      const patch = (req.body?.patch ?? {}) as Record<string, unknown>;
      const bad = invalidField(patch);
      if (bad) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${bad}" isn't editable via chat — only timezone and default_engagement_level can be changed here`,
        };
      }
      const typed = patch as WorkspaceDefaultsPatch;
      const badLevel = invalidEngagementLevel(typed);
      if (badLevel !== undefined) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${badLevel}" isn't a valid default_engagement_level — must be one of assistant, probe, question, review`,
        };
      }
      const slug = nameSegment(req.username);
      if (slug === null) return invalidValue(reply, "username");
      const res = await fetch(`${registryUrl}/v1/workspaces/${slug}`, {
        method: "PATCH",
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${req.rawToken}`,
        },
        body: JSON.stringify(typed),
      });
      reply.code(res.status);
      return await res.json();
    },
  );
}
