// Gap-awareness detection (Phase 3 #7 — FR24/FR25).
//
// Pure functions that decide whether a discovery or probe represents *unmatched
// demand* — a request the collective currently can't serve. The Concierge calls
// these, and on a hit POSTs a signal to the gateway's /v1/demand/signals (which
// emits a demand.unmatched event; the logger lands it in demand_signals). Kept
// side-effect-free so they're unit-testable without the HTTP stack — this is
// the concierge package's first test surface.

export type SignalType = "probe-all-declined" | "discover-empty";

export interface DemandSignal {
  query_text: string;
  signal_type: SignalType;
  candidate_count: number;
}

// One probe result as seen by the Concierge: the gateway's HTTP status plus,
// when allowed, the agent's can_handle verdict.
export interface ProbeOutcome {
  http_status: number;
  result?: { can_handle?: boolean };
}

// A probe candidate counts as a match only when the gateway allowed the probe
// (200) AND the agent said it can handle the request. A denied probe (e.g. 403
// from an ACL) or an explicit can_handle:false is a decline — both are evidence
// of a gap, not a match.
function probeMatched(o: ProbeOutcome): boolean {
  return o.http_status === 200 && o.result?.can_handle === true;
}

// detectProbeGap returns a signal when a probe slate has no matching candidate.
// Empty query → no signal (nothing to learn from a blank probe). Zero
// candidates probed still counts as unmatched demand (candidate_count 0).
export function detectProbeGap(
  query: string,
  outcomes: ProbeOutcome[],
): DemandSignal | null {
  const q = query.trim();
  if (!q) return null;
  if (outcomes.some(probeMatched)) return null;
  return {
    query_text: q,
    signal_type: "probe-all-declined",
    candidate_count: outcomes.length,
  };
}

// detectDiscoverGap returns a signal when a text discovery matched no agents.
// This is the weaker signal (a keyword miss isn't always a true gap), but it's
// cheap and additive; reports (FR24) can weight it below probe-all-declined.
// record is false for a chat search, whose miss is not reported.
export function detectDiscoverGap(
  query: string,
  resultCount: number,
  record = true,
): DemandSignal | null {
  const q = query.trim();
  if (!record || !q) return null;
  if (resultCount > 0) return null;
  return { query_text: q, signal_type: "discover-empty", candidate_count: 0 };
}
