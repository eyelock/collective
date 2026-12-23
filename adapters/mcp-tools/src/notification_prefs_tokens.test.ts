import { describe, it, expect, vi, afterEach } from "vitest";
import { NotificationPrefsTokenStore } from "./notification_prefs_tokens.js";

afterEach(() => vi.useRealTimers());

describe("NotificationPrefsTokenStore", () => {
  it("issues a token and redeems it once for the same partner", () => {
    const store = new NotificationPrefsTokenStore();
    const token = store.issue("p-1", { digest_frequency: "daily" });
    expect(store.consume(token, "p-1")).toEqual({
      digest_frequency: "daily",
    });
  });

  it("is single-use — a second consume of the same token fails", () => {
    const store = new NotificationPrefsTokenStore();
    const token = store.issue("p-1", { digest_frequency: "daily" });
    store.consume(token, "p-1");
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("refuses to redeem for a different partner, and still burns the token", () => {
    const store = new NotificationPrefsTokenStore();
    const token = store.issue("p-1", { digest_frequency: "off" });
    expect(store.consume(token, "p-2")).toBeUndefined();
    expect(store.consume(token, "p-1")).toBeUndefined();
  });

  it("rejects an unknown token", () => {
    const store = new NotificationPrefsTokenStore();
    expect(store.consume("bogus-token", "p-1")).toBeUndefined();
  });

  it("expires after the TTL", () => {
    vi.useFakeTimers();
    const store = new NotificationPrefsTokenStore();
    const token = store.issue("p-1", { digest_frequency: "realtime" });
    vi.advanceTimersByTime(6 * 60 * 1000);
    expect(store.consume(token, "p-1")).toBeUndefined();
  });
});
