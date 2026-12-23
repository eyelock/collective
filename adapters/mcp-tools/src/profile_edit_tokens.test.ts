import { describe, it, expect, vi, afterEach } from "vitest";
import { ProfileEditTokenStore } from "./profile_edit_tokens.js";

afterEach(() => vi.useRealTimers());

describe("ProfileEditTokenStore", () => {
  it("issues a token and redeems it once for the same partner", () => {
    const store = new ProfileEditTokenStore();
    const token = store.issue("p-1", { bio: "new bio" });
    expect(store.consume(token, "p-1")).toEqual({ bio: "new bio" });
  });

  it("is single-use — a second consume of the same token fails", () => {
    const store = new ProfileEditTokenStore();
    const token = store.issue("p-1", { bio: "new bio" });
    store.consume(token, "p-1");
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("refuses to redeem for a different partner, and still burns the token", () => {
    const store = new ProfileEditTokenStore();
    const token = store.issue("p-1", { bio: "new bio" });
    expect(store.consume(token, "p-2")).toBeUndefined();
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("rejects an unknown token", () => {
    const store = new ProfileEditTokenStore();
    expect(store.consume("bogus-token", "p-1")).toBeUndefined();
  });

  it("expires after the TTL", () => {
    vi.useFakeTimers();
    const store = new ProfileEditTokenStore();
    const token = store.issue("p-1", { skills: ["go"] });
    vi.advanceTimersByTime(6 * 60 * 1000);
    expect(store.consume(token, "p-1")).toBeUndefined();
  });
});
