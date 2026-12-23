import { describe, it, expect, vi, afterEach } from "vitest";
import { InviteOrAssignRoleTokenStore } from "./invite_or_assign_role_tokens.js";

afterEach(() => vi.useRealTimers());

describe("InviteOrAssignRoleTokenStore", () => {
  it("issues a token and redeems it once for the same partner", () => {
    const store = new InviteOrAssignRoleTokenStore();
    const token = store.issue("p-1", {
      action: "invite",
      card_name: "Jane",
      card_id: "c-1",
    });
    expect(store.consume(token, "p-1")).toEqual({
      action: "invite",
      card_name: "Jane",
      card_id: "c-1",
    });
  });

  it("is single-use — a second consume of the same token fails", () => {
    const store = new InviteOrAssignRoleTokenStore();
    const token = store.issue("p-1", {
      action: "assign_role",
      username: "kai",
      role_slug: "workspace.co_admin",
    });
    store.consume(token, "p-1");
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("refuses to redeem for a different partner, and still burns the token", () => {
    const store = new InviteOrAssignRoleTokenStore();
    const token = store.issue("p-1", {
      action: "assign_role",
      username: "kai",
      role_slug: "workspace.co_admin",
    });
    expect(store.consume(token, "p-2")).toBeUndefined();
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("rejects an unknown token", () => {
    const store = new InviteOrAssignRoleTokenStore();
    expect(store.consume("bogus-token", "p-1")).toBeUndefined();
  });

  it("expires after the TTL", () => {
    vi.useFakeTimers();
    const store = new InviteOrAssignRoleTokenStore();
    const token = store.issue("p-1", { action: "invite", card_name: "Jane" });
    vi.advanceTimersByTime(6 * 60 * 1000);
    expect(store.consume(token, "p-1")).toBeUndefined();
  });
});
