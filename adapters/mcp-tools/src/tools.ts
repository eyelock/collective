// Canonical MCP tool catalogue for the Collective platform (ADR-0063).
//
// registerTools is the single source of truth for every tool the platform
// exposes over MCP. Both transport binaries (HTTP and stdio) call this
// function — tool logic lives here and nowhere else.
//
// All tools route through the concierge service so RBAC, tenant scoping,
// and demand-signal emission are enforced in one place (ADR-0031). The
// sole exception is `usage`, which reads from the meter service directly
// because the concierge does not proxy metering data.
//
// Tool names are kept short and canonical to match the TermQ-era tool
// catalogue that external clients already know.
//
// Brokerage task tools (interact, ask) live in tools_brokerage.ts.

import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { z } from "zod";
import { registerBrokerageTools } from "./tools_brokerage.js";
import { readJson } from "./http.js";
import { pathId } from "./ids.js";
import type { MyContextCache } from "./context_cache.js";
import {
  ProfileEditTokenStore,
  type ProfilePatch,
} from "./profile_edit_tokens.js";
import {
  NotificationPrefsTokenStore,
  type NotificationPrefsPatch,
} from "./notification_prefs_tokens.js";
import {
  GrantAgentAclTokenStore,
  type GrantAgentAclPatch,
} from "./grant_agent_acl_tokens.js";
import {
  WorkspaceDefaultsTokenStore,
  type WorkspaceDefaultsPatch,
} from "./workspace_defaults_tokens.js";
import {
  EscalateEngagementTokenStore,
  type EscalateEngagementPatch,
} from "./escalate_engagement_tokens.js";
import {
  InviteOrAssignRoleTokenStore,
  type InviteOrAssignRolePatch,
} from "./invite_or_assign_role_tokens.js";

type ToolResult = {
  content: Array<{ type: "text"; text: string }>;
  isError?: boolean;
};

// extra is the third argument passed to tool handlers by the MCP SDK.
type ToolExtra = {
  signal?: AbortSignal;
  meta?: { progressToken?: string | number };
};

// Paged is the loose shape of a concierge/meter list response — the cursor
// machinery only reads has_more and the (endpoint-specific) result array length.
type Paged = {
  has_more?: boolean;
  results?: unknown[];
  members?: unknown[];
  notifications?: unknown[];
};

function ok(data: unknown): ToolResult {
  return { content: [{ type: "text", text: JSON.stringify(data, null, 2) }] };
}

function fail(message: string): ToolResult {
  return {
    content: [{ type: "text", text: JSON.stringify({ error: message }) }],
    isError: true,
  };
}

// cursorToOffset decodes an opaque MCP cursor (base64-encoded integer offset)
// back to a numeric offset for the upstream ?offset= param.
function cursorToOffset(cursor: string): number {
  try {
    const n = parseInt(Buffer.from(cursor, "base64").toString("utf8"), 10);
    return isNaN(n) || n < 0 ? 0 : n;
  } catch {
    return 0;
  }
}

// offsetToCursor encodes a numeric offset as an opaque MCP cursor string.
function offsetToCursor(offset: number): string {
  return Buffer.from(String(offset), "utf8").toString("base64");
}

// linkHasNext reports whether a list response advertises another page via an
// RFC 8288 `Link: …; rel="next"` header — our internal wire signal (ADR-0139).
function linkHasNext(r: Response): boolean {
  const link = r.headers?.get("Link") ?? r.headers?.get("link") ?? "";
  return /;\s*rel\s*=\s*"?next"?/i.test(link);
}

// listRows pulls the result array from either a bare-array body (ADR-0139) or a
// legacy {results|members|notifications: […]} wrapper still mid-migration.
function listRows(body: unknown): unknown[] {
  if (Array.isArray(body)) return body;
  const b = (body ?? {}) as Paged;
  return b.results ?? b.members ?? b.notifications ?? [];
}

// pagedResult re-expresses an upstream list page as an MCP tool result: the rows
// under `key`, plus an opaque `nextCursor` when more pages exist. "More" is read
// from the Link header (ADR-0139), falling back to the legacy has_more flag for
// endpoints not yet migrated. The cursor still wraps an offset, so the adapter
// stays the offset↔opaque-cursor translation boundary the MCP spec requires
// (clients MUST treat cursors as opaque) regardless of how the API paginates.
function pagedResult(
  key: string,
  r: Response,
  body: unknown,
  offset: number,
): ToolResult {
  const more = linkHasNext(r) || (body as Paged)?.has_more === true;
  const rows = listRows(body);
  const nextCursor = more ? offsetToCursor(offset + rows.length) : undefined;
  // Preserve any sibling fields a wrapped body carried (e.g. discover's query
  // echo); normalise a bare array to {key: rows}. has_more is internal — drop
  // it, since a missing nextCursor is the MCP "end of results" signal.
  const base: Record<string, unknown> = Array.isArray(body)
    ? {}
    : { ...((body ?? {}) as Record<string, unknown>) };
  delete base.has_more;
  base[key] = rows;
  return ok({ ...base, ...(nextCursor ? { nextCursor } : {}) });
}

// registerTools wires every Collective tool onto the McpServer instance.
// token is the partner's Bearer JWT, closed over by each handler so all
// calls are RBAC-scoped to the issuing partner (ADR-0031).
// contextCacheOpts is optional and only meaningfully supplied by the
// long-running collective-mcp process (ADR-0167 §3) — a short-lived host
// like mcp-stdio omits it, and my_context simply fetches fresh every call.
export interface ContextCacheOpts {
  partnerId: string;
  cache: MyContextCache;
}

// ProfileEditOpts is the update_my_profile counterpart to ContextCacheOpts —
// same optionality rule: only the long-running collective-mcp process
// supplies one (ADR-0170 §3, so a token survives across the separate MCP
// sessions collective-mcp may serve a Partner's chat requests through).
// mcp-stdio omits it and gets a throwaway store scoped to its own process
// instead — fine, since one mcp-stdio process already serves a whole
// conversation's worth of tool calls.
export interface ProfileEditOpts {
  partnerId: string;
  store: ProfileEditTokenStore;
}

const PROFILE_PATCH_FIELDS: ReadonlyArray<keyof ProfilePatch> = [
  "bio",
  "skills",
];

// WorkspaceDefaultsOpts is the set_workspace_defaults counterpart to
// ProfileEditOpts — same optionality rule: only the long-running
// collective-mcp process supplies one (#568, following ADR-0170 §3's
// pattern), so a token survives across the separate MCP sessions
// collective-mcp may serve a Partner's chat requests through. mcp-stdio
// omits it and gets a throwaway store scoped to its own process instead —
// fine, since one mcp-stdio process already serves a whole conversation's
// worth of tool calls.
export interface WorkspaceDefaultsOpts {
  partnerId: string;
  store: WorkspaceDefaultsTokenStore;
}

const WORKSPACE_DEFAULTS_PATCH_FIELDS: ReadonlyArray<
  keyof WorkspaceDefaultsPatch
> = ["timezone", "default_engagement_level"];

// EscalateEngagementOpts is the escalate_engagement counterpart to
// WorkspaceDefaultsOpts — same optionality rule (#569, following ADR-0170
// §3's pattern): only the long-running collective-mcp process supplies one,
// so a token survives across the separate MCP sessions collective-mcp may
// serve a Partner's chat requests through. mcp-stdio omits it and gets a
// throwaway store scoped to its own process instead.
export interface EscalateEngagementOpts {
  partnerId: string;
  store: EscalateEngagementTokenStore;
}

const ESCALATE_ENGAGEMENT_PATCH_FIELDS: ReadonlyArray<
  keyof EscalateEngagementPatch
> = [
  "target_level",
  "agent_id",
  "topic",
  "text",
  "use_case",
  "expected_value",
  "source_kind",
  "source_id",
];

// my_usage (#573, ADR-0170 candidate backlog) has no Partner-configurable TTL
// the way my_context does (no settings column for it) — a short fixed TTL is
// enough to cover the same-turn/next-turn repeat-call case without letting a
// conversation's usage answer go stale for long.
const MY_USAGE_CACHE_TTL_SECONDS = 120;

// NotificationPrefsOpts is the set_notification_prefs counterpart to
// ProfileEditOpts — same optionality rule: only the long-running
// collective-mcp process supplies one (#567, following ADR-0170 §3's
// pattern), so a token survives across the separate MCP sessions
// collective-mcp may serve a Partner's chat requests through. mcp-stdio
// omits it and gets a throwaway store scoped to its own process instead —
// fine, since one mcp-stdio process already serves a whole conversation's
// worth of tool calls.
export interface NotificationPrefsOpts {
  partnerId: string;
  store: NotificationPrefsTokenStore;
}

const NOTIFICATION_PREFS_PATCH_FIELDS: ReadonlyArray<
  keyof NotificationPrefsPatch
> = ["digest_frequency"];

// InviteOrAssignRoleOpts is the invite_or_assign_role counterpart to
// WorkspaceDefaultsOpts — same optionality rule (#570, following ADR-0170
// §3's pattern): only the long-running collective-mcp process supplies one,
// so a token survives across the separate MCP sessions collective-mcp may
// serve a Partner's chat requests through. mcp-stdio omits it and gets a
// throwaway store scoped to its own process instead.
export interface InviteOrAssignRoleOpts {
  partnerId: string;
  store: InviteOrAssignRoleTokenStore;
}

// card_id is deliberately NOT in this whitelist — it's an internal
// round-trip value the propose route attaches after resolving card_name, not
// a field a chat-supplied patch may set directly (see
// routes_invite_or_assign_role.ts).
const INVITE_OR_ASSIGN_ROLE_PATCH_FIELDS: ReadonlyArray<
  keyof InviteOrAssignRolePatch
> = ["action", "card_name", "username", "role_slug"];

// GrantAgentAclOpts is the grant_agent_acl counterpart to
// NotificationPrefsOpts — same optionality rule (#571, following ADR-0170
// §3's pattern): only the long-running collective-mcp process supplies one,
// so a token survives across the separate MCP sessions collective-mcp may
// serve a Partner's chat requests through. mcp-stdio omits it and gets a
// throwaway store scoped to its own process instead.
export interface GrantAgentAclOpts {
  partnerId: string;
  store: GrantAgentAclTokenStore;
}

// agent_id/subject are deliberately NOT in this whitelist — they're internal
// round-trip values the propose route attaches after resolving
// agent_name/partner_username, not fields a chat-supplied patch may set
// directly (see routes_grant_agent_acl.ts).
const GRANT_AGENT_ACL_PATCH_FIELDS: ReadonlyArray<keyof GrantAgentAclPatch> = [
  "agent_name",
  "subject_type",
  "partner_username",
  "level",
  "reason",
];

export function registerTools(
  server: McpServer,
  token: string,
  conciergeUrl: string,
  meterUrl: string,
  contextCacheOpts?: ContextCacheOpts,
  profileEditOpts?: ProfileEditOpts,
  workspaceDefaultsOpts?: WorkspaceDefaultsOpts,
  escalateEngagementOpts?: EscalateEngagementOpts,
  notificationPrefsOpts?: NotificationPrefsOpts,
  inviteOrAssignRoleOpts?: InviteOrAssignRoleOpts,
  grantAgentAclOpts?: GrantAgentAclOpts,
): void {
  const base = conciergeUrl.replace(/\/$/, "");
  const meter = meterUrl.replace(/\/$/, "");
  const auth = { Authorization: `Bearer ${token}` };
  const json = { ...auth, "Content-Type": "application/json" };
  const profileEditStore =
    profileEditOpts?.store ?? new ProfileEditTokenStore();
  const profileEditPartnerId = profileEditOpts?.partnerId ?? "";
  const workspaceDefaultsStore =
    workspaceDefaultsOpts?.store ?? new WorkspaceDefaultsTokenStore();
  const workspaceDefaultsPartnerId = workspaceDefaultsOpts?.partnerId ?? "";
  const escalateEngagementStore =
    escalateEngagementOpts?.store ?? new EscalateEngagementTokenStore();
  const escalateEngagementPartnerId = escalateEngagementOpts?.partnerId ?? "";
  const notificationPrefsStore =
    notificationPrefsOpts?.store ?? new NotificationPrefsTokenStore();
  const notificationPrefsPartnerId = notificationPrefsOpts?.partnerId ?? "";
  const inviteOrAssignRoleStore =
    inviteOrAssignRoleOpts?.store ?? new InviteOrAssignRoleTokenStore();
  const inviteOrAssignRolePartnerId = inviteOrAssignRoleOpts?.partnerId ?? "";
  const grantAgentAclStore =
    grantAgentAclOpts?.store ?? new GrantAgentAclTokenStore();
  const grantAgentAclPartnerId = grantAgentAclOpts?.partnerId ?? "";

  function log(
    level: "debug" | "info" | "warning" | "error",
    data: unknown,
  ): void {
    server.server.sendLoggingMessage({ level, data }).catch(() => {
      // logging is best-effort; ignore transport errors
    });
  }

  // ── Discovery ──────────────────────────────────────────────────────────────

  server.registerTool(
    "discover",
    {
      title: "Discover Agents",
      description:
        "Search available agents by keyword (RBAC-filtered). Call first when the partner asks what the collective can do. To find the agents owned by a specific Partner, pass owner=<their username> (optionally with q to narrow by agent name) — agent names are NOT unique across Partners, so owner is how you address 'so-and-so's agent'.",
      inputSchema: {
        q: z
          .string()
          .optional()
          .describe(
            "text-search term matched against agent name and description",
          ),
        owner: z
          .string()
          .optional()
          .describe(
            "filter to agents owned by this Partner username (case-insensitive); use to find a named Partner's agents",
          ),
        cursor: z
          .string()
          .optional()
          .describe("pagination cursor from a previous discover call"),
        limit: z
          .number()
          .int()
          .min(1)
          .max(100)
          .optional()
          .describe("max results per page (1–100, default 50)"),
        record_demand: z
          .boolean()
          .optional()
          .describe(
            "false keeps a search with no match out of the unmatched-demand report",
          ),
      },
    },
    async (
      {
        q,
        owner,
        cursor,
        limit,
        record_demand,
      }: {
        q?: string;
        owner?: string;
        cursor?: string;
        limit?: number;
        record_demand?: boolean;
      },
      extra: ToolExtra,
    ) => {
      try {
        const offset = cursor ? cursorToOffset(cursor) : 0;
        const qs = new URLSearchParams();
        if (q) qs.set("q", q);
        if (owner) qs.set("owner", owner);
        if (limit) qs.set("limit", String(limit));
        if (record_demand === false) qs.set("record_demand", "false");
        if (offset > 0) qs.set("offset", String(offset));
        log("debug", { tool: "discover", q, owner, limit, offset });
        const qstr = qs.toString();
        const r = await fetch(
          `${base}/v1/concierge/discover${qstr ? `?${qstr}` : ""}`,
          {
            headers: auth,
            signal: extra?.signal,
          },
        );
        const body = await readJson(r);
        return pagedResult("results", r, body, offset);
      } catch (err) {
        log("error", { tool: "discover", error: String(err) });
        return fail(String(err));
      }
    },
  );

  server.registerTool(
    "list_members",
    {
      title: "List Members",
      description:
        "List collective members (username + partner_id). Call when the partner asks who's here or who's available. Pass skill=<term> to search by expertise (e.g. 'who knows Postgres', 'find a partner with Go skills') — matches each member's contractor profile skills, case-insensitively, and only ever returns members already visible to the caller under the collective's normal visibility rules.",
      inputSchema: {
        skill: z
          .string()
          .optional()
          .describe(
            "expertise/skill term to search for (case-insensitive substring match against each member's profile skills)",
          ),
        cursor: z
          .string()
          .optional()
          .describe("pagination cursor from a previous list_members call"),
        limit: z
          .number()
          .int()
          .min(1)
          .max(100)
          .optional()
          .describe("max results per page (1–100, default 50)"),
      },
    },
    async (
      {
        skill,
        cursor,
        limit,
      }: { skill?: string; cursor?: string; limit?: number },
      extra: ToolExtra,
    ) => {
      try {
        const offset = cursor ? cursorToOffset(cursor) : 0;
        const qs = new URLSearchParams();
        if (skill) qs.set("skill", skill);
        if (limit) qs.set("limit", String(limit));
        if (offset > 0) qs.set("offset", String(offset));
        log("debug", { tool: "list_members", skill, limit, offset });
        const qstr = qs.toString();
        const r = await fetch(`${base}/v1/members${qstr ? `?${qstr}` : ""}`, {
          headers: auth,
          signal: extra?.signal,
        });
        const body = await readJson(r);
        return pagedResult("members", r, body, offset);
      } catch (err) {
        log("error", { tool: "list_members", error: String(err) });
        return fail(String(err));
      }
    },
  );

  server.registerTool(
    "get_agent",
    {
      title: "Get Agent",
      description: "Retrieve the full profile for a specific agent by UUID.",
      inputSchema: {
        agent_id: z.string().describe("UUID of the agent"),
      },
    },
    async ({ agent_id }: { agent_id: string }, extra: ToolExtra) => {
      try {
        log("debug", { tool: "get_agent", agent_id });
        const r = await fetch(
          `${base}/v1/agents/${pathId("agent_id", agent_id)}`,
          { headers: auth, signal: extra?.signal },
        );
        return ok(await readJson(r));
      } catch (err) {
        log("error", { tool: "get_agent", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── ADR-0167: the caller's own live state ──────────────────────────────────

  server.registerTool(
    "my_context",
    {
      title: "My Context",
      description:
        "The authenticated Partner's own live state — projects, open tasks, open reviews, active consultancies. Call with no arguments for a cheap cross-area summary (counts only). Call with an area to drill into full detail for just that one — do this only when the summary shows something worth looking at, not on every turn.",
      inputSchema: {
        area: z
          .enum(["projects", "tasks", "reviews", "consultancies"])
          .optional()
          .describe(
            "omit for the cross-area summary; set to drill into full detail for one area",
          ),
      },
    },
    async ({ area }: { area?: string }, extra: ToolExtra) => {
      try {
        log("debug", { tool: "my_context", area: area ?? "summary" });
        const cacheKey = contextCacheOpts
          ? `${contextCacheOpts.partnerId}:${area ?? "summary"}`
          : undefined;
        if (cacheKey) {
          const cached = contextCacheOpts!.cache.get(cacheKey);
          if (cached !== undefined) {
            log("debug", { tool: "my_context", cache: "hit" });
            return ok(cached);
          }
        }
        const qs = area ? `?area=${encodeURIComponent(area)}` : "";
        const r = await fetch(`${base}/v1/me/context${qs}`, {
          headers: auth,
          signal: extra?.signal,
        });
        const body = (await readJson(r)) as Record<string, unknown>;
        // context_cache_ttl_seconds rides along so the cache knows how long
        // to hold this result — stripped before it reaches the model.
        const { context_cache_ttl_seconds: ttl, ...result } = body;
        if (cacheKey && typeof ttl === "number") {
          contextCacheOpts!.cache.set(cacheKey, result, ttl);
        }
        return ok(result);
      } catch (err) {
        log("error", { tool: "my_context", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── #573 (ADR-0170 candidate backlog): read-only usage/spend lookup ──────

  server.registerTool(
    "my_usage",
    {
      title: "My Usage & Spend",
      description:
        "The authenticated Partner's own usage and LLM spend — daily interaction counts (by agent and status) plus real LLM cost (vendor, model, tokens, computed cost). Read-only, no confirm step, self-only: there is no way to look up another Partner's usage or spend with this tool.",
      inputSchema: {},
    },
    async (_: Record<never, never>, extra: ToolExtra) => {
      try {
        log("debug", { tool: "my_usage" });
        const cacheKey = contextCacheOpts
          ? `${contextCacheOpts.partnerId}:usage`
          : undefined;
        if (cacheKey) {
          const cached = contextCacheOpts!.cache.get(cacheKey);
          if (cached !== undefined) {
            log("debug", { tool: "my_usage", cache: "hit" });
            return ok(cached);
          }
        }
        const r = await fetch(`${base}/v1/me/usage`, {
          headers: auth,
          signal: extra?.signal,
        });
        const body = await readJson(r);
        if (cacheKey) {
          contextCacheOpts!.cache.set(
            cacheKey,
            body,
            MY_USAGE_CACHE_TTL_SECONDS,
          );
        }
        return ok(body);
      } catch (err) {
        log("error", { tool: "my_usage", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── ADR-0170 §3: self profile editing, propose/confirm, never silent ──────

  server.registerTool(
    "my_profile",
    {
      title: "My Profile",
      description:
        "Read the authenticated Partner's own current bio and skills, exactly as stored today. Call this before answering ANY question about what their bio or skills currently say — never guess, never rely on background context alone, and never tell the Partner you can't retrieve it: this tool is exactly how you retrieve it. Read-only, never writes; self-only, no way to read another Partner's profile with this tool.",
      inputSchema: {},
    },
    async (_: Record<never, never>, extra: ToolExtra) => {
      try {
        log("debug", { tool: "my_profile" });
        const r = await fetch(`${base}/v1/me/profile`, {
          headers: auth,
          signal: extra?.signal,
        });
        return ok(await readJson(r));
      } catch (err) {
        log("error", { tool: "my_profile", error: String(err) });
        return fail(String(err));
      }
    },
  );

  server.registerTool(
    "update_my_profile",
    {
      title: "Update My Profile",
      description:
        "Propose or confirm an edit to the authenticated Partner's own profile. Only 'bio' and 'skills' are editable via chat. Call with a patch object (no confirm_token/discard_token) to get a diff — this never writes; the platform renders it as a structured card with Confirm/Discard actions, so you don't need to ask the Partner to approve it yourself (#575). Self-only: there is no way to edit another Partner's profile with this tool.",
      inputSchema: {
        patch: z
          .record(z.string(), z.unknown())
          .optional()
          .describe(
            "fields to change, e.g. {bio: '...'} or {skills: ['go','postgres']} — any key other than bio/skills is rejected",
          ),
        confirm_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone (no patch) to persist the previously-shown diff",
          ),
        discard_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone to invalidate it without writing",
          ),
      },
    },
    async (
      {
        patch,
        confirm_token,
        discard_token,
      }: {
        patch?: Record<string, unknown>;
        confirm_token?: string;
        discard_token?: string;
      },
      extra: ToolExtra,
    ) => {
      try {
        if (discard_token) {
          // Invalidate without writing (#575's generic tool-discard route).
          // consume() deletes on lookup regardless of outcome, so this is
          // idempotent — discarding an already-expired/used token is a no-op,
          // not an error.
          log("info", { tool: "update_my_profile", phase: "discard" });
          profileEditStore.consume(discard_token, profileEditPartnerId);
          return ok({ discarded: true });
        }
        if (confirm_token) {
          log("info", { tool: "update_my_profile", phase: "confirm" });
          const pending = profileEditStore.consume(
            confirm_token,
            profileEditPartnerId,
          );
          if (!pending) {
            return fail(
              "that edit offer has expired or was already used — ask again and I'll re-propose it",
            );
          }
          const r = await fetch(
            `${base}/v1/concierge/proposals/profile/confirm`,
            {
              method: "POST",
              headers: json,
              body: JSON.stringify({ patch: pending }),
              signal: extra?.signal,
            },
          );
          return ok(await readJson(r));
        }

        const requested = (patch ?? {}) as Record<string, unknown>;
        const invalidField = Object.keys(requested).find(
          (k) => !PROFILE_PATCH_FIELDS.includes(k as keyof ProfilePatch),
        );
        if (invalidField) {
          return fail(
            `"${invalidField}" isn't editable via chat — only bio and skills can be changed here`,
          );
        }
        log("info", { tool: "update_my_profile", phase: "propose" });
        const r = await fetch(`${base}/v1/concierge/proposals/profile`, {
          method: "POST",
          headers: json,
          body: JSON.stringify({ patch: requested }),
          signal: extra?.signal,
        });
        const body = (await readJson(r)) as {
          diff?: unknown;
          patch?: ProfilePatch;
          status?: string;
          reason?: string;
        };
        if (!r.ok) return fail(body.reason ?? `propose failed (${r.status})`);
        const confirmToken = profileEditStore.issue(
          profileEditPartnerId,
          body.patch ?? (requested as ProfilePatch),
        );
        return ok({ diff: body.diff, confirm_token: confirmToken });
      } catch (err) {
        log("error", { tool: "update_my_profile", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── #568: self workspace-defaults editing, propose/confirm, never silent ──

  server.registerTool(
    "my_workspace_defaults",
    {
      title: "My Workspace Defaults",
      description:
        "Read the authenticated Partner's own current workspace defaults (timezone and default engagement level), exactly as stored today. Call this before answering ANY question about what their workspace defaults currently are — never guess. Read-only, never writes; self-only.",
      inputSchema: {},
    },
    async (_: Record<never, never>, extra: ToolExtra) => {
      try {
        log("debug", { tool: "my_workspace_defaults" });
        const r = await fetch(`${base}/v1/me/workspace-defaults`, {
          headers: auth,
          signal: extra?.signal,
        });
        return ok(await readJson(r));
      } catch (err) {
        log("error", { tool: "my_workspace_defaults", error: String(err) });
        return fail(String(err));
      }
    },
  );

  server.registerTool(
    "set_workspace_defaults",
    {
      title: "Set Workspace Defaults",
      description:
        "Propose or confirm an edit to the authenticated Partner's own workspace defaults. Only 'timezone' (an IANA zone name, e.g. 'Europe/London') and 'default_engagement_level' (one of assistant, probe, question, review — never consultancy, which is not a valid engagement level to set directly) are editable via chat. Call with a patch object (no confirm_token/discard_token) to get a diff — this never writes; the platform renders it as a structured card with Confirm/Discard actions, so you don't need to ask the Partner to approve it yourself. Self-only: there is no way to edit another Partner's workspace with this tool.",
      inputSchema: {
        patch: z
          .record(z.string(), z.unknown())
          .optional()
          .describe(
            "fields to change, e.g. {timezone: 'Europe/London'} or {default_engagement_level: 'review'} — any key other than timezone/default_engagement_level is rejected",
          ),
        confirm_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone (no patch) to persist the previously-shown diff",
          ),
        discard_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone to invalidate it without writing",
          ),
      },
    },
    async (
      {
        patch,
        confirm_token,
        discard_token,
      }: {
        patch?: Record<string, unknown>;
        confirm_token?: string;
        discard_token?: string;
      },
      extra: ToolExtra,
    ) => {
      try {
        if (discard_token) {
          // Invalidate without writing (#575's generic tool-discard route).
          // consume() deletes on lookup regardless of outcome, so this is
          // idempotent — discarding an already-expired/used token is a no-op,
          // not an error.
          log("info", { tool: "set_workspace_defaults", phase: "discard" });
          workspaceDefaultsStore.consume(
            discard_token,
            workspaceDefaultsPartnerId,
          );
          return ok({ discarded: true });
        }
        if (confirm_token) {
          log("info", { tool: "set_workspace_defaults", phase: "confirm" });
          const pending = workspaceDefaultsStore.consume(
            confirm_token,
            workspaceDefaultsPartnerId,
          );
          if (!pending) {
            return fail(
              "that edit offer has expired or was already used — ask again and I'll re-propose it",
            );
          }
          const r = await fetch(
            `${base}/v1/concierge/proposals/workspace-defaults/confirm`,
            {
              method: "POST",
              headers: json,
              body: JSON.stringify({ patch: pending }),
              signal: extra?.signal,
            },
          );
          return ok(await readJson(r));
        }

        const requested = (patch ?? {}) as Record<string, unknown>;
        const invalidField = Object.keys(requested).find(
          (k) =>
            !WORKSPACE_DEFAULTS_PATCH_FIELDS.includes(
              k as keyof WorkspaceDefaultsPatch,
            ),
        );
        if (invalidField) {
          return fail(
            `"${invalidField}" isn't editable via chat — only timezone and default_engagement_level can be changed here`,
          );
        }
        log("info", { tool: "set_workspace_defaults", phase: "propose" });
        const r = await fetch(
          `${base}/v1/concierge/proposals/workspace-defaults`,
          {
            method: "POST",
            headers: json,
            body: JSON.stringify({ patch: requested }),
            signal: extra?.signal,
          },
        );
        const body = (await readJson(r)) as {
          diff?: unknown;
          patch?: WorkspaceDefaultsPatch;
          status?: string;
          reason?: string;
        };
        if (!r.ok) return fail(body.reason ?? `propose failed (${r.status})`);
        const confirmToken = workspaceDefaultsStore.issue(
          workspaceDefaultsPartnerId,
          body.patch ?? (requested as WorkspaceDefaultsPatch),
        );
        return ok({ diff: body.diff, confirm_token: confirmToken });
      } catch (err) {
        log("error", { tool: "set_workspace_defaults", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── #569: escalate a question/review into a review/consultancy, propose/confirm ──

  server.registerTool(
    "escalate_engagement",
    {
      title: "Escalate Engagement",
      description:
        "Propose or confirm escalating an engagement: opening a review thread with an agent (optionally continuing from a prior question via source_kind='ask'+source_id), or recording a consultancy intent signal. target_level must be 'review' or 'consultancy' — 'consultancy' here means capturing intent via consultancy-intent, NOT a valid /v1/interactions engagement_level. For review: agent_id, topic, and text (the opening message) are required. For consultancy: use_case is required; agent_id and expected_value are optional, and this only records a feedback signal — it does not invoke or bill any agent. Call with a patch object (no confirm_token/discard_token) to get a diff — this never writes; the platform renders it as a structured card with Confirm/Discard actions (#575). When the named agent belongs to a different Partner, the diff explicitly names its real owner so escalating to a stranger's agent is never silent.",
      inputSchema: {
        patch: z
          .record(z.string(), z.unknown())
          .optional()
          .describe(
            "fields to change, e.g. {target_level:'review', agent_id:'...', topic:'...', text:'...'} or {target_level:'consultancy', use_case:'...'} — any key outside the allowed set is rejected",
          ),
        confirm_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone (no patch) to perform the previously-shown escalation",
          ),
        discard_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone to invalidate it without acting",
          ),
      },
    },
    async (
      {
        patch,
        confirm_token,
        discard_token,
      }: {
        patch?: Record<string, unknown>;
        confirm_token?: string;
        discard_token?: string;
      },
      extra: ToolExtra,
    ) => {
      try {
        if (discard_token) {
          // Invalidate without acting (#575's generic tool-discard route).
          // consume() deletes on lookup regardless of outcome, so this is
          // idempotent — discarding an already-expired/used token is a no-op,
          // not an error.
          log("info", { tool: "escalate_engagement", phase: "discard" });
          escalateEngagementStore.consume(
            discard_token,
            escalateEngagementPartnerId,
          );
          return ok({ discarded: true });
        }
        if (confirm_token) {
          log("info", { tool: "escalate_engagement", phase: "confirm" });
          const pending = escalateEngagementStore.consume(
            confirm_token,
            escalateEngagementPartnerId,
          );
          if (!pending) {
            return fail(
              "that escalation offer has expired or was already used — ask again and I'll re-propose it",
            );
          }
          const r = await fetch(
            `${base}/v1/concierge/proposals/escalate-engagement/confirm`,
            {
              method: "POST",
              headers: json,
              body: JSON.stringify({ patch: pending }),
              signal: extra?.signal,
            },
          );
          return ok(await readJson(r));
        }

        const requested = (patch ?? {}) as Record<string, unknown>;
        const invalidField = Object.keys(requested).find(
          (k) =>
            !ESCALATE_ENGAGEMENT_PATCH_FIELDS.includes(
              k as keyof EscalateEngagementPatch,
            ),
        );
        if (invalidField) {
          return fail(
            `"${invalidField}" isn't a recognized field — allowed: ${ESCALATE_ENGAGEMENT_PATCH_FIELDS.join(", ")}`,
          );
        }
        log("info", { tool: "escalate_engagement", phase: "propose" });
        const r = await fetch(
          `${base}/v1/concierge/proposals/escalate-engagement`,
          {
            method: "POST",
            headers: json,
            body: JSON.stringify({ patch: requested }),
            signal: extra?.signal,
          },
        );
        const body = (await readJson(r)) as {
          diff?: unknown;
          patch?: EscalateEngagementPatch;
          status?: string;
          reason?: string;
        };
        if (!r.ok) return fail(body.reason ?? `propose failed (${r.status})`);
        const confirmToken = escalateEngagementStore.issue(
          escalateEngagementPartnerId,
          body.patch ?? (requested as EscalateEngagementPatch),
        );
        return ok({ diff: body.diff, confirm_token: confirmToken });
      } catch (err) {
        log("error", { tool: "escalate_engagement", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── #567: self notification-preferences editing, propose/confirm, never silent ──

  server.registerTool(
    "my_notification_prefs",
    {
      title: "My Notification Preferences",
      description:
        "Read the authenticated Partner's own current notification digest frequency, exactly as stored today. Call this before answering ANY question about their notification preferences — never guess. Read-only, never writes; self-only.",
      inputSchema: {},
    },
    async (_: Record<never, never>, extra: ToolExtra) => {
      try {
        log("debug", { tool: "my_notification_prefs" });
        const r = await fetch(`${base}/v1/me/notification-prefs`, {
          headers: auth,
          signal: extra?.signal,
        });
        return ok(await readJson(r));
      } catch (err) {
        log("error", { tool: "my_notification_prefs", error: String(err) });
        return fail(String(err));
      }
    },
  );

  server.registerTool(
    "set_notification_prefs",
    {
      title: "Set Notification Preferences",
      description:
        "Propose or confirm an edit to the authenticated Partner's own notification digest frequency. Only 'digest_frequency' (one of realtime, daily, off) is editable via chat — muting a specific channel/forum is a separate per-forum toggle not exposed here. Call with a patch object (no confirm_token/discard_token) to get a diff — this never writes; the platform renders it as a structured card with Confirm/Discard actions, so you don't need to ask the Partner to approve it yourself. Self-only: there is no way to edit another Partner's preferences with this tool.",
      inputSchema: {
        patch: z
          .record(z.string(), z.unknown())
          .optional()
          .describe(
            "fields to change, e.g. {digest_frequency: 'daily'} — any key other than digest_frequency is rejected",
          ),
        confirm_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone (no patch) to persist the previously-shown diff",
          ),
        discard_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone to invalidate it without writing",
          ),
      },
    },
    async (
      {
        patch,
        confirm_token,
        discard_token,
      }: {
        patch?: Record<string, unknown>;
        confirm_token?: string;
        discard_token?: string;
      },
      extra: ToolExtra,
    ) => {
      try {
        if (discard_token) {
          // Invalidate without writing (#575's generic tool-discard route).
          // consume() deletes on lookup regardless of outcome, so this is
          // idempotent — discarding an already-expired/used token is a no-op,
          // not an error.
          log("info", { tool: "set_notification_prefs", phase: "discard" });
          notificationPrefsStore.consume(
            discard_token,
            notificationPrefsPartnerId,
          );
          return ok({ discarded: true });
        }
        if (confirm_token) {
          log("info", { tool: "set_notification_prefs", phase: "confirm" });
          const pending = notificationPrefsStore.consume(
            confirm_token,
            notificationPrefsPartnerId,
          );
          if (!pending) {
            return fail(
              "that edit offer has expired or was already used — ask again and I'll re-propose it",
            );
          }
          const r = await fetch(
            `${base}/v1/concierge/proposals/notification-prefs/confirm`,
            {
              method: "POST",
              headers: json,
              body: JSON.stringify({ patch: pending }),
              signal: extra?.signal,
            },
          );
          return ok(await readJson(r));
        }

        const requested = (patch ?? {}) as Record<string, unknown>;
        const invalidField = Object.keys(requested).find(
          (k) =>
            !NOTIFICATION_PREFS_PATCH_FIELDS.includes(
              k as keyof NotificationPrefsPatch,
            ),
        );
        if (invalidField) {
          return fail(
            `"${invalidField}" isn't editable via chat — only digest_frequency can be changed here`,
          );
        }
        log("info", { tool: "set_notification_prefs", phase: "propose" });
        const r = await fetch(
          `${base}/v1/concierge/proposals/notification-prefs`,
          {
            method: "POST",
            headers: json,
            body: JSON.stringify({ patch: requested }),
            signal: extra?.signal,
          },
        );
        const body = (await readJson(r)) as {
          diff?: unknown;
          patch?: NotificationPrefsPatch;
          status?: string;
          reason?: string;
        };
        if (!r.ok) return fail(body.reason ?? `propose failed (${r.status})`);
        const confirmToken = notificationPrefsStore.issue(
          notificationPrefsPartnerId,
          body.patch ?? (requested as NotificationPrefsPatch),
        );
        return ok({ diff: body.diff, confirm_token: confirmToken });
      } catch (err) {
        log("error", { tool: "set_notification_prefs", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── #570: invite a colleague onto the caller's own workspace, or change an
  // existing member's role — propose/confirm, never silent ──

  server.registerTool(
    "invite_or_assign_role",
    {
      title: "Invite a Colleague / Assign a Role",
      description:
        "Propose or confirm one of two workspace-membership actions on the authenticated Partner's OWN workspace: action='invite' brings an existing rolodex card (name it via card_name) on board as an Associate; action='assign_role' changes an EXISTING member's role (name them via username, and the new role_slug — currently only 'workspace.co_admin' can be granted through chat; granting or transferring ownership stays human-only, permanently). Call with a patch object (no confirm_token/discard_token) to get a diff — this never writes; the platform renders it as a structured card with Confirm/Discard actions. For assign_role, the diff always names the real member being changed, since that's a different Partner's standing, not just the caller's own data. Both actions only ever succeed if the caller is the workspace owner — that's enforced by the platform itself, not by this tool.",
      inputSchema: {
        patch: z
          .record(z.string(), z.unknown())
          .optional()
          .describe(
            "fields to change, e.g. {action:'invite', card_name:'Jane Doe'} or {action:'assign_role', username:'kai', role_slug:'workspace.co_admin'} — any other key is rejected",
          ),
        confirm_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone (no patch) to perform the previously-shown action",
          ),
        discard_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone to invalidate it without acting",
          ),
      },
    },
    async (
      {
        patch,
        confirm_token,
        discard_token,
      }: {
        patch?: Record<string, unknown>;
        confirm_token?: string;
        discard_token?: string;
      },
      extra: ToolExtra,
    ) => {
      try {
        if (discard_token) {
          // Invalidate without acting (#575's generic tool-discard route).
          // consume() deletes on lookup regardless of outcome, so this is
          // idempotent — discarding an already-expired/used token is a no-op,
          // not an error.
          log("info", { tool: "invite_or_assign_role", phase: "discard" });
          inviteOrAssignRoleStore.consume(
            discard_token,
            inviteOrAssignRolePartnerId,
          );
          return ok({ discarded: true });
        }
        if (confirm_token) {
          log("info", { tool: "invite_or_assign_role", phase: "confirm" });
          const pending = inviteOrAssignRoleStore.consume(
            confirm_token,
            inviteOrAssignRolePartnerId,
          );
          if (!pending) {
            return fail(
              "that offer has expired or was already used — ask again and I'll re-propose it",
            );
          }
          const r = await fetch(
            `${base}/v1/concierge/proposals/invite-or-assign-role/confirm`,
            {
              method: "POST",
              headers: json,
              body: JSON.stringify({ patch: pending }),
              signal: extra?.signal,
            },
          );
          return ok(await readJson(r));
        }

        const requested = (patch ?? {}) as Record<string, unknown>;
        const invalidField = Object.keys(requested).find(
          (k) =>
            !INVITE_OR_ASSIGN_ROLE_PATCH_FIELDS.includes(
              k as keyof InviteOrAssignRolePatch,
            ),
        );
        if (invalidField) {
          return fail(
            `"${invalidField}" isn't a recognized field — allowed: ${INVITE_OR_ASSIGN_ROLE_PATCH_FIELDS.join(", ")}`,
          );
        }
        log("info", { tool: "invite_or_assign_role", phase: "propose" });
        const r = await fetch(
          `${base}/v1/concierge/proposals/invite-or-assign-role`,
          {
            method: "POST",
            headers: json,
            body: JSON.stringify({ patch: requested }),
            signal: extra?.signal,
          },
        );
        const body = (await readJson(r)) as {
          diff?: unknown;
          patch?: InviteOrAssignRolePatch;
          status?: string;
          reason?: string;
        };
        if (!r.ok) return fail(body.reason ?? `propose failed (${r.status})`);
        const confirmToken = inviteOrAssignRoleStore.issue(
          inviteOrAssignRolePartnerId,
          body.patch ?? (requested as InviteOrAssignRolePatch),
        );
        return ok({ diff: body.diff, confirm_token: confirmToken });
      } catch (err) {
        log("error", { tool: "invite_or_assign_role", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── #571: grant an ACL to another partner on one of the caller's OWN
  // agents, propose/confirm, never silent ──

  server.registerTool(
    "grant_agent_acl",
    {
      title: "Grant Agent Access",
      description:
        "Propose or confirm an ACL grant on one of the authenticated Partner's OWN agents (named via agent_name — never a UUID). subject_type is 'open' (everyone), 'collective' (everyone in the collective), or 'partner' (name them via partner_username). level is 'full', 'bounded', or 'denied'. Call with a patch object (no confirm_token/discard_token) to get a diff — this never writes; the platform renders it as a structured card naming the agent, the subject, and the level with Confirm/Discard actions, so you don't need to ask the Partner to approve it yourself. Only ever succeeds for an agent the caller manages — that's enforced by the platform itself, not by this tool. This is the quick-grant chat path; the `setup-agents` local CLI flow remains the power-user path with full ACL-browsing context.",
      inputSchema: {
        patch: z
          .record(z.string(), z.unknown())
          .optional()
          .describe(
            "fields to change, e.g. {agent_name:'faq-bot', subject_type:'partner', partner_username:'kai', level:'full', reason:'onboarding'} or {agent_name:'faq-bot', subject_type:'open', level:'bounded'} — any other key is rejected",
          ),
        confirm_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone (no patch) to perform the previously-shown grant",
          ),
        discard_token: z
          .string()
          .optional()
          .describe(
            "the token returned by a prior propose call — pass this alone to invalidate it without acting",
          ),
      },
    },
    async (
      {
        patch,
        confirm_token,
        discard_token,
      }: {
        patch?: Record<string, unknown>;
        confirm_token?: string;
        discard_token?: string;
      },
      extra: ToolExtra,
    ) => {
      try {
        if (discard_token) {
          // Invalidate without acting (#575's generic tool-discard route).
          // consume() deletes on lookup regardless of outcome, so this is
          // idempotent — discarding an already-expired/used token is a no-op,
          // not an error.
          log("info", { tool: "grant_agent_acl", phase: "discard" });
          grantAgentAclStore.consume(discard_token, grantAgentAclPartnerId);
          return ok({ discarded: true });
        }
        if (confirm_token) {
          log("info", { tool: "grant_agent_acl", phase: "confirm" });
          const pending = grantAgentAclStore.consume(
            confirm_token,
            grantAgentAclPartnerId,
          );
          if (!pending) {
            return fail(
              "that offer has expired or was already used — ask again and I'll re-propose it",
            );
          }
          const r = await fetch(
            `${base}/v1/concierge/proposals/grant-agent-acl/confirm`,
            {
              method: "POST",
              headers: json,
              body: JSON.stringify({ patch: pending }),
              signal: extra?.signal,
            },
          );
          return ok(await readJson(r));
        }

        const requested = (patch ?? {}) as Record<string, unknown>;
        const invalidField = Object.keys(requested).find(
          (k) =>
            !GRANT_AGENT_ACL_PATCH_FIELDS.includes(
              k as keyof GrantAgentAclPatch,
            ),
        );
        if (invalidField) {
          return fail(
            `"${invalidField}" isn't a recognized field — allowed: ${GRANT_AGENT_ACL_PATCH_FIELDS.join(", ")}`,
          );
        }
        log("info", { tool: "grant_agent_acl", phase: "propose" });
        const r = await fetch(
          `${base}/v1/concierge/proposals/grant-agent-acl`,
          {
            method: "POST",
            headers: json,
            body: JSON.stringify({ patch: requested }),
            signal: extra?.signal,
          },
        );
        const body = (await readJson(r)) as {
          diff?: unknown;
          patch?: GrantAgentAclPatch;
          status?: string;
          reason?: string;
        };
        if (!r.ok) return fail(body.reason ?? `propose failed (${r.status})`);
        const confirmToken = grantAgentAclStore.issue(
          grantAgentAclPartnerId,
          body.patch ?? (requested as GrantAgentAclPatch),
        );
        return ok({ diff: body.diff, confirm_token: confirmToken });
      } catch (err) {
        log("error", { tool: "grant_agent_acl", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── Probing ────────────────────────────────────────────────────────────────

  server.registerTool(
    "probe",
    {
      title: "Probe Agents",
      description:
        "Capability-probe one or more agents in parallel. Use when discover returns candidates and you need to confirm which can handle the request. Probes are cheap — call before interact.",
      inputSchema: {
        query: z.string().describe("what the partner wants help with"),
        agent_ids: z
          .array(z.string())
          .optional()
          .describe("optional: probe only these specific agent UUIDs"),
      },
    },
    async (
      { query, agent_ids }: { query: string; agent_ids?: string[] },
      extra: ToolExtra,
    ) => {
      try {
        log("info", { tool: "probe", agent_count: agent_ids?.length ?? "all" });
        const r = await fetch(`${base}/v1/concierge/probe`, {
          method: "POST",
          headers: json,
          body: JSON.stringify({ query, agent_ids }),
          signal: extra?.signal,
        });
        return ok(await readJson(r));
      } catch (err) {
        log("error", { tool: "probe", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── Brokerage (interact + ask) — see tools_brokerage.ts ───────────────────

  registerBrokerageTools(server, json, base, log);

  // ── Inbox / questions ──────────────────────────────────────────────────────

  server.registerTool(
    "inbox",
    {
      title: "Inbox",
      description: "List open questions targeting the authenticated Partner.",
      inputSchema: {},
    },
    async (_: Record<never, never>, extra: ToolExtra) => {
      try {
        log("debug", { tool: "inbox" });
        const r = await fetch(`${base}/v1/inbox`, {
          headers: auth,
          signal: extra?.signal,
        });
        return ok(await readJson(r));
      } catch (err) {
        log("error", { tool: "inbox", error: String(err) });
        return fail(String(err));
      }
    },
  );

  server.registerTool(
    "read_question",
    {
      title: "Read Question",
      description:
        "Fetch one question with its answer (if answered). Visible to the asker and the target Partner only — anyone else gets a structured 404.",
      inputSchema: {
        question_id: z.string().describe("UUID of the question"),
      },
    },
    async ({ question_id }: { question_id: string }, extra: ToolExtra) => {
      try {
        log("debug", { tool: "read_question", question_id });
        const r = await fetch(
          `${base}/v1/questions/${pathId("question_id", question_id)}`,
          { headers: auth, signal: extra?.signal },
        );
        return ok(await readJson(r));
      } catch (err) {
        log("error", { tool: "read_question", error: String(err) });
        return fail(String(err));
      }
    },
  );

  server.registerTool(
    "answer",
    {
      title: "Answer Question",
      description:
        "Reply to a question — only the target Partner is permitted. A second attempt returns 409.",
      inputSchema: {
        question_id: z.string().describe("UUID of the question"),
        answer: z.string().describe("the reply text"),
      },
    },
    async (
      { question_id, answer }: { question_id: string; answer: string },
      extra: ToolExtra,
    ) => {
      try {
        log("info", { tool: "answer", question_id });
        const r = await fetch(
          `${base}/v1/questions/${pathId("question_id", question_id)}/answers`,
          {
            method: "POST",
            headers: json,
            body: JSON.stringify({ answer }),
            signal: extra?.signal,
          },
        );
        return ok(await readJson(r));
      } catch (err) {
        log("error", { tool: "answer", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── Notifications ──────────────────────────────────────────────────────────

  server.registerTool(
    "notifications",
    {
      title: "Notifications",
      description:
        "List the authenticated Partner's notifications. Unseen only by default.",
      inputSchema: {
        include_seen: z
          .boolean()
          .optional()
          .describe("if true, include already-seen notifications"),
        cursor: z
          .string()
          .optional()
          .describe("pagination cursor from a previous notifications call"),
        limit: z
          .number()
          .int()
          .min(1)
          .max(100)
          .optional()
          .describe("max results per page (1–100, default 50)"),
      },
    },
    async (
      {
        include_seen,
        cursor,
        limit,
      }: { include_seen?: boolean; cursor?: string; limit?: number },
      extra: ToolExtra,
    ) => {
      try {
        const offset = cursor ? cursorToOffset(cursor) : 0;
        const qs = new URLSearchParams();
        if (include_seen) qs.set("include_seen", "true");
        if (limit) qs.set("limit", String(limit));
        if (offset > 0) qs.set("offset", String(offset));
        log("debug", { tool: "notifications", include_seen, limit, offset });
        const qstr = qs.toString();
        const r = await fetch(
          `${base}/v1/notifications${qstr ? `?${qstr}` : ""}`,
          {
            headers: auth,
            signal: extra?.signal,
          },
        );
        const body = await readJson(r);
        return pagedResult("notifications", r, body, offset);
      } catch (err) {
        log("error", { tool: "notifications", error: String(err) });
        return fail(String(err));
      }
    },
  );

  server.registerTool(
    "mark_seen",
    {
      title: "Mark Seen",
      description:
        "Mark one notification as seen. Omit notification_id to mark all unseen notifications at once.",
      inputSchema: {
        notification_id: z
          .string()
          .optional()
          .describe("UUID of the notification — omit to mark all"),
      },
    },
    async (
      { notification_id }: { notification_id?: string },
      extra: ToolExtra,
    ) => {
      try {
        log("info", {
          tool: "mark_seen",
          notification_id: notification_id ?? "all",
        });
        // Only an omitted id means "mark all": an empty one is refused.
        const one = notification_id !== undefined;
        const url = one
          ? `${base}/v1/notifications/${pathId("notification_id", notification_id)}/seen`
          : `${base}/v1/notifications/seen`;
        // No body, so no Content-Type: the Concierge refuses an empty JSON one.
        const r = await fetch(url, {
          method: one ? "POST" : "PUT",
          headers: auth,
          signal: extra?.signal,
        });
        const body = (await readJson(r)) as {
          reason?: string;
          message?: string;
        };
        if (!r.ok) {
          return fail(
            body.reason ?? body.message ?? `mark_seen failed (${r.status})`,
          );
        }
        return ok(body);
      } catch (err) {
        log("error", { tool: "mark_seen", error: String(err) });
        return fail(String(err));
      }
    },
  );

  // ── Usage / metering ───────────────────────────────────────────────────────

  server.registerTool(
    "usage",
    {
      title: "Usage",
      description:
        "Query the meter for usage aggregates, rolled up per (caller, agent, day, status). All filters are optional.",
      inputSchema: {
        partner: z.string().optional().describe("partner UUID"),
        agent: z.string().optional().describe("agent UUID"),
        since: z.string().optional().describe("YYYY-MM-DD lower bound"),
        status: z.string().optional().describe("exact status string"),
        cursor: z
          .string()
          .optional()
          .describe("pagination cursor from a previous usage call"),
        limit: z
          .number()
          .int()
          .min(1)
          .max(100)
          .optional()
          .describe("max results per page (1–100, default 50)"),
      },
    },
    async (
      {
        partner,
        agent,
        since,
        status,
        cursor,
        limit,
      }: {
        partner?: string;
        agent?: string;
        since?: string;
        status?: string;
        cursor?: string;
        limit?: number;
      },
      extra: ToolExtra,
    ) => {
      try {
        const offset = cursor ? cursorToOffset(cursor) : 0;
        const q = new URLSearchParams();
        if (partner) q.set("partner", partner);
        if (agent) q.set("agent", agent);
        if (since) q.set("since", since);
        if (status) q.set("status", status);
        if (limit) q.set("limit", String(limit));
        if (offset > 0) q.set("offset", String(offset));
        log("debug", {
          tool: "usage",
          partner,
          agent,
          since,
          status,
          limit,
          offset,
        });
        const qstr = q.toString();
        const r = await fetch(`${meter}/v1/usage${qstr ? `?${qstr}` : ""}`, {
          headers: auth,
          signal: extra?.signal,
        });
        const body = await readJson(r);
        return pagedResult("results", r, body, offset);
      } catch (err) {
        log("error", { tool: "usage", error: String(err) });
        return fail(String(err));
      }
    },
  );
}
