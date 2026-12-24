import { describe, expect, it } from "vitest";
import { detectDiscoverGap, detectProbeGap } from "./demand.js";

describe("detectProbeGap", () => {
  it("signals when every candidate declines", () => {
    const gap = detectProbeGap("legal advice on a contract", [
      { http_status: 200, result: { can_handle: false } },
      { http_status: 403 }, // ACL-denied probe = a decline
    ]);
    expect(gap).toEqual({
      query_text: "legal advice on a contract",
      signal_type: "probe-all-declined",
      candidate_count: 2,
    });
  });

  it("returns null when at least one candidate can handle it", () => {
    const gap = detectProbeGap("tell me a joke", [
      { http_status: 200, result: { can_handle: false } },
      { http_status: 200, result: { can_handle: true } },
    ]);
    expect(gap).toBeNull();
  });

  it("treats a 200 with can_handle:true as a match, not the status alone", () => {
    // A denied agent that somehow returns 200 but can_handle:false is still a decline.
    const gap = detectProbeGap("x", [
      { http_status: 200, result: { can_handle: false } },
    ]);
    expect(gap?.signal_type).toBe("probe-all-declined");
  });

  it("signals with candidate_count 0 when nothing could be probed", () => {
    const gap = detectProbeGap("quantum tax law", []);
    expect(gap).toEqual({
      query_text: "quantum tax law",
      signal_type: "probe-all-declined",
      candidate_count: 0,
    });
  });

  it("ignores blank queries", () => {
    expect(detectProbeGap("   ", [{ http_status: 403 }])).toBeNull();
  });

  it("trims the stored query text", () => {
    expect(
      detectProbeGap("  spaced  ", [{ http_status: 403 }])?.query_text,
    ).toBe("spaced");
  });
});

describe("detectDiscoverGap", () => {
  it("signals when discovery returns no agents", () => {
    expect(detectDiscoverGap("underwater basket weaving", 0)).toEqual({
      query_text: "underwater basket weaving",
      signal_type: "discover-empty",
      candidate_count: 0,
    });
  });

  it("returns null for a miss that is not to be recorded", () => {
    expect(detectDiscoverGap("underwater basket weaving", 0, false)).toBeNull();
  });

  it("returns null when discovery found something", () => {
    expect(detectDiscoverGap("joke", 1)).toBeNull();
  });

  it("ignores blank queries", () => {
    expect(detectDiscoverGap("", 0)).toBeNull();
  });
});
