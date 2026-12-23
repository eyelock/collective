// routes_usage.ts — #573 (ADR-0170 candidate backlog): read-only usage/spend
// lookup for the my_usage MCP tool. No propose/confirm — this is the
// "simplest possible addition" row the backlog table calls out, so unlike
// update_my_profile/set_notification_prefs/set_workspace_defaults there is
// nothing to write and nothing to confirm.
//
// This route is a thin proxy to the gateway's GET /v1/me/usage
// (services/gateway/handlers_usage.go), which itself reuses the existing
// GatherUsage gather (services/gateway/data_export_store.go) the GDPR export
// worker already assembles — no new usage-aggregation SQL anywhere in this
// slice. GatherUsage always scopes to the caller's own (collective_id,
// caller_partner), taken from the verified JWT server-side — there is no
// partner-filter parameter on this route or the gateway handler behind it,
// so my_usage can only ever return the caller's own data, never another
// Partner's (unlike the meter's GET /v1/usage, which accepts an arbitrary
// ?partner= filter and is meant for admin/analytics surfaces, not
// self-service chat).
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import type { FastifyInstance } from "fastify/types/instance";

export function registerUsageRoutes(
  fastify: FastifyInstance,
  gatewayUrl: string,
): void {
  const base = gatewayUrl.replace(/\/$/, "");

  // GET /v1/me/usage → the caller's own daily usage aggregates + LLM spend.
  fastify.get("/v1/me/usage", async (req, reply) => {
    const token = req.rawToken;
    try {
      const res = await fetch(`${base}/v1/me/usage`, {
        headers: { Authorization: `Bearer ${token}` },
      });
      const body = await res.json().catch(() => ({}));
      reply.code(res.status);
      return body;
    } catch (err) {
      reply.code(502);
      return { status: "error", reason: String(err) };
    }
  });
}
