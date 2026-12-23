import { describe, it, expect } from "vitest";
import { classifyLLMError } from "./errors.js";

describe("classifyLLMError", () => {
  it("returns null for non-object errors", () => {
    expect(classifyLLMError("string error")).toBeNull();
    expect(classifyLLMError(null)).toBeNull();
    expect(classifyLLMError(undefined)).toBeNull();
    expect(classifyLLMError(42)).toBeNull();
  });

  it("returns null when status is absent or not a number", () => {
    expect(classifyLLMError({ message: "oops" })).toBeNull();
    expect(classifyLLMError({ status: "400" })).toBeNull();
  });

  it("returns null for network errors (no status field)", () => {
    expect(classifyLLMError(new Error("ECONNREFUSED"))).toBeNull();
  });

  it("maps credit-balance 400 to 402", () => {
    const err = {
      status: 400,
      message:
        "400 Your credit balance is too low to access the Anthropic API.",
    };
    const r = classifyLLMError(err);
    expect(r?.code).toBe(402);
    expect(r?.reason).toMatch(/AI credits are exhausted/);
  });

  it("maps billing 400 to 402", () => {
    const r = classifyLLMError({ status: 400, message: "billing issue" });
    expect(r?.code).toBe(402);
  });

  it("maps 401 authentication error to 503", () => {
    const r = classifyLLMError({
      status: 401,
      message: "401 invalid api key",
    });
    expect(r?.code).toBe(503);
    expect(r?.reason).toMatch(/misconfigured/);
  });

  it("maps 429 rate limit to 429", () => {
    const r = classifyLLMError({ status: 429, message: "rate limit exceeded" });
    expect(r?.code).toBe(429);
    expect(r?.reason).toMatch(/Too many requests/);
  });

  it("maps other 4xx to 400", () => {
    expect(classifyLLMError({ status: 403, message: "forbidden" })?.code).toBe(
      400,
    );
    expect(classifyLLMError({ status: 404, message: "not found" })?.code).toBe(
      400,
    );
  });

  it("returns null for 5xx (genuine upstream failure → caller emits 502)", () => {
    expect(
      classifyLLMError({ status: 500, message: "internal error" }),
    ).toBeNull();
    expect(
      classifyLLMError({ status: 503, message: "service unavailable" }),
    ).toBeNull();
  });
});
