// routes_forums.ts — discussion-forum proxy routes (FR51).
// Registered on the fastify instance by index.ts via registerForumRoutes().
// RBAC-gated forum admin (create / Slack-bind) lives in the registry and is
// not proxied here — those calls go directly to the registry from the web UI.
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import type { FastifyInstance } from "fastify/types/instance";
import { invalidValue, uuidSegment } from "./upstream_path.js";

interface StartDiscussionBody {
  topic: string;
  text: string;
}

interface PostMessageBody {
  text: string;
}

export function registerForumRoutes(
  fastify: FastifyInstance,
  gatewayUrl: string,
): void {
  fastify.get("/v1/forums", async (req, reply) => {
    const upstream = await fetch(`${gatewayUrl}/v1/forums`, {
      headers: { Authorization: `Bearer ${req.rawToken}` },
    });
    reply.code(upstream.status);
    return await upstream.json();
  });

  fastify.get<{ Params: { id: string } }>(
    "/v1/forums/:id",
    async (req, reply) => {
      const id = uuidSegment(req.params.id);
      if (id === null) return invalidValue(reply, "forum_id");
      const upstream = await fetch(`${gatewayUrl}/v1/forums/${id}`, {
        headers: { Authorization: `Bearer ${req.rawToken}` },
      });
      reply.code(upstream.status);
      return await upstream.json();
    },
  );

  fastify.post<{ Params: { id: string }; Body: StartDiscussionBody }>(
    "/v1/forums/:id/discussions",
    async (req, reply) => {
      const id = uuidSegment(req.params.id);
      if (id === null) return invalidValue(reply, "forum_id");
      const upstream = await fetch(
        `${gatewayUrl}/v1/forums/${id}/discussions`,
        {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            Authorization: `Bearer ${req.rawToken}`,
          },
          body: JSON.stringify({
            topic: req.body?.topic ?? "",
            text: req.body?.text ?? "",
          }),
        },
      );
      reply.code(upstream.status);
      return await upstream.json();
    },
  );

  fastify.get<{ Params: { id: string } }>(
    "/v1/discussions/:id",
    async (req, reply) => {
      const id = uuidSegment(req.params.id);
      if (id === null) return invalidValue(reply, "discussion_id");
      const upstream = await fetch(`${gatewayUrl}/v1/discussions/${id}`, {
        headers: { Authorization: `Bearer ${req.rawToken}` },
      });
      reply.code(upstream.status);
      return await upstream.json();
    },
  );

  fastify.post<{ Params: { id: string }; Body: PostMessageBody }>(
    "/v1/discussions/:id/messages",
    async (req, reply) => {
      const id = uuidSegment(req.params.id);
      if (id === null) return invalidValue(reply, "discussion_id");
      const upstream = await fetch(
        `${gatewayUrl}/v1/discussions/${id}/messages`,
        {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            Authorization: `Bearer ${req.rawToken}`,
          },
          body: JSON.stringify({ text: req.body?.text ?? "" }),
        },
      );
      reply.code(upstream.status);
      return await upstream.json();
    },
  );
}
