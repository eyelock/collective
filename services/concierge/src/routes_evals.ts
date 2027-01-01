// routes_evals.ts — what the Concierge does for the eval MCP tools (ADR-0198):
// list_eval_suites, run_evals, get_eval_run, get_skill_draft and
// save_skill_draft. The gateway and the registry decide who may do what; these
// routes call them with the caller's own sign-in.
import "./fastify-types.js"; // apply Collective request-decoration augmentation
import { answersRefusal, throwIfRefused } from "./caller_refused.js";
import { invalidValue, uuidSegment } from "./upstream_path.js";
import type { FastifyInstance } from "fastify/types/instance";
import type { FastifyReply, FastifyRequest } from "fastify";

type Diff = Record<string, { from: unknown; to: unknown }>;

interface RunPatch {
  kind?: unknown;
  id?: unknown;
  tier?: unknown;
  ignore_hints?: unknown;
  estimate_code?: unknown;
}

interface DraftPatch {
  skill_id?: unknown;
  revision?: unknown;
  name?: unknown;
  description?: unknown;
  body?: unknown;
}

const DRAFT_FIELDS = ["name", "description", "body"] as const;

const RUN_STARTED = "The eval run started. Ask me for its result.";

// A bronze run answers only when it is over, and an MCP client stops waiting
// after 60 seconds (the SDK's default). An answer it never gets reads as a
// failed start, and a second start is paid for again. So the confirm answers
// before that, and the run goes on.
const BRONZE_WAIT_MS = 45_000;

const STILL_RUNNING =
  "The bronze run started and is still running. Don't start it again: each run costs money. Ask for the newest run of this skill in a minute or two.";

const ALREADY_RUNNING =
  "A bronze run of this skill that you started is still running, so nothing was started. Ask for the newest run of this skill in a minute or two.";

interface Estimate {
  amount_usd?: number | null;
  cases?: number;
  payer?: string;
  estimate_code?: string;
  // A skill's.
  answer_model?: { vendor: string; model: string } | null;
  grading_model?: { vendor: string; model: string } | null;
  // An agent's.
  answers?: { model?: { vendor: string; model: string } | null } | null;
  grading?: { model?: { vendor: string; model: string } | null } | null;
}

interface Skill {
  name: string;
  frontmatter?: Record<string, unknown> | null;
  body: string;
  revision: string;
}

// json reads an upstream body; one that is not JSON reads as empty.
async function json(res: Response): Promise<Record<string, unknown>> {
  try {
    return ((await res.json()) ?? {}) as Record<string, unknown>;
  } catch {
    return {};
  }
}

// said is the platform's own words for a refusal, whichever field holds them. A
// server error may carry internal text, so it gets a fixed sentence.
function said(status: number, body: Record<string, unknown>): string {
  if (status < 500) {
    const words = [body.reason, body.error, body.detail, body.message].find(
      (w): w is string => typeof w === "string" && w !== "",
    );
    if (words) return words;
  }
  return `the request failed (HTTP ${status})`;
}

function refused(reply: FastifyReply, status: number, reason: string) {
  throwIfRefused(status);
  reply.code(status);
  return { status: "error", reason };
}

function describe(e: Estimate): Record<string, string> {
  const model = (m?: { vendor: string; model: string } | null) =>
    m ? `${m.vendor}/${m.model}` : undefined;
  const answers = e.answers
    ? (model(e.answers.model) ?? "the agent's own runtime")
    : (model(e.answer_model) ?? "not known");
  const grading = model(e.grading?.model) ?? model(e.grading_model);
  return {
    estimate:
      typeof e.amount_usd === "number"
        ? `$${Number(e.amount_usd.toFixed(6))} (cases: ${e.cases ?? 0})`
        : `not known (cases: ${e.cases ?? 0})`,
    models: grading
      ? `answers ${answers}, grading ${grading}`
      : `answers ${answers}`,
    billed_to:
      e.payer === "member"
        ? "you"
        : e.payer === "collective"
          ? "the collective"
          : (e.payer ?? "not known"),
  };
}

// runTarget checks a run patch and gives the path of that suite's evals.
function runTarget(
  patch: RunPatch,
): { path: string; tier?: string } | { error: string } {
  const { kind, tier, ignore_hints } = patch;
  if (kind !== "skill" && kind !== "agent") {
    return { error: 'kind must be "skill" or "agent"' };
  }
  const id = uuidSegment(patch.id);
  if (id === null) return { error: "invalid id" };
  if (kind === "agent") {
    if (tier !== undefined || ignore_hints !== undefined) {
      return { error: "tier and ignore_hints are for a skill only" };
    }
    return { path: `/v1/agents/${id}/evals` };
  }
  const wanted = tier ?? "silver";
  if (wanted !== "silver" && wanted !== "bronze") {
    return { error: 'tier must be "silver" or "bronze"' };
  }
  return { path: `/v1/skills/${id}/evals`, tier: wanted };
}

export function registerEvalRoutes(
  fastify: FastifyInstance,
  registryUrl: string,
  gatewayUrl: string,
): void {
  const auth = (req: FastifyRequest) => ({
    Authorization: `Bearer ${req.rawToken}`,
  });
  const get = (req: FastifyRequest, url: string) =>
    fetch(url, { headers: auth(req) });

  // The bronze runs this process is waiting on, by member and skill.
  const bronzeRunning = new Set<string>();
  const bronzeKey = (req: FastifyRequest, skillId: string) =>
    `${req.partnerId}:${skillId.toLowerCase()}`;

  // GET /v1/concierge/evals/suites — the suites the caller may run, one page.
  fastify.get<{ Querystring: { limit?: string; after?: string } }>(
    "/v1/concierge/evals/suites",
    answersRefusal,
    async (req, reply) => {
      const q = new URLSearchParams();
      if (req.query.limit) q.set("limit", req.query.limit);
      if (req.query.after) q.set("after", req.query.after);
      const qs = q.toString();
      const res = await get(
        req,
        `${gatewayUrl}/v1/evals/suites${qs ? `?${qs}` : ""}`,
      );
      if (!res.ok) {
        return refused(reply, res.status, said(res.status, await json(res)));
      }
      const next = res.headers
        .get("link")
        ?.match(/<[^>]*[?&]after=([^&>]+)[^>]*>;\s*rel="next"/)?.[1];
      return {
        suites: await res.json(),
        ...(next ? { nextCursor: decodeURIComponent(next) } : {}),
      };
    },
  );

  // GET the newest run, for a caller that has no run id: a bronze run that
  // outlasted the confirm gave none.
  fastify.get<{ Params: { kind: string; id: string } }>(
    "/v1/concierge/evals/runs/:kind/:id",
    answersRefusal,
    async (req, reply) => {
      const { kind } = req.params;
      if (kind !== "skill" && kind !== "agent") {
        return invalidValue(reply, "kind");
      }
      const id = uuidSegment(req.params.id);
      if (id === null) return invalidValue(reply, "id");
      // A run in progress is not recorded yet; the newest on record is older.
      if (kind === "skill" && bronzeRunning.has(bronzeKey(req, id))) {
        return { kind: "bronze", status: "running" };
      }
      const runs = `${gatewayUrl}/v1/${kind}s/${id}/evals/runs`;
      const listed = await get(req, runs);
      const list = await json(listed);
      if (!listed.ok) {
        return refused(reply, listed.status, said(listed.status, list));
      }
      const newest = Array.isArray(list)
        ? uuidSegment((list[0] as { run_id?: unknown } | undefined)?.run_id)
        : null;
      if (newest === null) return refused(reply, 404, "there is no run yet");
      const res = await get(req, `${runs}/${newest}`);
      const body = await json(res);
      if (!res.ok) return refused(reply, res.status, said(res.status, body));
      return body;
    },
  );

  // GET one run of a skill's or an agent's suite.
  fastify.get<{ Params: { kind: string; id: string; run_id: string } }>(
    "/v1/concierge/evals/runs/:kind/:id/:run_id",
    answersRefusal,
    async (req, reply) => {
      const { kind } = req.params;
      if (kind !== "skill" && kind !== "agent") {
        return invalidValue(reply, "kind");
      }
      const id = uuidSegment(req.params.id);
      const run = uuidSegment(req.params.run_id);
      if (id === null) return invalidValue(reply, "id");
      if (run === null) return invalidValue(reply, "run_id");
      const res = await get(
        req,
        `${gatewayUrl}/v1/${kind}s/${id}/evals/runs/${run}`,
      );
      const body = await json(res);
      if (!res.ok) return refused(reply, res.status, said(res.status, body));
      return body;
    },
  );

  // POST /v1/concierge/proposals/eval-run — the estimate for a run. Starts
  // nothing.
  fastify.post<{ Body: { patch?: RunPatch } }>(
    "/v1/concierge/proposals/eval-run",
    answersRefusal,
    async (req, reply) => {
      const patch = req.body?.patch ?? {};
      const target = runTarget(patch);
      if ("error" in target) return refused(reply, 400, target.error);
      const kind = patch.kind as "skill" | "agent";
      const res = await get(
        req,
        `${gatewayUrl}${target.path}/estimate${target.tier ? `?tier=${target.tier}` : ""}`,
      );
      const body = await json(res);
      if (!res.ok) return refused(reply, res.status, said(res.status, body));
      const estimate = body as Estimate;
      // The name is for the card only; without it the id stands in.
      const named = await get(
        req,
        // The record, from the path runTarget checked and built.
        `${registryUrl}${target.path.slice(0, -"/evals".length)}`,
      );
      const name = named.ok ? (await json(named)).name : undefined;
      const what = `${target.tier ? `${target.tier} ` : ""}evals of ${kind} ${
        typeof name === "string" && name !== "" ? name : String(patch.id)
      }`;
      const diff: Diff = {};
      for (const [k, v] of Object.entries({
        run: what,
        ...describe(estimate),
        ...(patch.ignore_hints === true
          ? {
              description_hints:
                "ignored: the run starts even if the description has hints",
            }
          : {}),
      })) {
        diff[k] = { from: null, to: v };
      }
      return {
        diff,
        patch: {
          kind,
          id: patch.id,
          ...(target.tier ? { tier: target.tier } : {}),
          ...(patch.ignore_hints === true ? { ignore_hints: true } : {}),
          estimate_code: estimate.estimate_code,
        },
      };
    },
  );

  // POST /v1/concierge/proposals/eval-run/confirm — starts the run, once. The
  // estimate's code goes with it, so the gateway refuses a run whose suite,
  // models or payer changed.
  fastify.post<{ Body: { patch?: RunPatch } }>(
    "/v1/concierge/proposals/eval-run/confirm",
    answersRefusal,
    async (req, reply) => {
      const patch = req.body?.patch ?? {};
      const target = runTarget(patch);
      if ("error" in target) return refused(reply, 400, target.error);
      if (typeof patch.estimate_code !== "string") {
        return refused(reply, 400, "no estimate was made for this run");
      }
      const code = patch.estimate_code;
      const start = async () => {
        const res = await fetch(
          `${gatewayUrl}${target.path}/runs${patch.ignore_hints === true ? "?bypass=1" : ""}`,
          {
            method: "POST",
            headers: { ...auth(req), "Content-Type": "application/json" },
            body: JSON.stringify({
              estimate_code: code,
              ...(target.tier ? { tier: target.tier } : {}),
            }),
          },
        );
        return { res, body: await json(res) };
      };
      let answered: Awaited<ReturnType<typeof start>>;
      if (target.tier === "bronze") {
        const key = bronzeKey(req, String(patch.id));
        if (bronzeRunning.has(key)) {
          return refused(reply, 409, ALREADY_RUNNING);
        }
        bronzeRunning.add(key);
        const run = start().finally(() => bronzeRunning.delete(key));
        let timer: NodeJS.Timeout | undefined;
        const first = await Promise.race([
          run,
          new Promise<null>((resolve) => {
            timer = setTimeout(resolve, BRONZE_WAIT_MS, null);
          }),
        ]).finally(() => clearTimeout(timer));
        if (first === null) {
          // Nobody waits for it now, so a failure can only be logged.
          run.catch((err: unknown) =>
            req.log.warn({ err }, "bronze run failed after the confirm"),
          );
          return {
            status: "ok",
            run_status: "running",
            result: { reply: STILL_RUNNING },
          };
        }
        answered = first;
      } else {
        answered = await start();
      }
      const { res, body } = answered;
      const hints = body.preflight_hints;
      if (Array.isArray(hints) && hints.length > 0) {
        return refused(
          reply,
          409,
          `The run didn't start: the description has hints: ${hints.join("; ")}. Fix the description, or propose the run again with ignore_hints.`,
        );
      }
      if (!res.ok) {
        let reason = said(res.status, body);
        if (body.estimate) {
          const now = describe(body.estimate as Estimate);
          reason += ` The new estimate: ${now.estimate}; ${now.models}; billed to ${now.billed_to}.`;
        }
        return refused(reply, res.status, reason);
      }
      // A bronze run that ended in time has its own status.
      if (target.tier === "bronze") {
        return {
          status: "ok",
          run_id: body.eval_id,
          run_status: body.status,
          detail: body.detail,
          result: {
            reply: `The eval run ${String(body.status)}.${
              typeof body.detail === "string" && body.detail !== ""
                ? ` ${body.detail}`
                : ""
            }`,
          },
        };
      }
      return {
        status: "ok",
        run_id: body.run_id,
        result: { reply: RUN_STARTED },
      };
    },
  );

  // readSkill is the skill's working copy, or the refusal to answer with.
  async function readSkill(
    req: FastifyRequest,
    id: string,
  ): Promise<{ skill: Skill } | { status: number; reason: string }> {
    const res = await get(req, `${registryUrl}/v1/skills/${id}`);
    const body = await json(res);
    if (!res.ok) {
      return { status: res.status, reason: said(res.status, body) };
    }
    return { skill: body as unknown as Skill };
  }

  const description = (s: Skill) =>
    typeof s.frontmatter?.description === "string"
      ? s.frontmatter.description
      : "";

  // GET /v1/concierge/evals/skill-draft/:id — a skill's draft and its revision.
  fastify.get<{ Params: { id: string } }>(
    "/v1/concierge/evals/skill-draft/:id",
    answersRefusal,
    async (req, reply) => {
      const id = uuidSegment(req.params.id);
      if (id === null) return invalidValue(reply, "skill_id");
      const read = await readSkill(req, id);
      if (!("skill" in read)) {
        return refused(reply, read.status, read.reason);
      }
      return {
        skill_id: req.params.id,
        name: read.skill.name,
        description: description(read.skill),
        body: read.skill.body,
        revision: read.skill.revision,
      };
    },
  );

  // proposeDraft reads the draft and checks the patch against it.
  async function proposeDraft(
    req: FastifyRequest,
    patch: DraftPatch,
  ): Promise<
    { skill: Skill; diff: Diff } | { status: number; reason: string }
  > {
    const id = uuidSegment(patch.skill_id);
    if (id === null) return { status: 400, reason: "invalid skill_id" };
    if (typeof patch.revision !== "string" || patch.revision === "") {
      return {
        status: 400,
        reason: "revision is required: read the draft with get_skill_draft",
      };
    }
    const unknown = Object.keys(patch).find(
      (k) => !["skill_id", "revision", ...DRAFT_FIELDS].includes(k),
    );
    if (unknown) {
      return {
        status: 400,
        reason: `"${unknown}" can't be saved: only name, description and body`,
      };
    }
    for (const f of DRAFT_FIELDS) {
      if (patch[f] !== undefined && typeof patch[f] !== "string") {
        return { status: 400, reason: `${f} must be text` };
      }
    }
    const read = await readSkill(req, id);
    if (!("skill" in read)) return read;
    const { skill } = read;
    if (skill.revision !== patch.revision) {
      return {
        status: 409,
        reason:
          "This skill was saved by someone else since you read it. Nothing was saved. Read the draft again and redo your change.",
      };
    }
    const now = {
      name: skill.name,
      description: description(skill),
      body: skill.body,
    };
    const diff: Diff = {};
    for (const f of DRAFT_FIELDS) {
      const to = patch[f];
      if (to !== undefined && to !== now[f]) diff[f] = { from: now[f], to };
    }
    return { skill, diff };
  }

  // POST /v1/concierge/proposals/skill-draft — what a save would change. Never
  // writes.
  fastify.post<{ Body: { patch?: DraftPatch } }>(
    "/v1/concierge/proposals/skill-draft",
    answersRefusal,
    async (req, reply) => {
      const patch = req.body?.patch ?? {};
      const proposed = await proposeDraft(req, patch);
      if (!("diff" in proposed)) {
        return refused(reply, proposed.status, proposed.reason);
      }
      return { diff: proposed.diff, patch };
    },
  );

  // POST /v1/concierge/proposals/skill-draft/confirm — saves the draft at the
  // revision it was read at. Nothing here makes it live.
  fastify.post<{ Body: { patch?: DraftPatch } }>(
    "/v1/concierge/proposals/skill-draft/confirm",
    answersRefusal,
    async (req, reply) => {
      const patch = req.body?.patch ?? {};
      const proposed = await proposeDraft(req, patch);
      if (!("diff" in proposed)) {
        return refused(reply, proposed.status, proposed.reason);
      }
      const { name, description: text, body, revision } = patch;
      const front = { ...(proposed.skill.frontmatter ?? {}) };
      if (text !== undefined) front.description = text;
      // A frontmatter that repeats the name follows a rename.
      if (name !== undefined && front.name !== undefined) front.name = name;
      const res = await fetch(
        `${registryUrl}/v1/skills/${uuidSegment(patch.skill_id)}`,
        {
          method: "PUT",
          headers: { ...auth(req), "Content-Type": "application/json" },
          body: JSON.stringify({
            revision,
            ...(name !== undefined ? { name } : {}),
            ...(text !== undefined || name !== undefined
              ? { frontmatter: front }
              : {}),
            ...(body !== undefined ? { body } : {}),
          }),
        },
      );
      const answer = await json(res);
      if (!res.ok) {
        return refused(reply, res.status, said(res.status, answer));
      }
      return {
        status: "ok",
        warnings: answer.warnings,
        result: { reply: "The draft is saved. It is not live." },
      };
    },
  );
}
