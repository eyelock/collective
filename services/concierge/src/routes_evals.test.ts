import { describe, it, expect, vi, afterEach } from "vitest";
import Fastify from "fastify";
import { registerEvalRoutes } from "./routes_evals.js";

const REGISTRY = "http://registry";
const GATEWAY = "http://gateway";
const ID = "11111111-1111-1111-1111-111111111111";

function buildApp() {
  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = "tok";
  });
  registerEvalRoutes(app, REGISTRY, GATEWAY);
  return app;
}

type Answer = [number, unknown, Record<string, string>?];

// upstream answers each "METHOD url" and records what was sent.
function upstream(answers: Record<string, Answer>) {
  const calls: { key: string; body?: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      const key = `${init?.method ?? "GET"} ${url}`;
      calls.push({
        key,
        body: init?.body ? JSON.parse(init.body as string) : undefined,
      });
      const [status, body, headers] = answers[key] ?? [404, {}];
      return {
        ok: status < 300,
        status,
        headers: { get: (h: string) => headers?.[h.toLowerCase()] ?? null },
        json: async () => body,
      };
    }),
  );
  return calls;
}

const post = (url: string, patch: unknown) =>
  buildApp().inject({ method: "POST", url, payload: { patch } as object });

afterEach(() => vi.unstubAllGlobals());

const ESTIMATE = {
  amount_usd: 0.0123,
  cases: 3,
  payer: "member",
  estimate_code: "abc",
  answer_model: { vendor: "v", model: "m" },
  grading_model: { vendor: "v", model: "m" },
};

describe("eval run", () => {
  const url = "/v1/concierge/proposals/eval-run";
  const estimate = `GET ${GATEWAY}/v1/skills/${ID}/evals/estimate?tier=silver`;
  const start = `POST ${GATEWAY}/v1/skills/${ID}/evals/runs`;

  it("proposes from the estimate and starts nothing", async () => {
    const calls = upstream({
      [estimate]: [200, ESTIMATE],
      [`GET ${REGISTRY}/v1/skills/${ID}`]: [200, { name: "tidy" }],
    });
    const res = await post(url, { kind: "skill", id: ID });
    expect(res.statusCode).toBe(200);
    expect(res.json().patch).toEqual({
      kind: "skill",
      id: ID,
      tier: "silver",
      estimate_code: "abc",
    });
    expect(res.json().diff).toEqual({
      run: { from: null, to: "silver evals of skill tidy" },
      estimate: { from: null, to: "$0.0123 (cases: 3)" },
      models: { from: null, to: "answers v/m, grading v/m" },
      billed_to: { from: null, to: "you" },
    });
    expect(calls.every((c) => c.key.startsWith("GET "))).toBe(true);
  });

  it("starts once, with the estimate's code", async () => {
    const calls = upstream({ [start]: [202, { run_id: "r1" }] });
    const res = await post(`${url}/confirm`, {
      kind: "skill",
      id: ID,
      tier: "silver",
      estimate_code: "abc",
    });
    expect(res.json()).toMatchObject({ status: "ok", run_id: "r1" });
    expect(calls).toEqual([
      { key: start, body: { estimate_code: "abc", tier: "silver" } },
    ]);
  });

  it("refuses with the new estimate when something changed", async () => {
    upstream({
      [start]: [
        409,
        { error: "The run didn't start.", estimate: { ...ESTIMATE, cases: 4 } },
      ],
    });
    const res = await post(`${url}/confirm`, {
      kind: "skill",
      id: ID,
      estimate_code: "old",
    });
    expect(res.statusCode).toBe(409);
    expect(res.json().reason).toBe(
      "The run didn't start. The new estimate: $0.0123 (cases: 4); answers v/m, grading v/m; billed to you.",
    );
  });

  it("gives the description hints as the reason", async () => {
    upstream({ [start]: [400, { preflight_hints: ["say when to use it"] }] });
    const res = await post(`${url}/confirm`, {
      kind: "skill",
      id: ID,
      estimate_code: "abc",
    });
    expect(res.json().reason).toContain("say when to use it");
  });

  it("reports a bronze run's own status", async () => {
    upstream({
      [start]: [200, { status: "failed", detail: "no spec", eval_id: "e1" }],
    });
    const res = await post(`${url}/confirm`, {
      kind: "skill",
      id: ID,
      tier: "bronze",
      estimate_code: "abc",
    });
    expect(res.json()).toMatchObject({
      status: "ok",
      run_id: "e1",
      run_status: "failed",
    });
  });

  it.each([
    [{ kind: "suite", id: ID }],
    [{ kind: "skill", id: "../x" }],
    [{ kind: "skill", id: ID, tier: "gold" }],
    [{ kind: "agent", id: ID, tier: "silver" }],
  ])("refuses %o and calls nothing", async (patch) => {
    const calls = upstream({});
    expect((await post(url, patch)).statusCode).toBe(400);
    expect(calls).toEqual([]);
  });
});

describe("skill draft", () => {
  const url = "/v1/concierge/proposals/skill-draft";
  const read = `GET ${REGISTRY}/v1/skills/${ID}`;
  const save = `PUT ${REGISTRY}/v1/skills/${ID}`;
  const skill = {
    name: "tidy",
    frontmatter: { name: "tidy", description: "old", license: "MIT" },
    body: "one",
    revision: "r1",
  };

  it("reads the draft with its revision", async () => {
    upstream({ [read]: [200, skill] });
    const res = await buildApp().inject({
      method: "GET",
      url: `/v1/concierge/evals/skill-draft/${ID}`,
    });
    expect(res.json()).toEqual({
      skill_id: ID,
      name: "tidy",
      description: "old",
      body: "one",
      revision: "r1",
    });
  });

  it("shows what changes and saves nothing", async () => {
    const calls = upstream({ [read]: [200, skill] });
    const res = await post(url, {
      skill_id: ID,
      revision: "r1",
      name: "tidy",
      body: "two",
    });
    expect(res.json().diff).toEqual({ body: { from: "one", to: "two" } });
    expect(calls.map((c) => c.key)).toEqual([read]);
  });

  it("saves at the revision read and keeps the other frontmatter", async () => {
    const calls = upstream({
      [read]: [200, skill],
      [save]: [200, { status: "ok", warnings: [] }],
    });
    const res = await post(`${url}/confirm`, {
      skill_id: ID,
      revision: "r1",
      name: "neat",
      description: "new",
    });
    expect(res.json().status).toBe("ok");
    expect(calls[1]).toEqual({
      key: save,
      body: {
        revision: "r1",
        name: "neat",
        frontmatter: { name: "neat", description: "new", license: "MIT" },
      },
    });
  });

  it.each(["", "/confirm"])(
    "refuses a stale revision and writes nothing (%s)",
    async (step) => {
      const calls = upstream({ [read]: [200, { ...skill, revision: "r2" }] });
      const res = await post(`${url}${step}`, {
        skill_id: ID,
        revision: "r1",
        body: "two",
      });
      expect(res.statusCode).toBe(409);
      expect(res.json().reason).toContain("Nothing was saved");
      expect(calls.map((c) => c.key)).toEqual([read]);
    },
  );

  it("passes on the registry's refusal of the save", async () => {
    upstream({
      [read]: [200, skill],
      [save]: [409, { status: "stale", reason: "saved by someone else" }],
    });
    const res = await post(`${url}/confirm`, {
      skill_id: ID,
      revision: "r1",
      body: "two",
    });
    expect(res.statusCode).toBe(409);
    expect(res.json().reason).toBe("saved by someone else");
  });

  it.each([
    [{ skill_id: ID, revision: "r1", evals_json: "x" }],
    [{ skill_id: ID, body: "two" }],
    [{ skill_id: ID, revision: "r1", body: 2 }],
  ])("refuses %o and calls nothing", async (patch) => {
    const calls = upstream({});
    expect((await post(url, patch)).statusCode).toBe(400);
    expect(calls).toEqual([]);
  });
});

describe("reads", () => {
  it("lists one page of suites with its cursor", async () => {
    upstream({
      [`GET ${GATEWAY}/v1/evals/suites?limit=1`]: [
        200,
        [{ id: ID }],
        { link: '</v1/evals/suites?after=cur&limit=1>; rel="next"' },
      ],
    });
    const res = await buildApp().inject({
      method: "GET",
      url: "/v1/concierge/evals/suites?limit=1",
    });
    expect(res.json()).toEqual({ suites: [{ id: ID }], nextCursor: "cur" });
  });

  it("reads a run, and refuses an evals token as the platform does", async () => {
    upstream({
      [`GET ${GATEWAY}/v1/agents/${ID}/evals/runs/${ID}`]: [
        401,
        { error: "no" },
      ],
    });
    const res = await buildApp().inject({
      method: "GET",
      url: `/v1/concierge/evals/runs/agent/${ID}/${ID}`,
    });
    expect(res.statusCode).toBe(401);
  });
});

describe("description hints on the card", () => {
  it("says they are ignored, only when they are", async () => {
    upstream({
      [`GET ${GATEWAY}/v1/skills/${ID}/evals/estimate?tier=silver`]: [
        200,
        ESTIMATE,
      ],
    });
    const url = "/v1/concierge/proposals/eval-run";
    const ignored = await post(url, {
      kind: "skill",
      id: ID,
      ignore_hints: true,
    });
    expect(ignored.json().diff.description_hints.to).toContain("ignored");
    const kept = await post(url, { kind: "skill", id: ID });
    expect(kept.json().diff.description_hints).toBeUndefined();
  });
});

describe("a bronze run longer than a client's wait", () => {
  const confirm = "/v1/concierge/proposals/eval-run/confirm";
  const patch = {
    kind: "skill",
    id: ID,
    tier: "bronze",
    estimate_code: "abc",
  };
  const runsUrl = `${GATEWAY}/v1/skills/${ID}/evals/runs`;
  const newest = `/v1/concierge/evals/runs/skill/${ID}`;

  afterEach(() => vi.useRealTimers());

  it("answers before 60 seconds, starts no second run, and gives the first once it ends", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    let finish!: () => void;
    const held = new Promise<void>((resolve) => (finish = resolve));
    let starts = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        if (init?.method === "POST") {
          starts++;
          await held;
        }
        const body =
          init?.method === "POST"
            ? { eval_id: ID, status: "passed" }
            : url === runsUrl
              ? [{ run_id: ID }]
              : { run_id: ID, status: "passed" };
        return {
          ok: true,
          status: 200,
          headers: { get: () => null },
          json: async () => body,
        };
      }),
    );
    const app = buildApp();
    const send = () =>
      app.inject({ method: "POST", url: confirm, payload: { patch } });

    const first = send();
    await vi.waitFor(() => expect(starts).toBe(1));
    await vi.advanceTimersByTimeAsync(45_000);
    expect((await first).json()).toMatchObject({
      status: "ok",
      run_status: "running",
    });

    const second = await send();
    expect(second.statusCode).toBe(409);
    expect(second.json().reason).toContain("nothing was started");
    expect(starts).toBe(1);
    expect((await app.inject(newest)).json()).toEqual({
      kind: "bronze",
      status: "running",
    });

    finish();
    await vi.waitFor(async () =>
      expect((await app.inject(newest)).json()).toEqual({
        run_id: ID,
        status: "passed",
      }),
    );
    // Over, so the next one may start.
    expect((await send()).json().run_status).toBe("passed");
    expect(starts).toBe(2);
  });

  it("frees the skill when the start fails", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        throw new Error("down");
      }),
    );
    const app = buildApp();
    const send = () =>
      app.inject({ method: "POST", url: confirm, payload: { patch } });
    expect((await send()).statusCode).toBe(500);
    expect((await send()).statusCode).toBe(500);
  });

  it("says when there is no run, and rejects a bad kind", async () => {
    upstream({ [`GET ${runsUrl}`]: [200, []] });
    const res = await buildApp().inject(newest);
    expect(res.statusCode).toBe(404);
    expect(res.json().reason).toBe("there is no run yet");
    const bad = await buildApp().inject(`/v1/concierge/evals/runs/x/${ID}`);
    expect(bad.statusCode).toBe(400);
  });
});
