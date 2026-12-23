import { describe, it, expect } from "vitest";
import {
  buildClassifierPrompt,
  parseClassifierReply,
  classifyPrimarySkill,
  type SkillSummary,
} from "./classify_skill.js";
import type {
  ChatImage,
  ChatTurn,
  LLMProvider,
  NeutralCompletion,
  NeutralToolCall,
  NeutralToolResult,
} from "./provider.js";

const usage = { input: 10, output: 5, cacheWrite: 0, cacheRead: 0 };

// fakeProvider mirrors chat.test.ts's helper — records start() args and
// returns a scripted completion.
function fakeProvider(text: string) {
  let started: { messages: ChatTurn[]; image?: ChatImage } | undefined;
  const provider: LLMProvider = {
    vendor: "anthropic",
    start(messages, image) {
      started = { messages, image };
    },
    async complete(): Promise<NeutralCompletion> {
      return { wantsTools: false, text, toolCalls: [], usage, model: "haiku" };
    },
    recordToolRound(
      _toolCalls: NeutralToolCall[],
      _results: NeutralToolResult[],
    ) {},
  };
  return { provider, started: () => started };
}

const skills: SkillSummary[] = [
  { id: "s1", name: "property-law", description: "UK property transactions." },
  { id: "s2", name: "tax-advice", description: "Personal tax questions." },
];

describe("parseClassifierReply", () => {
  it("matches an exact id", () => {
    expect(parseClassifierReply("s1", skills)).toBe("s1");
  });

  it("matches by name when the model echoes the name instead of the id", () => {
    expect(parseClassifierReply("tax-advice", skills)).toBe("s2");
  });

  it("treats 'none' as no match", () => {
    expect(parseClassifierReply("none", skills)).toBeUndefined();
  });

  it("treats an unrecognised id/name as no match — never invents one", () => {
    expect(parseClassifierReply("s99", skills)).toBeUndefined();
  });

  it("treats empty/whitespace as no match", () => {
    expect(parseClassifierReply("   ", skills)).toBeUndefined();
  });
});

describe("buildClassifierPrompt", () => {
  it("lists every skill's id, name, and description", () => {
    const prompt = buildClassifierPrompt("what's the stamp duty rate?", skills);
    expect(prompt).toContain("s1");
    expect(prompt).toContain("property-law");
    expect(prompt).toContain("s2");
    expect(prompt).toContain("tax-advice");
    expect(prompt).toContain("Personal tax questions.");
  });
});

describe("classifyPrimarySkill", () => {
  it("returns undefined for zero enabled skills — no call made", async () => {
    const { provider, started } = fakeProvider("s1");
    const result = await classifyPrimarySkill("hi", [], provider, "haiku");
    expect(result).toBeUndefined();
    expect(started()).toBeUndefined();
  });

  it("single-skill agent is a free deterministic shortcut — no call made", async () => {
    const { provider, started } = fakeProvider("s1");
    const result = await classifyPrimarySkill(
      "anything",
      [skills[0]],
      provider,
      "haiku",
    );
    expect(result).toEqual({ skillId: "s1", model: "haiku" });
    expect(started()).toBeUndefined();
  });

  it("no user text on a multi-skill agent skips classification — no call made", async () => {
    const { provider, started } = fakeProvider("s1");
    const result = await classifyPrimarySkill("", skills, provider, "haiku");
    expect(result).toBeUndefined();
    expect(started()).toBeUndefined();
  });

  it("multi-skill agent classifies via the model and returns usage for metering", async () => {
    const { provider, started } = fakeProvider("s2");
    const result = await classifyPrimarySkill(
      "what's my tax bracket?",
      skills,
      provider,
      "haiku",
    );
    expect(result?.skillId).toBe("s2");
    expect(result?.usage).toEqual(usage);
    expect(started()?.messages[0]?.content).toContain("what's my tax bracket?");
  });

  it("an unrecognised model reply yields no hint — falls back to conservative routing", async () => {
    const { provider } = fakeProvider("none");
    const result = await classifyPrimarySkill(
      "tell me a joke",
      skills,
      provider,
      "haiku",
    );
    expect(result?.skillId).toBeUndefined();
  });
});
