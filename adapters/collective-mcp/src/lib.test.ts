import { describe, it, expect } from "vitest";
import {
  resolveServiceUrls,
  resourceUriForPayload,
  type NotifyPayload,
} from "./lib.js";

describe("resolveServiceUrls", () => {
  it("prefers the INTERNAL *_URL over *_PUBLIC_URL (in-mesh, ADR-0113)", () => {
    const { conciergeUrl, meterUrl } = resolveServiceUrls({
      CONCIERGE_URL: "http://concierge:7200",
      CONCIERGE_PUBLIC_URL: "https://c0.collectives.eyelock.net",
      METER_URL: "http://meter:7300",
      METER_PUBLIC_URL: "https://c0.collectives.eyelock.net",
    });
    expect(conciergeUrl).toBe("http://concierge:7200");
    expect(meterUrl).toBe("http://meter:7300");
  });

  it("falls back to *_PUBLIC_URL when the internal URL is unset", () => {
    const { conciergeUrl, meterUrl } = resolveServiceUrls({
      CONCIERGE_PUBLIC_URL: "https://example.test",
      METER_PUBLIC_URL: "https://meter.test",
    });
    expect(conciergeUrl).toBe("https://example.test");
    expect(meterUrl).toBe("https://meter.test");
  });

  it("defaults to localhost when nothing is set (zero-config dev)", () => {
    const { conciergeUrl, meterUrl } = resolveServiceUrls({});
    expect(conciergeUrl).toBe("http://localhost:7200");
    expect(meterUrl).toBe("http://localhost:7300");
  });
});

describe("resourceUriForPayload", () => {
  it("maps notification → collective://notifications", () => {
    const p: NotifyPayload = { type: "notification", partner_id: "p-1" };
    expect(resourceUriForPayload(p)).toBe("collective://notifications");
  });

  it("maps inbox → collective://inbox", () => {
    const p: NotifyPayload = { type: "inbox", partner_id: "p-1" };
    expect(resourceUriForPayload(p)).toBe("collective://inbox");
  });

  it("maps request → collective://requests", () => {
    const p: NotifyPayload = { type: "request", partner_id: "p-1" };
    expect(resourceUriForPayload(p)).toBe("collective://requests");
  });

  it("maps discussion_message → collective://forums/discussions/:id", () => {
    const p: NotifyPayload = {
      type: "discussion_message",
      discussion_id: "d-uuid-1",
    };
    expect(resourceUriForPayload(p)).toBe(
      "collective://forums/discussions/d-uuid-1",
    );
  });

  it("embeds the discussion_id verbatim in the URI", () => {
    const p: NotifyPayload = {
      type: "discussion_message",
      discussion_id: "550e8400-e29b-41d4-a716-446655440000",
    };
    expect(resourceUriForPayload(p)).toContain(
      "550e8400-e29b-41d4-a716-446655440000",
    );
  });

  it("returns null for unrecognised type", () => {
    const p = { type: "unknown_event" } as unknown as NotifyPayload;
    expect(resourceUriForPayload(p)).toBeNull();
  });
});
