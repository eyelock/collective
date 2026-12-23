import { describe, it, expect, vi, afterEach } from "vitest";
import { WorkspaceDefaultsTokenStore } from "./workspace_defaults_tokens.js";

afterEach(() => vi.useRealTimers());

describe("WorkspaceDefaultsTokenStore", () => {
  it("issues a token and redeems it once for the same partner", () => {
    const store = new WorkspaceDefaultsTokenStore();
    const token = store.issue("p-1", { timezone: "Europe/London" });
    expect(store.consume(token, "p-1")).toEqual({
      timezone: "Europe/London",
    });
  });

  it("is single-use — a second consume of the same token fails", () => {
    const store = new WorkspaceDefaultsTokenStore();
    const token = store.issue("p-1", { timezone: "Europe/London" });
    store.consume(token, "p-1");
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("refuses to redeem for a different partner, and still burns the token", () => {
    const store = new WorkspaceDefaultsTokenStore();
    const token = store.issue("p-1", { timezone: "Europe/London" });
    expect(store.consume(token, "p-2")).toBeUndefined();
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("rejects an unknown token", () => {
    const store = new WorkspaceDefaultsTokenStore();
    expect(store.consume("bogus-token", "p-1")).toBeUndefined();
  });

  it("expires after the TTL", () => {
    vi.useFakeTimers();
    const store = new WorkspaceDefaultsTokenStore();
    const token = store.issue("p-1", { default_engagement_level: "review" });
    vi.advanceTimersByTime(6 * 60 * 1000);
    expect(store.consume(token, "p-1")).toBeUndefined();
  });
});
