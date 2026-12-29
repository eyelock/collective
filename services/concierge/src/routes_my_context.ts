// routes_my_context.ts — ADR-0167: the caller's live-state summary/drill-down,
// aggregated behind one concierge endpoint so the my_context MCP tool never
// talks to registry/gateway directly (ADR-0031: RBAC + tenant scoping stay
// enforced in one place). Registered on the fastify instance by index.ts.
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import {
  answersRefusal,
  CallerRefused,
  throwIfRefused,
} from "./caller_refused.js";
import type { FastifyInstance } from "fastify/types/instance";

export type MyContextArea = "projects" | "tasks" | "reviews" | "consultancies";

const VALID_AREAS: MyContextArea[] = [
  "projects",
  "tasks",
  "reviews",
  "consultancies",
];

// fetchJSON is a small best-effort GET — a failed upstream returns undefined,
// which makes that one area unavailable rather than failing the whole summary.
// A refusal (401/503) is the exception: it is about the caller, so it stops the
// call.
async function fetchJSON(
  url: string,
  token: string,
): Promise<Record<string, unknown> | unknown[] | undefined> {
  try {
    const res = await fetch(url, {
      headers: { Authorization: `Bearer ${token}` },
    });
    throwIfRefused(res.status);
    if (!res.ok) return undefined;
    return await res.json();
  } catch (err) {
    if (err instanceof CallerRefused) throw err;
    return undefined;
  }
}

function asArray(body: unknown, key?: string): unknown[] {
  if (Array.isArray(body)) return body;
  if (key && body && typeof body === "object") {
    const v = (body as Record<string, unknown>)[key];
    if (Array.isArray(v)) return v;
  }
  return [];
}

async function fetchProjects(
  registryUrl: string,
  token: string,
): Promise<unknown[] | undefined> {
  const body = await fetchJSON(`${registryUrl}/v1/projects`, token);
  return body === undefined ? undefined : asArray(body, "projects");
}

async function fetchTasks(
  gatewayUrl: string,
  token: string,
): Promise<unknown[] | undefined> {
  const body = await fetchJSON(`${gatewayUrl}/v1/tickets`, token);
  return body === undefined ? undefined : asArray(body);
}

async function fetchReviews(
  gatewayUrl: string,
  token: string,
): Promise<unknown[] | undefined> {
  const body = await fetchJSON(`${gatewayUrl}/v1/reviews?status=open`, token);
  return body === undefined ? undefined : asArray(body, "threads");
}

async function fetchConsultancies(
  gatewayUrl: string,
  token: string,
): Promise<unknown[] | undefined> {
  const body = await fetchJSON(
    `${gatewayUrl}/v1/consultancies?status=accepted`,
    token,
  );
  return body === undefined ? undefined : asArray(body, "engagements");
}

// fetchCacheTTL resolves the Partner's own my_context cache TTL (ADR-0167
// §3) so the collective-mcp-side cache (which calls this endpoint on a
// miss) knows how long to hold the result — defaults to 600s on any failure
// so a lookup hiccup degrades to the standard default, never to "no cache".
async function fetchCacheTTL(
  registryUrl: string,
  token: string,
): Promise<number> {
  const body = await fetchJSON(
    `${registryUrl}/v1/me/concierge-settings`,
    token,
  );
  const ttl = (body as { context_cache_ttl_seconds?: number })
    ?.context_cache_ttl_seconds;
  return typeof ttl === "number" && ttl > 0 ? ttl : 600;
}

export function registerMyContextRoutes(
  fastify: FastifyInstance,
  registryUrl: string,
  gatewayUrl: string,
): void {
  // GET /v1/me/context           → cheap cross-area summary (counts only)
  // GET /v1/me/context?area=X    → full detail for one area
  fastify.get<{ Querystring: { area?: string } }>(
    "/v1/me/context",
    answersRefusal,
    async (req, reply) => {
      const requested = req.query.area;
      // area is the list's own value, so no request text reaches the call or
      // the reply below.
      const area = VALID_AREAS.find((a) => a === requested);
      if (requested !== undefined && area === undefined) {
        reply.code(400);
        return {
          status: "error",
          reason: `area must be one of: ${VALID_AREAS.join(", ")}`,
        };
      }
      const token = req.rawToken;
      const fetchers: Record<
        MyContextArea,
        () => Promise<unknown[] | undefined>
      > = {
        projects: () => fetchProjects(registryUrl, token),
        tasks: () => fetchTasks(gatewayUrl, token),
        reviews: () => fetchReviews(gatewayUrl, token),
        consultancies: () => fetchConsultancies(gatewayUrl, token),
      };
      // context_cache_ttl_seconds rides along on a complete answer so the
      // collective-mcp-side cache (the actual long-running holder of this
      // data, ADR-0167 §3) knows the Partner's configured TTL without a
      // second round-trip — it's stripped before the MCP tool returns the
      // result to the model. An answer with a failed area carries none, so
      // the adapter does not keep a short outage for that long.
      const ttl = await fetchCacheTTL(registryUrl, token);

      if (area !== undefined) {
        const items = await fetchers[area]();
        if (items === undefined) {
          reply.code(502);
          return {
            status: "error",
            reason: `${area} could not be read; try again shortly`,
          };
        }
        return { area, [area]: items, context_cache_ttl_seconds: ttl };
      }

      // No area — the cheap summary pass (ADR-0167 §2): counts only, not
      // full records, fanned out to whichever service owns each area.
      const [projects, tasks, reviews, consultancies] = await Promise.all(
        VALID_AREAS.map((a) => fetchers[a]()),
      );
      const unavailable = VALID_AREAS.filter(
        (_, i) => [projects, tasks, reviews, consultancies][i] === undefined,
      );
      // A failed area's count is undefined, which leaves it out of the JSON.
      return {
        projects: projects?.length,
        tasks_open: tasks?.filter(
          (t) => (t as { status?: string })?.status !== "done",
        ).length,
        reviews_open: reviews?.length,
        consultancies_active: consultancies?.length,
        ...(unavailable.length > 0
          ? { unavailable }
          : { context_cache_ttl_seconds: ttl }),
      };
    },
  );
}
