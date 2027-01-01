// The eval tools (ADR-0198): list suites, run them, read a run, and read and
// save a skill's draft. No tool makes a draft live, and no tool changes a
// suite.
import type { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { z } from "zod";
import { readJson } from "./http.js";
import { pathId } from "./ids.js";
import { ProposalStore } from "./proposal_tokens.js";
import { fail, ok, respond, type ToolResult } from "./result.js";

// EvalsOpts is given by the long-running collective-mcp process, so a token
// survives across the MCP sessions it serves a Partner's chat through.
export interface EvalsOpts {
  partnerId: string;
  store: ProposalStore;
}

type Failed = (tool: string, err: unknown) => ToolResult;

interface Confirmable {
  patch?: Record<string, unknown>;
  confirm_token?: string;
  discard_token?: string;
}

const kind = z.enum(["skill", "agent"]);

export function registerEvalTools(
  server: McpServer,
  token: string,
  conciergeUrl: string,
  opts: EvalsOpts | undefined,
  failed: Failed,
): void {
  const base = conciergeUrl.replace(/\/$/, "");
  const auth = { Authorization: `Bearer ${token}` };
  const store = opts?.store ?? new ProposalStore();
  const partnerId = opts?.partnerId ?? "";

  async function read(
    tool: string,
    url: () => string,
    render: (body: unknown) => ToolResult = ok,
  ): Promise<ToolResult> {
    try {
      const r = await fetch(url(), { headers: auth });
      return respond(r, await readJson(r), render);
    } catch (err) {
      return failed(tool, err);
    }
  }

  async function post(
    url: string,
    patch: Record<string, unknown>,
  ): Promise<{ r: Response; body: unknown }> {
    const r = await fetch(url, {
      method: "POST",
      headers: { ...auth, "Content-Type": "application/json" },
      body: JSON.stringify({ patch }),
    });
    return { r, body: await readJson(r) };
  }

  // twoCalls is propose (patch), then confirm (confirm_token). A token is
  // scoped to its tool, so one tool's proposal can't be confirmed as another's.
  async function twoCalls(
    tool: string,
    path: string,
    { patch, confirm_token, discard_token }: Confirmable,
  ): Promise<ToolResult> {
    const owner = `${tool}:${partnerId}`;
    try {
      if (discard_token) {
        store.consume(discard_token, owner);
        return ok({ discarded: true });
      }
      if (confirm_token) {
        const pending = store.consume(confirm_token, owner);
        if (!pending) {
          return fail(
            "confirm_token not found or expired — propose the change again",
          );
        }
        const { r, body } = await post(`${base}${path}/confirm`, pending);
        return respond(r, body);
      }
      if (!patch)
        return fail("pass a patch, a confirm_token or a discard_token");
      const { r, body } = await post(`${base}${path}`, patch);
      return respond(r, body, (b) => {
        const proposed = b as {
          diff: unknown;
          patch: Record<string, unknown>;
        };
        return ok({
          diff: proposed.diff,
          confirm_token: store.issue(owner, proposed.patch),
        });
      });
    } catch (err) {
      return failed(tool, err);
    }
  }

  const confirmable = {
    confirm_token: z
      .string()
      .optional()
      .describe(
        "the token of a prior propose call — pass it alone to carry it out",
      ),
    discard_token: z
      .string()
      .optional()
      .describe(
        "the token of a prior propose call — pass it alone to drop the proposal",
      ),
  };

  server.registerTool(
    "list_eval_suites",
    {
      title: "List Eval Suites",
      description:
        "The skills and agents that have evals and whose evals the Partner may run, each with its newest run. Paginated with limit and cursor.",
      inputSchema: {
        cursor: z.string().optional(),
        limit: z.number().int().min(1).max(100).optional(),
      },
    },
    async ({ cursor, limit }: { cursor?: string; limit?: number }) => {
      const q = new URLSearchParams();
      if (cursor) q.set("after", cursor);
      if (limit) q.set("limit", String(limit));
      const qs = q.toString();
      return read(
        "list_eval_suites",
        () => `${base}/v1/concierge/evals/suites${qs ? `?${qs}` : ""}`,
      );
    },
  );

  server.registerTool(
    "run_evals",
    {
      title: "Run Evals",
      description:
        'Run the saved evals of a skill or an agent. It costs money and takes two calls. Call with a patch of {kind: "skill"|"agent", id} to get the models, the estimate and who pays: this starts nothing. For a skill the patch may add tier ("silver" by default, or "bronze") and ignore_hints. Call again with confirm_token alone to start the run; it is refused, with the new estimate, if the suite, a model or who pays has changed. A bronze run still going after 45 seconds answers with run_status "running" and no run_id: do not start it again, read it with get_eval_run without run_id. A skill run tests its draft; an agent run tests what is live.',
      inputSchema: {
        patch: z
          .record(z.string(), z.unknown())
          .optional()
          .describe('e.g. {kind: "skill", id: "<uuid>"}'),
        ...confirmable,
      },
    },
    async (args: Confirmable) =>
      twoCalls("run_evals", "/v1/concierge/proposals/eval-run", args),
  );

  server.registerTool(
    "get_eval_run",
    {
      title: "Get Eval Run",
      description:
        "The state of one eval run and, once it has finished, each failed case with its reason and the actual cost. Without run_id it reads the newest run of that skill or agent, and says so if a bronze run started here is still running.",
      inputSchema: {
        kind,
        id: z.string(),
        run_id: z.string().optional(),
      },
    },
    async (args: { kind: "skill" | "agent"; id: string; run_id?: string }) =>
      read(
        "get_eval_run",
        () =>
          `${base}/v1/concierge/evals/runs/${args.kind}/${pathId("id", args.id)}${
            args.run_id === undefined
              ? ""
              : `/${pathId("run_id", args.run_id)}`
          }`,
        // Only a case that failed carries a reason.
        (body) => {
          const run = body as { cases?: Array<{ reason?: string }> };
          if (!Array.isArray(run.cases)) return ok(run);
          const { cases, ...rest } = run;
          return ok({
            ...rest,
            cases_total: cases.length,
            failed_cases: cases.filter((c) => c.reason),
          });
        },
      ),
  );

  server.registerTool(
    "get_skill_draft",
    {
      title: "Get Skill Draft",
      description:
        "A skill's draft (name, description and text) and its revision, which save_skill_draft needs.",
      inputSchema: { skill_id: z.string() },
    },
    async ({ skill_id }: { skill_id: string }) =>
      read(
        "get_skill_draft",
        () =>
          `${base}/v1/concierge/evals/skill-draft/${pathId("skill_id", skill_id)}`,
      ),
  );

  server.registerTool(
    "save_skill_draft",
    {
      title: "Save Skill Draft",
      description:
        "Change a skill's draft. It takes two calls and never makes the draft live. Call with a patch of {skill_id, revision, name?, description?, body?} to see what changes: this saves nothing. Call again with confirm_token alone to save. The save is refused, and nothing is lost, if someone else saved since the revision was read.",
      inputSchema: {
        patch: z
          .record(z.string(), z.unknown())
          .optional()
          .describe(
            'e.g. {skill_id: "<uuid>", revision: "<from get_skill_draft>", body: "…"}',
          ),
        ...confirmable,
      },
    },
    async (args: Confirmable) =>
      twoCalls("save_skill_draft", "/v1/concierge/proposals/skill-draft", args),
  );
}
