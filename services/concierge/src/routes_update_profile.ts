// routes_update_profile.ts — ADR-0170 §3: the propose/confirm backing for the
// update_my_profile MCP tool. This is the only place in the Concierge that
// calls the registry's self-only profile GET/PUT (services/registry/profiles.go)
// — the model never talks to the registry directly, so RBAC/tenant scoping and
// the caller's own bearer token stay the enforcement path (ADR-0031).
//
// bio and skills are the only fields a chat conversation can change (the
// registry PUT is a full-row replace, so availability/contact are always
// round-tripped from the current row, never touched by this feature). Neither
// route writes on its own: propose only diffs and reports; confirm is the one
// call that performs the actual PUT, and the caller (the MCP adapter, see
// adapters/mcp-tools/src/profile_edit_tokens.ts) is responsible for only
// invoking confirm after a Partner has explicitly approved the proposed diff.
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import { answersRefusal, throwIfRefused } from "./caller_refused.js";
import type { FastifyInstance } from "fastify/types/instance";
import { invalidValue, nameSegment } from "./upstream_path.js";

export interface ProfilePatch {
  bio?: string;
  skills?: string[];
}

const WHITELIST: ReadonlyArray<keyof ProfilePatch> = ["bio", "skills"];

interface ProfileView {
  partner_id: string;
  username: string;
  display_name: string;
  availability: string;
  skills: string[];
  contact: string;
  bio: string;
  updated_at?: string;
  profile_visibility: string;
}

function invalidField(patch: Record<string, unknown>): string | undefined {
  return Object.keys(patch).find(
    (k) => !WHITELIST.includes(k as keyof ProfilePatch),
  );
}

async function fetchProfile(
  registryUrl: string,
  username: string,
  token: string,
): Promise<ProfileView | undefined> {
  const name = nameSegment(username);
  if (name === null) return undefined;
  const res = await fetch(`${registryUrl}/v1/partners/${name}/profile`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  throwIfRefused(res.status);
  if (!res.ok) return undefined;
  return (await res.json()) as ProfileView;
}

export function registerUpdateProfileRoutes(
  fastify: FastifyInstance,
  registryUrl: string,
): void {
  // GET /v1/me/profile — the read-side counterpart update_my_profile never
  // had: the model could propose/confirm a bio edit but had no deterministic
  // way to answer "what's my current bio" short of the passive identity-primer
  // system-prompt injection (ADR-0167), which is invisible whenever the
  // Partner has a custom system_prompt configured (it takes priority over
  // bio — services/registry/concierge_settings_store.go) and isn't framed as
  // an authoritative, quotable value even when present. This is a plain read,
  // scoped to the same bio/skills whitelist update_my_profile writes.
  fastify.get("/v1/me/profile", answersRefusal, async (req, reply) => {
    const current = await fetchProfile(registryUrl, req.username, req.rawToken);
    if (!current) {
      reply.code(502);
      return { status: "error", reason: "could not load current profile" };
    }
    return { bio: current.bio, skills: current.skills };
  });

  // POST /v1/concierge/proposals/profile — diffs a requested patch against the caller's
  // current profile. Never writes.
  fastify.post<{ Body: { patch?: Record<string, unknown> } }>(
    "/v1/concierge/proposals/profile",
    answersRefusal,
    async (req, reply) => {
      const patch = (req.body?.patch ?? {}) as Record<string, unknown>;
      const bad = invalidField(patch);
      if (bad) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${bad}" isn't editable via chat — only bio and skills can be changed here`,
        };
      }
      const current = await fetchProfile(
        registryUrl,
        req.username,
        req.rawToken,
      );
      if (!current) {
        reply.code(502);
        return { status: "error", reason: "could not load current profile" };
      }
      const typed = patch as ProfilePatch;
      const diff: Record<string, { from: unknown; to: unknown }> = {};
      if (typed.bio !== undefined && typed.bio !== current.bio) {
        diff.bio = { from: current.bio, to: typed.bio };
      }
      if (
        typed.skills !== undefined &&
        JSON.stringify(typed.skills) !== JSON.stringify(current.skills)
      ) {
        diff.skills = { from: current.skills, to: typed.skills };
      }
      return { diff, patch: typed };
    },
  );

  // POST /v1/concierge/proposals/profile/confirm — performs the actual write. The registry PUT
  // is a full-row replace, so availability/contact are carried over from the
  // current row untouched; only the whitelisted patch fields change.
  fastify.post<{ Body: { patch?: Record<string, unknown> } }>(
    "/v1/concierge/proposals/profile/confirm",
    answersRefusal,
    async (req, reply) => {
      const patch = (req.body?.patch ?? {}) as Record<string, unknown>;
      const bad = invalidField(patch);
      if (bad) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${bad}" isn't editable via chat — only bio and skills can be changed here`,
        };
      }
      const name = nameSegment(req.username);
      if (name === null) return invalidValue(reply, "username");
      const current = await fetchProfile(
        registryUrl,
        req.username,
        req.rawToken,
      );
      if (!current) {
        reply.code(502);
        return { status: "error", reason: "could not load current profile" };
      }
      const typed = patch as ProfilePatch;
      const res = await fetch(`${registryUrl}/v1/partners/${name}/profile`, {
        method: "PUT",
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${req.rawToken}`,
        },
        body: JSON.stringify({
          availability: current.availability,
          skills: typed.skills ?? current.skills,
          contact: current.contact,
          bio: typed.bio ?? current.bio,
        }),
      });
      reply.code(res.status);
      return await res.json();
    },
  );
}
