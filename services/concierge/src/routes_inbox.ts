// routes_inbox.ts — inbox, questions, notifications, and approval-interactions routes.
// Registered on the fastify instance by index.ts via registerInboxRoutes().
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import type { FastifyInstance } from "fastify/types/instance";
import { invalidValue, uuidSegment } from "./upstream_path.js";

interface AnswerBody {
  answer: string;
}

export function registerInboxRoutes(
  fastify: FastifyInstance,
  gatewayUrl: string,
): void {
  // ── Inbox / questions -------------------------------------------------------

  fastify.get("/v1/inbox", async (req, reply) => {
    const upstream = await fetch(`${gatewayUrl}/v1/inbox`, {
      headers: { Authorization: `Bearer ${req.rawToken}` },
    });
    reply.code(upstream.status);
    return await upstream.json();
  });

  // Pending interactions awaiting the Partner's approval (ADR-0054).
  fastify.get("/v1/interactions", async (req, reply) => {
    const upstream = await fetch(`${gatewayUrl}/v1/interactions`, {
      headers: { Authorization: `Bearer ${req.rawToken}` },
    });
    reply.code(upstream.status);
    return await upstream.json();
  });

  // Agent-handled asks the caller can see afterward, both as owner and as asker
  // (ADR-0074 — the identity moment). Read-only projection over interactions;
  // the gateway scopes the list to the caller.
  fastify.get("/v1/me/interactions", async (req, reply) => {
    const upstream = await fetch(`${gatewayUrl}/v1/me/interactions`, {
      headers: { Authorization: `Bearer ${req.rawToken}` },
    });
    reply.code(upstream.status);
    return await upstream.json();
  });

  // One agent-handled ask, guarded to the owner or the asker (404 otherwise).
  fastify.get<{ Params: { id: string } }>(
    "/v1/interactions/:id",
    async (req, reply) => {
      const id = uuidSegment(req.params.id);
      if (id === null) return invalidValue(reply, "interaction_id");
      const upstream = await fetch(`${gatewayUrl}/v1/interactions/${id}`, {
        headers: { Authorization: `Bearer ${req.rawToken}` },
      });
      reply.code(upstream.status);
      return await upstream.json();
    },
  );

  // Recognition signals (Phase 3 #5 — FR52).
  fastify.get("/v1/me/recognition", async (req, reply) => {
    const upstream = await fetch(`${gatewayUrl}/v1/me/recognition`, {
      headers: { Authorization: `Bearer ${req.rawToken}` },
    });
    reply.code(upstream.status);
    return await upstream.json();
  });

  fastify.get<{ Params: { id: string } }>(
    "/v1/questions/:id",
    async (req, reply) => {
      const id = uuidSegment(req.params.id);
      if (id === null) return invalidValue(reply, "question_id");
      const upstream = await fetch(`${gatewayUrl}/v1/questions/${id}`, {
        headers: { Authorization: `Bearer ${req.rawToken}` },
      });
      reply.code(upstream.status);
      return await upstream.json();
    },
  );

  fastify.post<{ Params: { id: string }; Body: AnswerBody }>(
    "/v1/questions/:id/answers",
    async (req, reply) => {
      const id = uuidSegment(req.params.id);
      if (id === null) return invalidValue(reply, "question_id");
      const upstream = await fetch(`${gatewayUrl}/v1/questions/${id}/answers`, {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${req.rawToken}`,
        },
        body: JSON.stringify({
          answer: req.body?.answer ?? "",
        }),
      });
      reply.code(upstream.status);
      return await upstream.json();
    },
  );

  // ── Notifications -----------------------------------------------------------

  fastify.get<{ Querystring: { include_seen?: string } }>(
    "/v1/notifications",
    async (req, reply) => {
      const qs = req.query.include_seen === "true" ? "?include_seen=true" : "";
      const upstream = await fetch(`${gatewayUrl}/v1/notifications${qs}`, {
        headers: { Authorization: `Bearer ${req.rawToken}` },
      });
      reply.code(upstream.status);
      return await upstream.json();
    },
  );

  fastify.post<{ Params: { id: string } }>(
    "/v1/notifications/:id/seen",
    async (req, reply) => {
      const id = uuidSegment(req.params.id);
      if (id === null) return invalidValue(reply, "notification_id");
      const upstream = await fetch(
        `${gatewayUrl}/v1/notifications/${id}/seen`,
        {
          method: "POST",
          headers: { Authorization: `Bearer ${req.rawToken}` },
        },
      );
      reply.code(upstream.status);
      return await upstream.json();
    },
  );

  fastify.put("/v1/notifications/seen", async (req, reply) => {
    const upstream = await fetch(`${gatewayUrl}/v1/notifications/seen`, {
      method: "PUT",
      headers: { Authorization: `Bearer ${req.rawToken}` },
    });
    reply.code(upstream.status);
    return await upstream.json();
  });
}
