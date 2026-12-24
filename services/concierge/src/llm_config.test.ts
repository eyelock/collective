import { afterEach, describe, expect, it, vi } from "vitest";
import { CallerRefused } from "./caller_refused.js";
import { resolveLLMConfig } from "./llm_config.js";

const log = { warn: vi.fn() };
const resolve = () => resolveLLMConfig("http://gw", "floor", "tok", log);
const answer = (status: number, body: unknown = {}) =>
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => new Response(JSON.stringify(body), { status })),
  );

afterEach(() => vi.unstubAllGlobals());

describe("resolveLLMConfig", () => {
  // A refusal throws, so the caller never reaches a model.
  it.each([401, 503] as const)("refuses the caller on a %i", async (status) => {
    answer(status);
    await expect(resolve()).rejects.toBeInstanceOf(CallerRefused);
    await expect(resolve()).rejects.toMatchObject({ status });
  });

  it("returns the collective's model", async () => {
    answer(200, { vendor: "openai", model: "m" });
    await expect(resolve()).resolves.toEqual({ vendor: "openai", model: "m" });
  });

  it("falls back on another failure", async () => {
    answer(500);
    await expect(resolve()).resolves.toEqual({
      vendor: "anthropic",
      model: "floor",
    });
  });
});
