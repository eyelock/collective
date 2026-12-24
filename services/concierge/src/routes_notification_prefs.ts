// routes_notification_prefs.ts — #567 (ADR-0170 candidate backlog): the
// propose/confirm backing for the set_notification_prefs MCP tool. Mirrors
// routes_workspace_defaults.ts's shape exactly — this is the only place in
// the Concierge that calls the registry's generic partner-preferences
// endpoints (services/registry/preferences.go, ADR-0080) for this feature,
// so the model never talks to the registry directly and RBAC/tenant scoping
// stay the enforcement path (ADR-0031).
//
// Scoping decision (see PR body for the full rationale): the only field
// exposed via chat is a single global digest-cadence knob
// (digest_frequency: realtime | daily | off), stored under the registry's
// existing generic preferences key/value store as
// "notifications.digest_frequency" (added as a new prefSpecs entry in
// services/registry/preferences.go, same shape as PR #513's
// forum.{id}.notifications key). Per-channel/per-forum muting already has
// its own key family from #365 (issue #365, PR #513) — this tool
// deliberately does NOT duplicate that; it only covers the cadence knob the
// issue's "change digest cadence" phrasing calls out.
//
// A partner's own preferences are always scoped by their own username
// (the registry's GET/PUT /v1/me/preferences enforces
// self-only access itself — see preferences.go's requireCaller check), so no
// extra "resolve my identity" lookup is needed beyond the caller's own
// JWT-verified username.
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import { answersRefusal, throwIfRefused } from "./caller_refused.js";
import type { FastifyInstance } from "fastify/types/instance";

export interface NotificationPrefsPatch {
  digest_frequency?: string;
}

const WHITELIST: ReadonlyArray<keyof NotificationPrefsPatch> = [
  "digest_frequency",
];

// Mirrors registry's isDigestFrequency validator (services/registry/preferences.go).
const VALID_DIGEST_FREQUENCIES = new Set(["realtime", "daily", "off"]);

// PREF_KEY is the registry's internal preference key this tool's one field
// maps to — kept separate from the chat-facing field name so the tool
// contract stays a clean "digest_frequency" while the storage layer keeps
// its "notifications." namespace convention (matching forum.{id}.notifications).
const PREF_KEY = "notifications.digest_frequency";

// DEFAULT_DIGEST_FREQUENCY is what an unset preference means — "realtime",
// the behaviour every Partner already has today (every notification lands
// as it happens), so an unconfigured account's chat answer matches reality.
const DEFAULT_DIGEST_FREQUENCY = "realtime";

interface PreferencesView {
  preferences?: Record<string, unknown>;
}

function invalidField(patch: Record<string, unknown>): string | undefined {
  return Object.keys(patch).find(
    (k) => !WHITELIST.includes(k as keyof NotificationPrefsPatch),
  );
}

function invalidDigestFrequency(
  patch: NotificationPrefsPatch,
): string | undefined {
  if (
    patch.digest_frequency !== undefined &&
    !VALID_DIGEST_FREQUENCIES.has(patch.digest_frequency)
  ) {
    return patch.digest_frequency;
  }
  return undefined;
}

async function fetchPreferences(
  registryUrl: string,
  username: string,
  token: string,
): Promise<PreferencesView | undefined> {
  const res = await fetch(`${registryUrl}/v1/me/preferences`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  throwIfRefused(res.status);
  if (!res.ok) return undefined;
  return (await res.json()) as PreferencesView;
}

function currentDigestFrequency(current: PreferencesView): string {
  const raw = current.preferences?.[PREF_KEY];
  return typeof raw === "string" ? raw : DEFAULT_DIGEST_FREQUENCY;
}

export function registerNotificationPrefsRoutes(
  fastify: FastifyInstance,
  registryUrl: string,
): void {
  // GET /v1/me/notification-prefs — the read-side counterpart
  // set_notification_prefs needs so the model has a deterministic way to
  // answer "what's my digest frequency" (mirrors my_workspace_defaults /
  // my_profile's read/write asymmetry closure for this feature).
  fastify.get(
    "/v1/me/notification-prefs",
    answersRefusal,
    async (req, reply) => {
      const current = await fetchPreferences(
        registryUrl,
        req.username,
        req.rawToken,
      );
      if (!current) {
        reply.code(502);
        return {
          status: "error",
          reason: "could not load current preferences",
        };
      }
      return { digest_frequency: currentDigestFrequency(current) };
    },
  );

  // POST /v1/concierge/proposals/notification-prefs — diffs a requested patch against
  // the caller's current preference. Never writes.
  fastify.post<{ Body: { patch?: Record<string, unknown> } }>(
    "/v1/concierge/proposals/notification-prefs",
    answersRefusal,
    async (req, reply) => {
      const patch = (req.body?.patch ?? {}) as Record<string, unknown>;
      const bad = invalidField(patch);
      if (bad) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${bad}" isn't editable via chat — only digest_frequency can be changed here`,
        };
      }
      const typed = patch as NotificationPrefsPatch;
      const badValue = invalidDigestFrequency(typed);
      if (badValue !== undefined) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${badValue}" isn't a valid digest_frequency — must be one of realtime, daily, off`,
        };
      }
      const current = await fetchPreferences(
        registryUrl,
        req.username,
        req.rawToken,
      );
      if (!current) {
        reply.code(502);
        return {
          status: "error",
          reason: "could not load current preferences",
        };
      }
      const diff: Record<string, { from: unknown; to: unknown }> = {};
      const currentValue = currentDigestFrequency(current);
      if (
        typed.digest_frequency !== undefined &&
        typed.digest_frequency !== currentValue
      ) {
        diff.digest_frequency = {
          from: currentValue,
          to: typed.digest_frequency,
        };
      }
      return { diff, patch: typed };
    },
  );

  // POST /v1/concierge/proposals/notification-prefs/confirm — performs the actual PUT. The
  // registry preferences PUT is a batch upsert, so only the whitelisted
  // digest_frequency key is ever sent — no other preference the Partner has
  // stored is touched.
  fastify.post<{ Body: { patch?: Record<string, unknown> } }>(
    "/v1/concierge/proposals/notification-prefs/confirm",
    async (req, reply) => {
      const patch = (req.body?.patch ?? {}) as Record<string, unknown>;
      const bad = invalidField(patch);
      if (bad) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${bad}" isn't editable via chat — only digest_frequency can be changed here`,
        };
      }
      const typed = patch as NotificationPrefsPatch;
      const badValue = invalidDigestFrequency(typed);
      if (badValue !== undefined) {
        reply.code(400);
        return {
          status: "error",
          reason: `"${badValue}" isn't a valid digest_frequency — must be one of realtime, daily, off`,
        };
      }
      if (typed.digest_frequency === undefined) {
        return { status: "ok" };
      }
      const res = await fetch(`${registryUrl}/v1/me/preferences`, {
        method: "PUT",
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${req.rawToken}`,
        },
        body: JSON.stringify({
          preferences: { [PREF_KEY]: typed.digest_frequency },
        }),
      });
      reply.code(res.status);
      return await res.json();
    },
  );
}
