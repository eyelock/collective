import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ProposalStore } from "./proposal_tokens.js";
import { registerEvalTools } from "./tools_evals.js";

const ID = "11111111-1111-1111-1111-111111111111";

async function setup(store = new ProposalStore(), partnerId = "kai") {
  const server = new McpServer({ name: "test", version: "0.0.0" });
  registerEvalTools(
    server,
    "token",
    "http://concierge",
    { partnerId, store },
    () => ({ content: [{ type: "text", text: "failed" }], isError: true }),
  );
  const [s, c] = InMemoryTransport.createLinkedPair();
  await server.connect(s);
  const client = new Client({ name: "c", version: "0.0.0" });
  await client.connect(c);
  return async (name: string, args: Record<string, unknown>) => {
    const r = await client.callTool({ name, arguments: args });
    const text = (r.content as Array<{ text: string }>)[0].text;
    return { isError: Boolean(r.isError), body: JSON.parse(text) };
  };
}

function backend(status: number, body: unknown) {
  const fetch = vi.fn(async (_url: string, _init?: RequestInit) => ({
    ok: status < 300,
    status,
    headers: { get: () => "application/json" },
    json: async () => body,
    text: async () => JSON.stringify(body),
  }));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

afterEach(() => vi.unstubAllGlobals());

describe.each([
  { tool: "run_evals", path: "eval-run" },
  { tool: "save_skill_draft", path: "skill-draft" },
])("$tool", ({ tool, path }) => {
  const proposal = { diff: { a: { from: null, to: "b" } }, patch: { held: 1 } };

  it("proposes first, then carries out exactly what was proposed, once", async () => {
    const call = await setup();
    let fetch = backend(200, proposal);
    const first = await call(tool, { patch: { sent: 1 } });
    expect(fetch.mock.calls.map((c) => c[0])).toEqual([
      `http://concierge/v1/concierge/proposals/${path}`,
    ]);
    expect(first.body.diff).toEqual(proposal.diff);

    fetch = backend(200, { status: "ok" });
    const token = first.body.confirm_token as string;
    expect((await call(tool, { confirm_token: token })).isError).toBe(false);
    expect(fetch.mock.calls[0][0]).toBe(
      `http://concierge/v1/concierge/proposals/${path}/confirm`,
    );
    expect(fetch.mock.calls[0][1]?.body).toBe(
      JSON.stringify({ patch: proposal.patch }),
    );
    expect((await call(tool, { confirm_token: token })).isError).toBe(true);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("does nothing for a discarded token or another Partner's", async () => {
    const store = new ProposalStore();
    const call = await setup(store);
    const other = await setup(store, "someone-else");
    backend(200, proposal);
    const a = (await call(tool, { patch: {} })).body.confirm_token;
    const b = (await call(tool, { patch: {} })).body.confirm_token;
    const fetch = backend(200, { status: "ok" });
    await call(tool, { discard_token: a });
    expect((await call(tool, { confirm_token: a })).isError).toBe(true);
    expect((await other(tool, { confirm_token: b })).isError).toBe(true);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("gives no token for a refused proposal", async () => {
    const call = await setup();
    backend(409, { status: "error", reason: "no" });
    const r = await call(tool, { patch: {} });
    expect(r).toEqual({
      isError: true,
      body: { status: "error", reason: "no" },
    });
  });
});

it("get_eval_run keeps only the failed cases and counts them all", async () => {
  const call = await setup();
  backend(200, {
    status: "failed",
    cases: [{ case_id: 1 }, { case_id: 2, reason: "missing the word" }],
  });
  const r = await call("get_eval_run", { kind: "skill", id: ID, run_id: ID });
  expect(r).toEqual({
    isError: false,
    body: {
      status: "failed",
      cases_total: 2,
      failed_cases: [{ case_id: 2, reason: "missing the word" }],
    },
  });
});

it("get_eval_run without run_id asks for the newest run", async () => {
  const call = await setup();
  backend(200, { status: "running" });
  await call("get_eval_run", { kind: "skill", id: ID });
  expect(String(vi.mocked(fetch).mock.calls.at(-1)?.[0])).toMatch(
    new RegExp(`/v1/concierge/evals/runs/skill/${ID}$`),
  );
});
