import { describe, it, expect, vi, afterEach } from "vitest";
import { GrantAgentAclTokenStore } from "./grant_agent_acl_tokens.js";

afterEach(() => vi.useRealTimers());

describe("GrantAgentAclTokenStore", () => {
  it("issues a token and redeems it once for the same partner", () => {
    const store = new GrantAgentAclTokenStore();
    const token = store.issue("p-1", {
      agent_id: "a-1",
      subject: "partner:p-2",
      level: "full",
      reason: "onboarding",
    });
    expect(store.consume(token, "p-1")).toEqual({
      agent_id: "a-1",
      subject: "partner:p-2",
      level: "full",
      reason: "onboarding",
    });
  });

  it("is single-use — a second consume of the same token fails", () => {
    const store = new GrantAgentAclTokenStore();
    const token = store.issue("p-1", {
      agent_id: "a-1",
      subject: "open",
      level: "bounded",
    });
    store.consume(token, "p-1");
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("refuses to redeem for a different partner, and still burns the token", () => {
    const store = new GrantAgentAclTokenStore();
    const token = store.issue("p-1", {
      agent_id: "a-1",
      subject: "open",
      level: "full",
    });
    expect(store.consume(token, "p-2")).toBeUndefined();
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("rejects an unknown token", () => {
    const store = new GrantAgentAclTokenStore();
    expect(store.consume("bogus-token", "p-1")).toBeUndefined();
  });

  it("expires after the TTL", () => {
    vi.useFakeTimers();
    const store = new GrantAgentAclTokenStore();
    const token = store.issue("p-1", { agent_id: "a-1", subject: "open" });
    vi.advanceTimersByTime(6 * 60 * 1000);
    expect(store.consume(token, "p-1")).toBeUndefined();
  });
});
