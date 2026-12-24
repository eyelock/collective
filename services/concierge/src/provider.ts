// LLM provider abstraction for the Concierge (ADR-0119 §1, TS runtime).
//
// The tool loop (chat.ts) is vendor-neutral; each provider owns one vendor's
// wire shape and its own conversation history. The model/vendor is resolved
// per-collective from the gateway (GET /v1/llm/config); the key is the
// per-vendor PLATFORM key from this service's env — a decrypted BYOK key never
// transits to the concierge (concierge spend is collective-borne, ADR-0117 §5).

import Anthropic from "@anthropic-ai/sdk";

export type ChatTurn = {
  role: "user" | "assistant";
  content: string;
  // Set when someone other than the Partner or the Concierge wrote the turn.
  external?: boolean;
};

// ChatImage carries the partner's attached image for the current turn. data is
// already base64-encoded (the Go web handler does that before serialising).
export interface ChatImage {
  media_type: string;
  data: string;
}

const ALLOWED_IMAGE_TYPES = [
  "image/jpeg",
  "image/png",
  "image/gif",
  "image/webp",
] as const;
type AllowedImageType = (typeof ALLOWED_IMAGE_TYPES)[number];

function normalizeImageType(mt: string): AllowedImageType {
  return (ALLOWED_IMAGE_TYPES as readonly string[]).includes(mt)
    ? (mt as AllowedImageType)
    : "image/jpeg";
}

// --- vendor-neutral types ---------------------------------------------------

export interface NeutralToolDef {
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
}
export interface NeutralToolCall {
  id: string;
  name: string;
  input: Record<string, unknown>;
}
export interface NeutralToolResult {
  id: string;
  content: string;
  isError: boolean;
}
export interface NeutralUsage {
  input: number;
  cacheWrite: number;
  cacheRead: number;
  output: number;
}
export interface NeutralCompletion {
  // wantsTools is true when the model asked to call tools this turn.
  wantsTools: boolean;
  text: string;
  toolCalls: NeutralToolCall[];
  usage: NeutralUsage;
  model: string;
}

// LLMProvider drives one vendor. Stateful — created per request, it carries the
// conversation history across tool rounds. The loop calls start once, then
// complete / recordToolRound until a text reply or the iteration cap.
export interface LLMProvider {
  readonly vendor: string;
  start(messages: ChatTurn[], image?: ChatImage): void;
  complete(
    system: string,
    tools: NeutralToolDef[],
    model: string,
    maxTokens: number,
  ): Promise<NeutralCompletion>;
  recordToolRound(
    toolCalls: NeutralToolCall[],
    results: NeutralToolResult[],
  ): void;
}

// --- Anthropic adapter (the first, via the SDK already in the dep tree) ------

export class AnthropicProvider implements LLMProvider {
  readonly vendor = "anthropic";
  private client: Anthropic;
  private history: Anthropic.MessageParam[] = [];
  private lastAssistantContent: Anthropic.ContentBlock[] = [];

  constructor(apiKey: string, baseURL?: string) {
    this.client = new Anthropic(baseURL ? { apiKey, baseURL } : { apiKey });
  }

  start(messages: ChatTurn[], image?: ChatImage): void {
    this.history = messages.map((m, idx) => {
      if (image && m.role === "user" && idx === messages.length - 1) {
        return {
          role: "user" as const,
          content: [
            {
              type: "image" as const,
              source: {
                type: "base64" as const,
                media_type: normalizeImageType(image.media_type),
                data: image.data,
              },
            },
            { type: "text" as const, text: m.content },
          ],
        };
      }
      return { role: m.role, content: m.content };
    });
  }

  async complete(
    system: string,
    tools: NeutralToolDef[],
    model: string,
    maxTokens: number,
  ): Promise<NeutralCompletion> {
    const createParams: Anthropic.MessageCreateParamsNonStreaming = {
      model,
      max_tokens: maxTokens,
      system,
      messages: this.history,
    };
    if (tools.length > 0) {
      createParams.tools = tools.map((t) => ({
        name: t.name,
        description: t.description,
        input_schema: t.inputSchema as Anthropic.Tool["input_schema"],
      }));
    }
    const response = await this.client.messages.create(createParams);
    this.lastAssistantContent = response.content;

    // The pinned SDK's Usage type predates the cache-token fields; they are on
    // the wire (ADR-0117 full fidelity), so read them via a precise cast.
    const usage = response.usage as {
      input_tokens?: number;
      output_tokens?: number;
      cache_creation_input_tokens?: number | null;
      cache_read_input_tokens?: number | null;
    };
    const text = response.content
      .filter((b): b is Anthropic.TextBlock => b.type === "text")
      .map((b) => b.text)
      .join("\n");
    const toolCalls = response.content
      .filter((b): b is Anthropic.ToolUseBlock => b.type === "tool_use")
      .map((b) => ({
        id: b.id,
        name: b.name,
        input: (b.input as Record<string, unknown>) ?? {},
      }));

    return {
      wantsTools: response.stop_reason === "tool_use",
      text,
      toolCalls,
      usage: {
        input: usage?.input_tokens ?? 0,
        output: usage?.output_tokens ?? 0,
        cacheWrite: usage?.cache_creation_input_tokens ?? 0,
        cacheRead: usage?.cache_read_input_tokens ?? 0,
      },
      model: response.model ?? model,
    };
  }

  recordToolRound(
    _toolCalls: NeutralToolCall[],
    results: NeutralToolResult[],
  ): void {
    const blocks: Anthropic.ToolResultBlockParam[] = results.map((r) =>
      r.isError
        ? {
            type: "tool_result",
            tool_use_id: r.id,
            is_error: true,
            content: r.content,
          }
        : { type: "tool_result", tool_use_id: r.id, content: r.content },
    );
    this.history = [
      ...this.history,
      { role: "assistant", content: this.lastAssistantContent },
      { role: "user", content: blocks },
    ];
  }
}

// --- OpenAI adapter (Chat Completions + function calling, via fetch) ---------

interface OpenAIMessage {
  role: "system" | "user" | "assistant" | "tool";
  content: string | unknown[] | null;
  tool_calls?: {
    id: string;
    type: "function";
    function: { name: string; arguments: string };
  }[];
  tool_call_id?: string;
}

export class OpenAIProvider implements LLMProvider {
  readonly vendor = "openai";
  private apiKey: string;
  private baseURL: string;
  private history: OpenAIMessage[] = [];
  private lastAssistant: OpenAIMessage | null = null;

  constructor(apiKey: string, baseURL?: string) {
    this.apiKey = apiKey;
    this.baseURL = (baseURL ?? "https://api.openai.com/v1").replace(/\/$/, "");
  }

  start(messages: ChatTurn[], image?: ChatImage): void {
    this.history = messages.map((m, idx) => {
      if (image && m.role === "user" && idx === messages.length - 1) {
        return {
          role: "user" as const,
          content: [
            { type: "text", text: m.content },
            {
              type: "image_url",
              image_url: {
                url: `data:${normalizeImageType(image.media_type)};base64,${image.data}`,
              },
            },
          ],
        };
      }
      return { role: m.role, content: m.content };
    });
  }

  async complete(
    system: string,
    tools: NeutralToolDef[],
    model: string,
    maxTokens: number,
  ): Promise<NeutralCompletion> {
    const body: Record<string, unknown> = {
      model,
      // max_completion_tokens (not the legacy max_tokens) — the GPT-5 line
      // rejects max_tokens with a 400.
      max_completion_tokens: maxTokens,
      messages: [{ role: "system", content: system }, ...this.history],
    };
    if (tools.length > 0) {
      body.tools = tools.map((t) => ({
        type: "function",
        function: {
          name: t.name,
          description: t.description,
          parameters: t.inputSchema,
        },
      }));
      body.tool_choice = "auto";
    }
    const res = await fetch(`${this.baseURL}/chat/completions`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${this.apiKey}`,
      },
      body: JSON.stringify(body),
    });
    const data = (await res.json()) as {
      choices?: { message?: OpenAIMessage }[];
      model?: string;
      usage?: {
        prompt_tokens?: number;
        completion_tokens?: number;
        prompt_tokens_details?: { cached_tokens?: number };
      };
      error?: { message?: string };
    };
    if (!res.ok) {
      throw new Error(
        `openai ${res.status}: ${data?.error?.message ?? "request failed"}`,
      );
    }
    const msg = data.choices?.[0]?.message ?? {
      role: "assistant",
      content: "",
    };
    this.lastAssistant = msg;

    const toolCalls: NeutralToolCall[] = (msg.tool_calls ?? []).map((tc) => {
      let input: Record<string, unknown> = {};
      try {
        input = JSON.parse(tc.function.arguments || "{}") as Record<
          string,
          unknown
        >;
      } catch {
        input = {};
      }
      return { id: tc.id, name: tc.function.name, input };
    });
    const usage = data.usage ?? {};
    // OpenAI's prompt_tokens INCLUDES the cached subset, unlike Anthropic's
    // input_tokens. Subtract so the input bucket is uncached-only and cached
    // tokens price at the cache-read rate alone (input+read would double count).
    const cached = usage.prompt_tokens_details?.cached_tokens ?? 0;
    const uncachedInput = Math.max(0, (usage.prompt_tokens ?? 0) - cached);

    return {
      wantsTools: toolCalls.length > 0,
      text: typeof msg.content === "string" ? msg.content : "",
      toolCalls,
      usage: {
        input: uncachedInput,
        output: usage.completion_tokens ?? 0,
        cacheWrite: 0,
        cacheRead: cached,
      },
      model: data.model ?? model,
    };
  }

  recordToolRound(
    _toolCalls: NeutralToolCall[],
    results: NeutralToolResult[],
  ): void {
    this.history = [
      ...this.history,
      this.lastAssistant ?? { role: "assistant", content: "" },
      ...results.map((r) => ({
        role: "tool" as const,
        tool_call_id: r.id,
        content: r.content,
      })),
    ];
  }
}

// makeProvider selects the vendor adapter, keyed with the per-vendor PLATFORM
// key from env. Returns null when the vendor is unknown or its key is unset —
// the caller fails honest rather than guessing.
export interface ProviderKeys {
  anthropic?: string;
  openai?: string;
  anthropicBaseURL?: string;
  openaiBaseURL?: string;
}

export function makeProvider(
  vendor: string,
  keys: ProviderKeys,
): LLMProvider | null {
  switch (vendor) {
    case "anthropic":
      return keys.anthropic
        ? new AnthropicProvider(keys.anthropic, keys.anthropicBaseURL)
        : null;
    case "openai":
      return keys.openai
        ? new OpenAIProvider(keys.openai, keys.openaiBaseURL)
        : null;
    default:
      return null;
  }
}
