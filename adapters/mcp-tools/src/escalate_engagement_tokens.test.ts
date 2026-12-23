import { describe, it, expect, vi, afterEach } from "vitest";
import { EscalateEngagementTokenStore } from "./escalate_engagement_tokens.js";

afterEach(() => vi.useRealTimers());

describe("EscalateEngagementTokenStore", () => {
  it("issues a token and redeems it once for the same partner", () => {
    const store = new EscalateEngagementTokenStore();
    const token = store.issue("p-1", {
      target_level: "review",
      agent_id: "a-1",
      topic: "pricing",
      text: "can we go deeper on this?",
    });
    expect(store.consume(token, "p-1")).toEqual({
      target_level: "review",
      agent_id: "a-1",
      topic: "pricing",
      text: "can we go deeper on this?",
    });
  });

  it("is single-use — a second consume of the same token fails", () => {
    const store = new EscalateEngagementTokenStore();
    const token = store.issue("p-1", {
      target_level: "consultancy",
      use_case: "need sustained help",
    });
    store.consume(token, "p-1");
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("refuses to redeem for a different partner, and still burns the token", () => {
    const store = new EscalateEngagementTokenStore();
    const token = store.issue("p-1", {
      target_level: "review",
      agent_id: "a-1",
      topic: "t",
      text: "m",
    });
    expect(store.consume(token, "p-2")).toBeUndefined();
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("rejects an unknown token", () => {
    const store = new EscalateEngagementTokenStore();
    expect(store.consume("bogus-token", "p-1")).toBeUndefined();
  });

  it("expires after the TTL", () => {
    vi.useFakeTimers();
    const store = new EscalateEngagementTokenStore();
    const token = store.issue("p-1", {
      target_level: "consultancy",
      use_case: "u",
    });
    vi.advanceTimersByTime(6 * 60 * 1000);
    expect(store.consume(token, "p-1")).toBeUndefined();
  });
});
