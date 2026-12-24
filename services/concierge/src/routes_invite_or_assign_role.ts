// routes_invite_or_assign_role.ts — #570 (ADR-0170 candidate backlog): the
// propose/confirm backing for the invite_or_assign_role MCP tool. Mirrors
// routes_escalate_engagement.ts's shape (#569, the closest precedent — the
// other cross-Partner-relevant slice in this epic): one tool, one
// `action`-discriminated route pair, reusing existing registry endpoints
// rather than building new invitation/role logic:
//
//   - action: "invite"      → POST /v1/workspaces/{slug}/invitations
//                              (services/registry/invitations.go,
//                              handleCreateInvitation) — brings an existing
//                              contractor card onto the caller's own
//                              workspace as an Associate (ADR-0077).
//                              network:invite is owner-only (ADR-0047), so
//                              this only ever succeeds for a workspace owner
//                              — enforced entirely by the registry endpoint,
//                              not by this route.
//   - action: "assign_role" → POST /v1/workspaces/{slug}/members
//                              (services/registry/workspace_members.go,
//                              handleAddWorkspaceMember) — changes an
//                              EXISTING member's role. workspace_admin:grant
//                              is also owner-only (00001_baseline.sql —
//                              explicitly excluded from workspace.co_admin's
//                              permission set), so again the registry
//                              endpoint alone decides who may call this; this
//                              route never substitutes its own credential or
//                              elevated path.
//
// Consent-gate design decision (mirrors #569's PR body reasoning): does NOT
// extend ADR-0168's checkConfirmation (services/concierge/src/chat.ts) — that
// gate is wired specifically to the engagement_level=assistant front-door
// discover→probe→interact loop, a structurally different call path. Instead,
// assign_role's diff always names the real target Partner explicitly
// (`member: "kai"`) so a role change is never silent about who it affects —
// the same #575 diff-card mechanism every other slice in this epic uses, no
// second gate invented. invite's diff is inherently self-scoped (the
// inviter is always the caller; there is no "as someone else" option — the
// registry endpoint has no such parameter either), so no owner-disclosure
// row is needed there the way escalate_engagement/assign_role need one.
//
// Privilege-escalation guard, ABOVE what the registry endpoint enforces:
// ADR-0170 §4's standing never-build list includes "transfer ownership of a
// workspace." Assigning role_slug='workspace.owner' via
// handleAddWorkspaceMember does not itself revoke the current owner, but a
// second co-owner is a de-facto shared transfer — exactly the shape that
// clause exists to keep out of the Concierge chat surface, regardless of
// what the underlying endpoint's own RBAC would allow the caller to do by
// hand. ROLE_WHITELIST below hard-excludes 'workspace.owner', so this tool
// can only ever request 'workspace.co_admin' — a tool-level policy choice on
// top of (not a replacement for) the registry's own authorization.
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import { answersRefusal, throwIfRefused } from "./caller_refused.js";
import type { FastifyInstance } from "fastify/types/instance";
import { invalidValue, nameSegment } from "./upstream_path.js";

export interface InviteOrAssignRolePatch {
  action?: string;
  card_name?: string;
  username?: string;
  role_slug?: string;
}

const WHITELIST: ReadonlyArray<keyof InviteOrAssignRolePatch> = [
  "action",
  "card_name",
  "username",
  "role_slug",
];

const VALID_ACTIONS = new Set(["invite", "assign_role"]);

// The only role a Concierge conversation may ever request — see the
// file-header note. 'workspace.owner' is deliberately never offered here,
// independent of whether the caller happens to hold workspace_admin:grant.
const ROLE_WHITELIST = new Set(["workspace.co_admin"]);

interface CardView {
  card_id: string;
  name: string;
  contact: string;
  status: string;
}

interface MemberView {
  partner_id: string;
  username: string;
  role_slug: string;
  role_name: string;
}

function invalidField(patch: Record<string, unknown>): string | undefined {
  return Object.keys(patch).find(
    (k) => !WHITELIST.includes(k as keyof InviteOrAssignRolePatch),
  );
}

function validatePatch(patch: InviteOrAssignRolePatch): string | undefined {
  if (!patch.action) {
    return "action is required — must be 'invite' or 'assign_role'";
  }
  if (!VALID_ACTIONS.has(patch.action)) {
    return `"${patch.action}" isn't a valid action — must be 'invite' or 'assign_role'`;
  }
  if (patch.action === "invite") {
    if (!patch.card_name?.trim()) {
      return "card_name is required to invite someone — name the rolodex card to bring on board";
    }
  } else {
    if (!patch.username?.trim()) {
      return "username is required to assign a role";
    }
    if (!patch.role_slug?.trim()) {
      return "role_slug is required to assign a role";
    }
    if (!ROLE_WHITELIST.has(patch.role_slug)) {
      return `"${patch.role_slug}" can't be assigned from chat — the only role this tool can grant is workspace.co_admin (ownership transfer stays human-only, ADR-0170)`;
    }
  }
  return undefined;
}

async function fetchCards(
  registryUrl: string,
  slug: string,
  token: string,
): Promise<CardView[] | undefined> {
  const segment = nameSegment(slug);
  if (segment === null) return undefined;
  const res = await fetch(`${registryUrl}/v1/workspaces/${segment}/cards`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  throwIfRefused(res.status);
  if (!res.ok) return undefined;
  // GET /v1/workspaces/{slug}/cards is a bare array (ADR-0139), not a
  // {cards: [...]} envelope.
  return (await res.json()) as CardView[];
}

async function fetchMembers(
  registryUrl: string,
  slug: string,
  token: string,
): Promise<MemberView[] | undefined> {
  const segment = nameSegment(slug);
  if (segment === null) return undefined;
  const res = await fetch(`${registryUrl}/v1/workspaces/${segment}/members`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  throwIfRefused(res.status);
  if (!res.ok) return undefined;
  const body = (await res.json()) as { members: MemberView[] };
  return body.members;
}

function findCardByName(
  cards: CardView[],
  name: string,
): { card?: CardView; reason?: string } {
  const matches = cards.filter(
    (c) => c.name.toLowerCase() === name.trim().toLowerCase(),
  );
  if (matches.length === 0) {
    return { reason: `no rolodex card named "${name}" was found` };
  }
  if (matches.length > 1) {
    return {
      reason: `more than one rolodex card is named "${name}" — rename one or use the web UI to disambiguate`,
    };
  }
  return { card: matches[0] };
}

export function registerInviteOrAssignRoleRoutes(
  fastify: FastifyInstance,
  registryUrl: string,
): void {
  // POST /v1/concierge/proposals/invite-or-assign-role — diffs the requested invite or
  // role change against the caller's own workspace. Never writes.
  fastify.post<{ Body: { patch?: Record<string, unknown> } }>(
    "/v1/concierge/proposals/invite-or-assign-role",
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
      const patch = raw as InviteOrAssignRolePatch;
      const reason = validatePatch(patch);
      if (reason) {
        reply.code(400);
        return { status: "error", reason };
      }

      const slug = req.username; // a Partner's own workspace is always slugged by their username (ADR-0017/0134)
      const diff: Record<string, { from: unknown; to: unknown }> = {};

      if (patch.action === "invite") {
        const cards = await fetchCards(registryUrl, slug, req.rawToken);
        if (!cards) {
          reply.code(502);
          return { status: "error", reason: "could not load your rolodex" };
        }
        const { card, reason: cardReason } = findCardByName(
          cards,
          patch.card_name!,
        );
        if (!card) {
          reply.code(404);
          return { status: "error", reason: cardReason };
        }
        diff.action = { from: "(none)", to: `Bring ${card.name} on board` };
        diff.contact = { from: "(none)", to: card.contact };
        diff.role = { from: "(none)", to: "associate" };
        diff.workspace = { from: "(none)", to: slug };
        return { diff, patch: { ...patch, card_id: card.card_id } };
      }

      const members = await fetchMembers(registryUrl, slug, req.rawToken);
      if (!members) {
        reply.code(502);
        return { status: "error", reason: "could not load workspace members" };
      }
      const member = members.find((m) => m.username === patch.username);
      if (!member) {
        reply.code(404);
        return {
          status: "error",
          reason: `${patch.username} isn't a member of your workspace`,
        };
      }
      diff.member = { from: "(none)", to: member.username };
      diff.role = { from: member.role_slug, to: patch.role_slug };
      diff.workspace = { from: "(none)", to: slug };
      return { diff, patch };
    },
  );

  // POST /v1/concierge/proposals/invite-or-assign-role/confirm — performs the actual write:
  // POST /v1/workspaces/{slug}/invitations (invite) or POST
  // /v1/workspaces/{slug}/members (assign_role). Both are pre-existing
  // registry endpoints — this route is only the whitelist + dispatch
  // boundary, and their own RBAC (network:invite / workspace_admin:grant,
  // both owner-only) is the sole authorization check, never bypassed here.
  fastify.post<{
    Body: { patch?: Record<string, unknown> & { card_id?: string } };
  }>(
    "/v1/concierge/proposals/invite-or-assign-role/confirm",
    answersRefusal,
    async (req, reply) => {
      const raw = (req.body?.patch ?? {}) as Record<string, unknown> & {
        card_id?: string;
      };
      // card_id is round-tripped from propose (below) — allow it through
      // without treating it as an out-of-whitelist chat-supplied field.
      const { card_id, ...rest } = raw;
      const bad = invalidField(rest);
      if (bad) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${bad}" isn't a recognized field — allowed: ${WHITELIST.join(", ")}`,
        };
      }
      const patch = rest as InviteOrAssignRolePatch;
      const reason = validatePatch(patch);
      if (reason) {
        reply.code(400);
        return { status: "error", reason };
      }

      const slug = req.username;
      const segment = nameSegment(slug);
      if (segment === null) return invalidValue(reply, "username");
      const jsonHeaders = {
        "Content-Type": "application/json",
        Authorization: `Bearer ${req.rawToken}`,
      };

      if (patch.action === "invite") {
        let resolvedCardId = card_id;
        if (!resolvedCardId) {
          // Defensive re-resolve — a direct confirm call (bypassing propose,
          // e.g. a stale/hand-crafted request) still needs a card_id looked up
          // by name, same as propose does.
          const cards = await fetchCards(registryUrl, slug, req.rawToken);
          const { card, reason: cardReason } = findCardByName(
            cards ?? [],
            patch.card_name!,
          );
          if (!card) {
            reply.code(404);
            return { status: "error", reason: cardReason };
          }
          resolvedCardId = card.card_id;
        }
        const res = await fetch(
          `${registryUrl}/v1/workspaces/${segment}/invitations`,
          {
            method: "POST",
            headers: jsonHeaders,
            body: JSON.stringify({ card_id: resolvedCardId }),
          },
        );
        reply.code(res.status);
        return await res.json();
      }

      const res = await fetch(
        `${registryUrl}/v1/workspaces/${segment}/members`,
        {
          method: "POST",
          headers: jsonHeaders,
          body: JSON.stringify({
            username: patch.username,
            role_slug: patch.role_slug,
          }),
        },
      );
      reply.code(res.status);
      return await res.json();
    },
  );
}
