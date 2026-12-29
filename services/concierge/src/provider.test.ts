import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import {
  AnthropicProvider,
  OpenAIProvider,
  makeProvider,
  type NeutralToolDef,
} from "./provider.js";

const tools: NeutralToolDef[] = [
  {
    name: "discover",
    description: "find agents",
    inputSchema: { type: "object", properties: { q: { type: "string" } } },
  },
];

function okResponse(body: unknown) {
  return { ok: true, status: 200, json: async () => body } as Response;
}

describe("OpenAIProvider.complete", () => {
  let fetchMock: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
  });
  afterEach(() => vi.unstubAllGlobals());

  it("maps a text answer + usage (cached → cacheRead)", async () => {
    fetchMock.mockResolvedValue(
      okResponse({
        model: "gpt-x",
        choices: [{ message: { role: "assistant", content: "hello there" } }],
        usage: {
          prompt_tokens: 12,
          completion_tokens: 7,
          prompt_tokens_details: { cached_tokens: 4 },
        },
      }),
    );
    const p = new OpenAIProvider("k");
    p.start([{ role: "user", content: "hi" }]);
    const c = await p.complete("sys", tools, "gpt-x", 1024);

    expect(c.wantsTools).toBe(false);
    expect(c.text).toBe("hello there");
    // OpenAI's prompt_tokens (12) INCLUDES the cached subset (4); the input
    // bucket must be the uncached remainder (8) so cached tokens price at the
    // read rate alone — not input+read (a double count).
    expect(c.usage).toEqual({
      input: 8,
      output: 7,
      cacheWrite: 0,
      cacheRead: 4,
    });
    expect(c.model).toBe("gpt-x");

    // Request shape: system message first + OpenAI function-tool format.
    const body = JSON.parse(
      (fetchMock.mock.calls[0][1] as RequestInit).body as string,
    );
    expect(body.messages[0]).toEqual({ role: "system", content: "sys" });
    expect(body.tools[0].type).toBe("function");
    expect(body.tools[0].function.name).toBe("discover");
    expect(body.tool_choice).toBe("auto");
  });

  it("parses tool_calls into neutral tool calls", async () => {
    fetchMock.mockResolvedValue(
      okResponse({
        model: "gpt-x",
        choices: [
          {
            message: {
              role: "assistant",
              content: null,
              tool_calls: [
                {
                  id: "call_1",
                  type: "function",
                  function: {
                    name: "discover",
                    arguments: '{"q":"joke"}',
                  },
                },
              ],
            },
          },
        ],
        usage: { prompt_tokens: 5, completion_tokens: 2 },
      }),
    );
    const p = new OpenAIProvider("k");
    p.start([{ role: "user", content: "what can you do?" }]);
    const c = await p.complete("sys", tools, "gpt-x", 1024);

    expect(c.wantsTools).toBe(true);
    expect(c.toolCalls).toEqual([
      { id: "call_1", name: "discover", input: { q: "joke" } },
    ]);
  });

  it("appends assistant + tool messages on recordToolRound", async () => {
    fetchMock.mockResolvedValue(
      okResponse({
        model: "gpt-x",
        choices: [
          {
            message: {
              role: "assistant",
              content: null,
              tool_calls: [
                {
                  id: "call_1",
                  type: "function",
                  function: { name: "discover", arguments: "{}" },
                },
              ],
            },
          },
        ],
        usage: { prompt_tokens: 1, completion_tokens: 1 },
      }),
    );
    const p = new OpenAIProvider("k");
    p.start([{ role: "user", content: "hi" }]);
    const c = await p.complete("sys", tools, "gpt-x", 1024);
    p.recordToolRound(c.toolCalls, [
      { id: "call_1", content: "result text", isError: false },
    ]);

    // Second call's history must carry the assistant turn + a tool message.
    await p.complete("sys", tools, "gpt-x", 1024);
    const body = JSON.parse(
      (fetchMock.mock.calls[1][1] as RequestInit).body as string,
    );
    const toolMsg = body.messages.find(
      (m: { role: string }) => m.role === "tool",
    );
    expect(toolMsg.tool_call_id).toBe("call_1");
    expect(toolMsg.content).toBe("result text");
  });

  it("throws on a non-ok response (fail honest, ADR-0119 §6)", async () => {
    fetchMock.mockResolvedValue({
      ok: false,
      status: 401,
      json: async () => ({ error: { message: "invalid key" } }),
    } as Response);
    const p = new OpenAIProvider("bad");
    p.start([{ role: "user", content: "hi" }]);
    await expect(p.complete("sys", tools, "gpt-x", 1024)).rejects.toThrow(
      /openai 401/,
    );
  });

  it("attaches an image as a data-url content part", async () => {
    fetchMock.mockResolvedValue(
      okResponse({
        model: "gpt-x",
        choices: [{ message: { role: "assistant", content: "seen" } }],
        usage: {},
      }),
    );
    const p = new OpenAIProvider("k");
    p.start([{ role: "user", content: "what's this?" }], {
      media_type: "image/png",
      data: "AAAA",
    });
    await p.complete("sys", [], "gpt-x", 1024);
    const body = JSON.parse(
      (fetchMock.mock.calls[0][1] as RequestInit).body as string,
    );
    const userMsg = body.messages.find(
      (m: { role: string }) => m.role === "user",
    );
    const imgPart = userMsg.content.find(
      (c: { type: string }) => c.type === "image_url",
    );
    expect(imgPart.image_url.url).toBe("data:image/png;base64,AAAA");
  });
});

describe("makeProvider", () => {
  it("returns the vendor adapter when its key is set", () => {
    expect(makeProvider("anthropic", { anthropic: "k" })?.vendor).toBe(
      "anthropic",
    );
    expect(makeProvider("openai", { openai: "k" })?.vendor).toBe("openai");
  });
  it("returns null when the key is missing or vendor unknown", () => {
    expect(makeProvider("openai", {})).toBeNull();
    expect(makeProvider("gemini", { openai: "k" })).toBeNull();
  });
});

describe("AnthropicProvider.recordToolRound", () => {
  it("sends a failed tool result as is_error with its text", () => {
    const p = new AnthropicProvider("k");
    p.recordToolRound([], [{ id: "tu_1", content: "why", isError: true }]);
    const history = (p as unknown as { history: { content: unknown }[] })
      .history;
    expect(history.at(-1)?.content).toEqual([
      {
        type: "tool_result",
        tool_use_id: "tu_1",
        is_error: true,
        content: "why",
      },
    ]);
  });
});
