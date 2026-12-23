import { describe, it, expect, vi } from "vitest";
import type { Client } from "@modelcontextprotocol/sdk/client/index.js";
import {
  runChatLoop,
  stampConversation,
  stripToolScaffolding,
  MCP_UNAVAILABLE_REPLY,
  CONCIERGE_SYSTEM_PROMPT,
  CONFIRM_GATED_PROPOSE_TOOLS,
  type McpClientFactory,
  type UsageReporter,
} from "./chat.js";
import type {
  ChatImage,
  ChatTurn,
  LLMProvider,
  NeutralCompletion,
  NeutralToolCall,
  NeutralToolDef,
  NeutralToolResult,
} from "./provider.js";

// Minimal logger stub.
const makeLog = () =>
  ({ warn: vi.fn(), error: vi.fn(), info: vi.fn() }) as unknown as Parameters<
    typeof runChatLoop
  >[5];

const usage = { input: 10, output: 5, cacheWrite: 0, cacheRead: 0 };
function textCompletion(text: string): NeutralCompletion {
  return { wantsTools: false, text, toolCalls: [], usage, model: "test-model" };
}
function toolCompletion(toolCalls: NeutralToolCall[]): NeutralCompletion {
  return { wantsTools: true, text: "", toolCalls, usage, model: "test-model" };
}

// fakeProvider scripts NeutralCompletions and records what the loop did — the
// vendor-neutral seam (the per-vendor wire shape is tested in provider.test.ts).
function fakeProvider(completions: NeutralCompletion[], vendor = "anthropic") {
  let idx = 0;
  const rounds: {
    toolCalls: NeutralToolCall[];
    results: NeutralToolResult[];
  }[] = [];
  let lastTools: NeutralToolDef[] = [];
  let lastSystem = "";
  let started: { messages: ChatTurn[]; image?: ChatImage } | undefined;
  let completeCalls = 0;
  const provider: LLMProvider = {
    vendor,
    start(messages, image) {
      started = { messages, image };
    },
    async complete(system, tools) {
      completeCalls++;
      lastTools = tools;
      lastSystem = system;
      return completions[idx++];
    },
    recordToolRound(toolCalls, results) {
      rounds.push({ toolCalls, results });
    },
  };
  return {
    provider,
    rounds: () => rounds,
    lastTools: () => lastTools,
    lastSystem: () => lastSystem,
    started: () => started,
    completeCalls: () => completeCalls,
  };
}

// Fake MCP client with configurable listTools + callToolStream behaviour.
function makeMcpClient(
  tools: { name: string }[] = [{ name: "discover" }],
  callResult = "{}",
): Client {
  const streamResult = { content: [{ type: "text", text: callResult }] };
  const callToolStream = vi.fn().mockImplementation(async function* () {
    yield { type: "result", result: streamResult };
  });
  return {
    listTools: vi.fn().mockResolvedValue({ tools }),
    experimental: { tasks: { callToolStream } },
    close: vi.fn().mockResolvedValue(undefined),
  } as unknown as Client;
}

function fakeFactory(client: Client): McpClientFactory {
  return async (_token: string) => client;
}
function failingFactory(): McpClientFactory {
  return async () => {
    throw new Error("connection refused");
  };
}

describe("runChatLoop", () => {
  it("single-turn text reply returns the text immediately", async () => {
    const p = fakeProvider([textCompletion("Hello, Partner!")]);
    const result = await runChatLoop(
      [{ role: "user", content: "hi" }],
      "tok",
      fakeFactory(makeMcpClient()),
      p.provider,
      "test-model",
      makeLog(),
    );
    expect(result).toMatchObject({ text: "Hello, Partner!" });
    expect(p.completeCalls()).toBe(1);
  });

  it("with no identityPrimer, the system prompt is unchanged (ADR-0167)", async () => {
    const p = fakeProvider([textCompletion("hi")]);
    await runChatLoop(
      [{ role: "user", content: "hi" }],
      "tok",
      fakeFactory(makeMcpClient()),
      p.provider,
      "test-model",
      makeLog(),
    );
    expect(p.lastSystem()).toBe(CONCIERGE_SYSTEM_PROMPT);
  });

  it("appends the identityPrimer as its own section (ADR-0167)", async () => {
    const p = fakeProvider([textCompletion("hi")]);
    await runChatLoop(
      [{ role: "user", content: "hi" }],
      "tok",
      fakeFactory(makeMcpClient()),
      p.provider,
      "test-model",
      makeLog(),
      undefined,
      undefined,
      undefined,
      undefined,
      "Kai is a disco-dancing operator.",
    );
    expect(p.lastSystem()).toContain(CONCIERGE_SYSTEM_PROMPT);
    expect(p.lastSystem()).toContain("Kai is a disco-dancing operator.");
  });

  it("blank/whitespace-only identityPrimer is treated as absent", async () => {
    const p = fakeProvider([textCompletion("hi")]);
    await runChatLoop(
      [{ role: "user", content: "hi" }],
      "tok",
      fakeFactory(makeMcpClient()),
      p.provider,
      "test-model",
      makeLog(),
      undefined,
      undefined,
      undefined,
      undefined,
      "   ",
    );
    expect(p.lastSystem()).toBe(CONCIERGE_SYSTEM_PROMPT);
  });

  it("injects the caller's own username unconditionally, even with no identityPrimer", async () => {
    const p = fakeProvider([textCompletion("hi")]);
    await runChatLoop(
      [{ role: "user", content: "what agents do I have?" }],
      "tok",
      fakeFactory(makeMcpClient()),
      p.provider,
      "test-model",
      makeLog(),
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      "kai",
    );
    expect(p.lastSystem()).toContain("Username: kai");
  });

  it("with no username, the system prompt is unchanged (no username section)", async () => {
    const p = fakeProvider([textCompletion("hi")]);
    await runChatLoop(
      [{ role: "user", content: "hi" }],
      "tok",
      fakeFactory(makeMcpClient()),
      p.provider,
      "test-model",
      makeLog(),
    );
    expect(p.lastSystem()).toBe(CONCIERGE_SYSTEM_PROMPT);
  });

  it("passes MCP tools through to the provider", async () => {
    const p = fakeProvider([textCompletion("done")]);
    await runChatLoop(
      [{ role: "user", content: "what can you do?" }],
      "tok",
      fakeFactory(
        makeMcpClient([{ name: "discover" }, { name: "list_members" }]),
      ),
      p.provider,
      "test-model",
      makeLog(),
    );
    const toolNames = p.lastTools().map((t) => t.name);
    expect(toolNames).toContain("discover");
    expect(toolNames).toContain("list_members");
  });

  it("tool-use turn calls callToolStream and feeds the result back", async () => {
    const p = fakeProvider([
      toolCompletion([{ id: "tu_1", name: "discover", input: { q: "joke" } }]),
      textCompletion("I found tell-me-a-joke for you!"),
    ]);
    const client = makeMcpClient(
      [{ name: "discover" }],
      JSON.stringify({ results: [{ name: "tell-me-a-joke" }] }),
    );
    const result = await runChatLoop(
      [{ role: "user", content: "what can the collective do?" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );
    expect(result).toMatchObject({ text: "I found tell-me-a-joke for you!" });
    expect(
      (
        client as unknown as {
          experimental: { tasks: { callToolStream: ReturnType<typeof vi.fn> } };
        }
      ).experimental.tasks.callToolStream,
    ).toHaveBeenCalledWith({ name: "discover", arguments: { q: "joke" } });
    // The result the provider was handed back carries the tool's id + content.
    const round = p.rounds()[0];
    expect(round.results[0].id).toBe("tu_1");
    expect(round.results[0].isError).toBe(false);
    expect(round.results[0].content).toContain("tell-me-a-joke");

    // issue #507: the eval harness reads this back to prove discover actually
    // ran (a /v1/chat caller sees only the final reply otherwise).
    expect(
      (result as { toolTrace: { name: string }[] }).toolTrace,
    ).toMatchObject([
      { name: "discover", input: { q: "joke" }, isError: false },
    ]);
  });

  it("multi-tool turn handles both tool calls before text", async () => {
    const p = fakeProvider([
      toolCompletion([
        { id: "tu_a", name: "discover", input: { q: "" } },
        { id: "tu_b", name: "list_members", input: {} },
      ]),
      textCompletion("Here's what I found."),
    ]);
    const result = await runChatLoop(
      [{ role: "user", content: "show me everything" }],
      "tok",
      fakeFactory(
        makeMcpClient([{ name: "discover" }, { name: "list_members" }]),
      ),
      p.provider,
      "test-model",
      makeLog(),
    );
    expect(result).toMatchObject({ text: "Here's what I found." });
    const ids = p
      .rounds()[0]
      .results.map((r) => r.id)
      .sort();
    expect(ids).toEqual(["tu_a", "tu_b"].sort());
  });

  it("fails honest when MCP is unavailable — never calls the model (issue #239)", async () => {
    const p = fakeProvider([textCompletion("should never be returned")]);
    const log = makeLog();
    const result = await runChatLoop(
      [{ role: "user", content: "what agents are available?" }],
      "tok",
      failingFactory(),
      p.provider,
      "test-model",
      log,
    );
    expect(result).toMatchObject({ text: MCP_UNAVAILABLE_REPLY });
    expect(p.completeCalls()).toBe(0);
    expect(
      (log.warn as ReturnType<typeof vi.fn>).mock.calls.length,
    ).toBeGreaterThan(0);
  });

  it("closes the MCP client after the loop completes", async () => {
    const client = makeMcpClient();
    await runChatLoop(
      [{ role: "user", content: "hi" }],
      "tok",
      fakeFactory(client),
      fakeProvider([textCompletion("done")]).provider,
      "test-model",
      makeLog(),
    );
    expect(client.close).toHaveBeenCalled();
  });

  it("reports accumulated usage with the provider vendor + platform key_source", async () => {
    const reported: Parameters<UsageReporter>[0][] = [];
    await runChatLoop(
      [{ role: "user", content: "hi" }],
      "tok",
      fakeFactory(makeMcpClient()),
      fakeProvider([textCompletion("done")], "openai").provider,
      "gpt-test",
      makeLog(),
      undefined,
      undefined,
      (u) => reported.push(u),
    );
    expect(reported).toHaveLength(1);
    expect(reported[0].vendor).toBe("openai");
    expect(reported[0].key_source).toBe("platform");
    expect(reported[0].input_tokens).toBe(10);
  });
});

describe("stripToolScaffolding (issue #239)", () => {
  it("removes a leaked <tool_call> block", () => {
    const input =
      'Sure!\n<tool_call>{"name":"get_agent","input":{"id":"x"}}</tool_call>\nHere you go.';
    expect(stripToolScaffolding(input)).toBe("Sure!\n\nHere you go.");
  });

  it("removes <tool_response> blocks across multiple lines", () => {
    const input =
      '<tool_response>\n{"results":[{"name":"FinanceBot"}]}\n</tool_response>FinanceBot is available.';
    expect(stripToolScaffolding(input)).toBe("FinanceBot is available.");
  });

  it("removes function_calls / invoke / parameter scaffolding", () => {
    const input =
      '<function_calls><invoke name="discover"><parameter name="q">joke</parameter></invoke></function_calls> Done.';
    expect(stripToolScaffolding(input)).toBe("Done.");
  });

  it("leaves ordinary prose and markdown untouched", () => {
    const prose =
      "Here are two agents:\n\n- **tell-me-a-joke** by kai\n- `tell-me-a-secret` by kai\n\nWant an intro?";
    expect(stripToolScaffolding(prose)).toBe(prose);
  });

  it("returns empty string when the text was only scaffolding", () => {
    expect(stripToolScaffolding("<tool_call>{}</tool_call>")).toBe("");
  });
});

describe("runChatLoop scaffolding strip (issue #239)", () => {
  it("strips leaked scaffolding from the final reply before returning", async () => {
    const p = fakeProvider([
      textCompletion(
        'I checked.\n<tool_response>{"name":"FinCorp"}</tool_response>\nNothing is published yet.',
      ),
    ]);
    const result = await runChatLoop(
      [{ role: "user", content: "what agents are available?" }],
      "tok",
      fakeFactory(makeMcpClient()),
      p.provider,
      "test-model",
      makeLog(),
    );
    expect(result).toMatchObject({
      text: "I checked.\n\nNothing is published yet.",
    });
    expect((result as { text: string }).text).not.toContain("tool_response");
  });
});

// MCP client whose tool stream yields an error message instead of a result.
function makeErroringMcpClient(errMsg = "denied: acl rule xyz"): Client {
  const callToolStream = vi.fn().mockImplementation(async function* () {
    yield { type: "error", error: new Error(errMsg) };
  });
  return {
    listTools: vi.fn().mockResolvedValue({ tools: [{ name: "get_agent" }] }),
    experimental: { tasks: { callToolStream } },
    close: vi.fn().mockResolvedValue(undefined),
  } as unknown as Client;
}

// MCP client whose tool stream throws (e.g. transport reset).
function makeThrowingToolClient(): Client {
  const callToolStream = vi.fn().mockImplementation(async function* () {
    throw new Error("connection reset");
    yield { type: "result", result: { content: [] } }; // unreachable
  });
  return {
    listTools: vi.fn().mockResolvedValue({ tools: [{ name: "get_agent" }] }),
    experimental: { tasks: { callToolStream } },
    close: vi.fn().mockResolvedValue(undefined),
  } as unknown as Client;
}

describe("runChatLoop tool-error grounding (issue #239)", () => {
  it("feeds a grounded is-error result — never the raw error — when a tool errors", async () => {
    const p = fakeProvider([
      toolCompletion([{ id: "tu_1", name: "get_agent", input: { id: "x" } }]),
      textCompletion("I couldn't complete that lookup right now."),
    ]);
    const result = await runChatLoop(
      [{ role: "user", content: "look up agent x" }],
      "tok",
      fakeFactory(makeErroringMcpClient()),
      p.provider,
      "test-model",
      makeLog(),
    );
    expect(result).toMatchObject({
      text: "I couldn't complete that lookup right now.",
    });
    const res = p.rounds()[0].results[0];
    expect(res.isError).toBe(true);
    expect(res.content).toMatch(/do not invent/i);
    // The raw error (and any ACL detail it carried) never reaches the model.
    expect(res.content).not.toMatch(/acl|denied/i);
  });

  it("feeds a grounded is-error result when the tool stream throws", async () => {
    const p = fakeProvider([
      toolCompletion([{ id: "tu_1", name: "get_agent", input: { id: "x" } }]),
      textCompletion("I couldn't look that up."),
    ]);
    await runChatLoop(
      [{ role: "user", content: "look up agent x" }],
      "tok",
      fakeFactory(makeThrowingToolClient()),
      p.provider,
      "test-model",
      makeLog(),
    );
    const res = p.rounds()[0].results[0];
    expect(res.isError).toBe(true);
    expect(res.content).toMatch(/do not invent/i);
  });

  it("keeps real results for sibling tools when only one errors", async () => {
    const p = fakeProvider([
      toolCompletion([
        { id: "tu_ok", name: "discover", input: {} },
        { id: "tu_err", name: "get_agent", input: {} },
      ]),
      textCompletion("done"),
    ]);
    const callToolStream = vi.fn().mockImplementation(async function* (args: {
      name: string;
    }) {
      if (args.name === "get_agent") {
        yield { type: "error", error: new Error("boom") };
      } else {
        yield {
          type: "result",
          result: { content: [{ type: "text", text: '{"results":[]}' }] },
        };
      }
    });
    const client = {
      listTools: vi.fn().mockResolvedValue({
        tools: [{ name: "discover" }, { name: "get_agent" }],
      }),
      experimental: { tasks: { callToolStream } },
      close: vi.fn().mockResolvedValue(undefined),
    } as unknown as Client;

    await runChatLoop(
      [{ role: "user", content: "what's available + look up x" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );
    const results = p.rounds()[0].results;
    const ok = results.find((r) => r.id === "tu_ok")!;
    const errored = results.find((r) => r.id === "tu_err")!;
    expect(ok.isError).toBe(false);
    expect(ok.content).toContain('{"results":[]}');
    expect(errored.isError).toBe(true);
  });
});

describe("runChatLoop discovery consent gate (ADR-0168)", () => {
  it("short-circuits with a confirmation card instead of calling the tool", async () => {
    const p = fakeProvider([
      toolCompletion([
        {
          id: "tu_1",
          name: "interact",
          input: { agent_id: "agent-1", payload: { question: "a joke" } },
        },
      ]),
      // Should never be reached — the gate stops the loop before a second completion.
      textCompletion("should never happen"),
    ]);
    const client = makeMcpClient([{ name: "interact" }]);
    const checkConfirmation = vi.fn().mockResolvedValue({
      needsConfirmation: true,
      confirmationId: "conf-1",
      agentName: "tell-me-a-joke",
      agentOwnerUsername: "kai",
      teaser: "tells a joke on request",
    });

    const result = await runChatLoop(
      [{ role: "user", content: "tell me a joke" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
      undefined,
      "conv-1",
      undefined,
      checkConfirmation,
    );

    expect(result).toMatchObject({
      confirmation: {
        confirmationId: "conf-1",
        agentName: "tell-me-a-joke",
        agentOwnerUsername: "kai",
        teaser: "tells a joke on request",
      },
    });
    expect(checkConfirmation).toHaveBeenCalledWith(
      "tok",
      "agent-1",
      "conv-1",
      "assistant",
      { question: "a joke" },
    );
    // The real MCP round-trip must never happen once the gate fires.
    expect(
      (
        client as unknown as {
          experimental: { tasks: { callToolStream: ReturnType<typeof vi.fn> } };
        }
      ).experimental.tasks.callToolStream,
    ).not.toHaveBeenCalled();
    expect(p.completeCalls()).toBe(1);
  });

  it("proceeds to the real tool call when the gate says no confirmation is needed", async () => {
    const p = fakeProvider([
      toolCompletion([
        { id: "tu_1", name: "interact", input: { agent_id: "agent-1" } },
      ]),
      textCompletion("Here's your joke!"),
    ]);
    const client = makeMcpClient([{ name: "interact" }], "joke result");
    const checkConfirmation = vi
      .fn()
      .mockResolvedValue({ needsConfirmation: false });

    const result = await runChatLoop(
      [{ role: "user", content: "tell me a joke" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
      undefined,
      "conv-1",
      undefined,
      checkConfirmation,
    );

    expect(result).toMatchObject({ text: "Here's your joke!" });
    expect(checkConfirmation).toHaveBeenCalled();
    expect(
      (
        client as unknown as {
          experimental: { tasks: { callToolStream: ReturnType<typeof vi.fn> } };
        }
      ).experimental.tasks.callToolStream,
    ).toHaveBeenCalled();
  });

  it("attributes an ordinary front-door reply to the agent AND owner that actually answered (#467)", async () => {
    // Agent names are NOT unique across Partners (ADR-0095) — every seed
    // Partner has their own "tell-me-a-joke". Attribution is useless if it
    // names the agent but not whose copy answered.
    const p = fakeProvider([
      toolCompletion([
        { id: "tu_1", name: "interact", input: { agent_id: "agent-1" } },
      ]),
      textCompletion("Why do programmers prefer dark mode?"),
    ]);
    const client = makeMcpClient(
      [{ name: "interact" }],
      JSON.stringify({
        status: "ok",
        agent_name: "tell-me-a-joke",
        owner_username: "kai",
      }),
    );
    const checkConfirmation = vi
      .fn()
      .mockResolvedValue({ needsConfirmation: false });

    const result = await runChatLoop(
      [{ role: "user", content: "tell me a joke" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
      undefined,
      "conv-1",
      undefined,
      checkConfirmation,
    );

    expect(result).toMatchObject({
      text: "Why do programmers prefer dark mode?",
      agentName: "tell-me-a-joke",
      agentOwnerUsername: "kai",
    });
  });

  it("leaves the owner empty for a collective-owned agent (no individual owner to name)", async () => {
    const p = fakeProvider([
      toolCompletion([
        { id: "tu_1", name: "interact", input: { agent_id: "agent-1" } },
      ]),
      textCompletion("Here's onboarding guidance."),
    ]);
    const client = makeMcpClient(
      [{ name: "interact" }],
      JSON.stringify({ status: "ok", agent_name: "onboarding-guide" }),
    );
    const checkConfirmation = vi
      .fn()
      .mockResolvedValue({ needsConfirmation: false });

    const result = await runChatLoop(
      [{ role: "user", content: "how do I get started?" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
      undefined,
      "conv-1",
      undefined,
      checkConfirmation,
    );

    expect(result).toMatchObject({
      text: "Here's onboarding guidance.",
      agentName: "onboarding-guide",
    });
    expect(
      (result as { agentOwnerUsername?: string }).agentOwnerUsername,
    ).toBeUndefined();
  });

  it("does not attribute a reply when no agent was actually invoked (Concierge answering as itself)", async () => {
    const p = fakeProvider([textCompletion("Browse the Discover page.")]);

    const result = await runChatLoop(
      [{ role: "user", content: "what can you do?" }],
      "tok",
      fakeFactory(makeMcpClient()),
      p.provider,
      "test-model",
      makeLog(),
    );

    expect(result).toMatchObject({ text: "Browse the Discover page." });
    expect((result as { agentName?: string }).agentName).toBeUndefined();
  });

  it("does not attribute a reply to an agent an interact call merely denied", async () => {
    const p = fakeProvider([
      toolCompletion([
        { id: "tu_1", name: "interact", input: { agent_id: "agent-1" } },
      ]),
      textCompletion("I couldn't find a match for that."),
    ]);
    // brokerResultText's denial shape — isError:false, but no agent_name.
    const client = makeMcpClient(
      [{ name: "interact" }],
      JSON.stringify({
        status: "unavailable",
        guidance: "no match, don't explain why",
      }),
    );
    const checkConfirmation = vi
      .fn()
      .mockResolvedValue({ needsConfirmation: false });

    const result = await runChatLoop(
      [{ role: "user", content: "do the thing" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
      undefined,
      "conv-1",
      undefined,
      checkConfirmation,
    );

    expect(result).toMatchObject({ text: "I couldn't find a match for that." });
    expect((result as { agentName?: string }).agentName).toBeUndefined();
  });

  it("does not gate the ask tool (human-to-human, never invokes the agent)", async () => {
    const p = fakeProvider([
      toolCompletion([
        {
          id: "tu_1",
          name: "ask",
          input: { agent_id: "agent-1", question: "got a sec?" },
        },
      ]),
      textCompletion("Sent your question along."),
    ]);
    const client = makeMcpClient([{ name: "ask" }], "question sent");
    const checkConfirmation = vi.fn();

    const result = await runChatLoop(
      [{ role: "user", content: "ask kai something" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
      undefined,
      "conv-1",
      undefined,
      checkConfirmation,
    );

    expect(result).toMatchObject({ text: "Sent your question along." });
    expect(checkConfirmation).not.toHaveBeenCalled();
  });

  it("does not gate a probe-only interact call (no invocation, no spend)", async () => {
    const p = fakeProvider([
      toolCompletion([
        {
          id: "tu_1",
          name: "interact",
          input: { agent_id: "agent-1", engagement_level: "probe" },
        },
      ]),
      textCompletion("That agent can handle it."),
    ]);
    const client = makeMcpClient([{ name: "interact" }], "probe result");
    const checkConfirmation = vi.fn();

    const result = await runChatLoop(
      [{ role: "user", content: "can anyone do X?" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
      undefined,
      "conv-1",
      undefined,
      checkConfirmation,
    );

    expect(result).toMatchObject({ text: "That agent can handle it." });
    expect(checkConfirmation).not.toHaveBeenCalled();
  });

  it("runs the tool round normally when no checker is injected (backward compatible)", async () => {
    const p = fakeProvider([
      toolCompletion([
        { id: "tu_1", name: "interact", input: { agent_id: "agent-1" } },
      ]),
      textCompletion("done"),
    ]);
    const client = makeMcpClient([{ name: "interact" }], "result");

    const result = await runChatLoop(
      [{ role: "user", content: "do a thing" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );

    expect(result).toMatchObject({ text: "done" });
  });
});

describe("runChatLoop diff-card interception (#575)", () => {
  it("short-circuits with a diff card when a registered propose call returns a diff", async () => {
    const p = fakeProvider([
      toolCompletion([
        {
          id: "tu_1",
          name: "update_my_profile",
          input: { patch: { bio: "new bio" } },
        },
      ]),
      // Should never be reached — the loop short-circuits before a second completion.
      textCompletion("should never happen"),
    ]);
    const client = makeMcpClient(
      [{ name: "update_my_profile" }],
      JSON.stringify({
        diff: { bio: { from: "old bio", to: "new bio" } },
        confirm_token: "tok-1",
      }),
    );

    const result = await runChatLoop(
      [{ role: "user", content: "update my bio" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );

    expect(result).toEqual({
      diffCard: {
        tool: "update_my_profile",
        title: "Update your profile?",
        fields: [{ name: "bio", from: "old bio", to: "new bio" }],
        confirmToken: "tok-1",
      },
    });
    expect(p.completeCalls()).toBe(1);
  });

  it("registers set_workspace_defaults (#568) into the same confirm-gated mechanism", async () => {
    expect(CONFIRM_GATED_PROPOSE_TOOLS.has("set_workspace_defaults")).toBe(
      true,
    );

    const p = fakeProvider([
      toolCompletion([
        {
          id: "tu_1",
          name: "set_workspace_defaults",
          input: { patch: { timezone: "Europe/London" } },
        },
      ]),
      textCompletion("should never happen"),
    ]);
    const client = makeMcpClient(
      [{ name: "set_workspace_defaults" }],
      JSON.stringify({
        diff: { timezone: { from: "", to: "Europe/London" } },
        confirm_token: "tok-2",
      }),
    );

    const result = await runChatLoop(
      [{ role: "user", content: "set my timezone to London" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );

    expect(result).toEqual({
      diffCard: {
        tool: "set_workspace_defaults",
        title: "Update your workspace defaults?",
        fields: [{ name: "timezone", from: "", to: "Europe/London" }],
        confirmToken: "tok-2",
      },
    });
    expect(p.completeCalls()).toBe(1);
  });

  it("registers set_notification_prefs (#567) into the same confirm-gated mechanism", async () => {
    expect(CONFIRM_GATED_PROPOSE_TOOLS.has("set_notification_prefs")).toBe(
      true,
    );

    const p = fakeProvider([
      toolCompletion([
        {
          id: "tu_1",
          name: "set_notification_prefs",
          input: { patch: { digest_frequency: "daily" } },
        },
      ]),
      textCompletion("should never happen"),
    ]);
    const client = makeMcpClient(
      [{ name: "set_notification_prefs" }],
      JSON.stringify({
        diff: { digest_frequency: { from: "realtime", to: "daily" } },
        confirm_token: "tok-3",
      }),
    );

    const result = await runChatLoop(
      [{ role: "user", content: "switch me to a daily digest" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );

    expect(result).toEqual({
      diffCard: {
        tool: "set_notification_prefs",
        title: "Update your notification preferences?",
        fields: [{ name: "digest_frequency", from: "realtime", to: "daily" }],
        confirmToken: "tok-3",
      },
    });
    expect(p.completeCalls()).toBe(1);
  });

  it("registers invite_or_assign_role (#570) into the same confirm-gated mechanism", async () => {
    expect(CONFIRM_GATED_PROPOSE_TOOLS.has("invite_or_assign_role")).toBe(true);

    const p = fakeProvider([
      toolCompletion([
        {
          id: "tu_1",
          name: "invite_or_assign_role",
          input: {
            patch: {
              action: "assign_role",
              username: "kai",
              role_slug: "workspace.co_admin",
            },
          },
        },
      ]),
      textCompletion("should never happen"),
    ]);
    const client = makeMcpClient(
      [{ name: "invite_or_assign_role" }],
      JSON.stringify({
        diff: {
          member: { from: "(none)", to: "kai" },
          role: { from: "associate", to: "workspace.co_admin" },
        },
        confirm_token: "tok-4",
      }),
    );

    const result = await runChatLoop(
      [{ role: "user", content: "make kai a co-admin" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );

    expect(result).toEqual({
      diffCard: {
        tool: "invite_or_assign_role",
        title: "Confirm this workspace change?",
        fields: [
          { name: "member", from: "(none)", to: "kai" },
          { name: "role", from: "associate", to: "workspace.co_admin" },
        ],
        confirmToken: "tok-4",
      },
    });
    expect(p.completeCalls()).toBe(1);
  });

  it("registers grant_agent_acl (#571) into the same confirm-gated mechanism", async () => {
    expect(CONFIRM_GATED_PROPOSE_TOOLS.has("grant_agent_acl")).toBe(true);

    const p = fakeProvider([
      toolCompletion([
        {
          id: "tu_1",
          name: "grant_agent_acl",
          input: {
            patch: {
              agent_name: "faq-bot",
              subject_type: "partner",
              partner_username: "kai",
              level: "full",
            },
          },
        },
      ]),
      textCompletion("should never happen"),
    ]);
    const client = makeMcpClient(
      [{ name: "grant_agent_acl" }],
      JSON.stringify({
        diff: {
          agent: { from: "(none)", to: "faq-bot" },
          subject: { from: "(none)", to: "kai" },
          level: { from: "(none)", to: "full" },
          partners_affected: { from: "0", to: "1" },
        },
        confirm_token: "tok-5",
      }),
    );

    const result = await runChatLoop(
      [{ role: "user", content: "give kai access to faq-bot" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );

    expect(result).toEqual({
      diffCard: {
        tool: "grant_agent_acl",
        title: "Grant this agent access?",
        fields: [
          { name: "agent", from: "(none)", to: "faq-bot" },
          { name: "subject", from: "(none)", to: "kai" },
          { name: "level", from: "(none)", to: "full" },
          { name: "partners_affected", from: "0", to: "1" },
        ],
        confirmToken: "tok-5",
      },
    });
    expect(p.completeCalls()).toBe(1);
  });

  it("does not intercept a confirm call (patch absent, confirm_token present)", async () => {
    const p = fakeProvider([
      toolCompletion([
        {
          id: "tu_1",
          name: "update_my_profile",
          input: { confirm_token: "tok-1" },
        },
      ]),
      textCompletion("Saved your new bio."),
    ]);
    const client = makeMcpClient(
      [{ name: "update_my_profile" }],
      JSON.stringify({ status: "ok" }),
    );

    const result = await runChatLoop(
      [{ role: "user", content: "yes, save it" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );

    expect(result).toMatchObject({ text: "Saved your new bio." });
  });

  it("does not intercept an unregistered tool, even with a diff-shaped result", async () => {
    const p = fakeProvider([
      toolCompletion([
        { id: "tu_1", name: "some_other_tool", input: { patch: {} } },
      ]),
      textCompletion("done"),
    ]);
    const client = makeMcpClient(
      [{ name: "some_other_tool" }],
      JSON.stringify({
        diff: { x: { from: 1, to: 2 } },
        confirm_token: "tok-1",
      }),
    );

    const result = await runChatLoop(
      [{ role: "user", content: "do something" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );

    expect(result).toMatchObject({ text: "done" });
  });

  it("does not intercept when the propose call errored", async () => {
    const p = fakeProvider([
      toolCompletion([
        {
          id: "tu_1",
          name: "update_my_profile",
          input: { patch: { bio: "x" } },
        },
      ]),
      textCompletion("Sorry, couldn't update your profile."),
    ]);
    const callToolStream = vi.fn().mockImplementation(async function* () {
      yield { type: "error", error: "boom" };
    });
    const client = {
      listTools: vi
        .fn()
        .mockResolvedValue({ tools: [{ name: "update_my_profile" }] }),
      experimental: { tasks: { callToolStream } },
      close: vi.fn().mockResolvedValue(undefined),
    } as unknown as Client;

    const result = await runChatLoop(
      [{ role: "user", content: "update my bio" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );

    expect(result).toMatchObject({
      text: "Sorry, couldn't update your profile.",
    });
  });

  it("does not intercept when the diff is empty (nothing actually changed)", async () => {
    const p = fakeProvider([
      toolCompletion([
        {
          id: "tu_1",
          name: "update_my_profile",
          input: { patch: { bio: "same bio" } },
        },
      ]),
      textCompletion("That's already your bio!"),
    ]);
    const client = makeMcpClient(
      [{ name: "update_my_profile" }],
      JSON.stringify({ diff: {}, confirm_token: "tok-1" }),
    );

    const result = await runChatLoop(
      [{ role: "user", content: "update my bio" }],
      "tok",
      fakeFactory(client),
      p.provider,
      "test-model",
      makeLog(),
    );

    expect(result).toMatchObject({ text: "That's already your bio!" });
  });
});

describe("stampConversation (ADR-0078)", () => {
  it("injects conversation_id INTO an interact tool's payload", () => {
    const out = stampConversation(
      "interact",
      { agent_id: "a1", payload: { query: "hi" } },
      "conv-1",
    );
    const payload = out.payload as Record<string, unknown>;
    expect(payload.conversation_id).toBe("conv-1");
    expect(payload.query).toBe("hi");
    expect(out.conversation_id).toBeUndefined();
  });

  it("creates a payload when interact had none", () => {
    const out = stampConversation("interact", { agent_id: "a1" }, "conv-1");
    expect((out.payload as Record<string, unknown>).conversation_id).toBe(
      "conv-1",
    );
  });

  it("leaves non-interact tools untouched (ask is human-to-human)", () => {
    const args = { agent_id: "a1", question: "got time?" };
    expect(stampConversation("ask", args, "conv-1")).toBe(args);
  });

  it("is a no-op without a conversation id or question (ungrouped)", () => {
    const args = { agent_id: "a1", payload: { query: "hi" } };
    expect(stampConversation("interact", args, undefined)).toBe(args);
  });

  it("stamps the Partner's verbatim question so the conversation lens renders it", () => {
    const out = stampConversation(
      "interact",
      { agent_id: "a1", payload: { mood: "happy" } },
      "conv-1",
      "give me a happy tune",
    );
    const payload = out.payload as Record<string, unknown>;
    expect(payload.question).toBe("give me a happy tune");
    expect(payload.conversation_id).toBe("conv-1");
    expect(payload.mood).toBe("happy");
  });

  it("does not overwrite a model-supplied recognised ask key", () => {
    const out = stampConversation(
      "interact",
      { agent_id: "a1", payload: { query: "model's own ask" } },
      "conv-1",
      "raw user turn",
    );
    const payload = out.payload as Record<string, unknown>;
    expect(payload.query).toBe("model's own ask");
    expect(payload.question).toBeUndefined();
  });

  it("stamps the question even when ungrouped (no conversation id)", () => {
    const out = stampConversation(
      "interact",
      { agent_id: "a1" },
      undefined,
      "lonely question",
    );
    const payload = out.payload as Record<string, unknown>;
    expect(payload.question).toBe("lonely question");
    expect(payload.conversation_id).toBeUndefined();
  });
});
