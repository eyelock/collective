package main

import (
	"math"
	"strings"
	"testing"
)

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestPartnerUsageSQL(t *testing.T) {
	owner := partnerUsageSQL("agent_owner")
	if !strings.Contains(owner, "a.owner_partner") || !strings.Contains(owner, "JOIN agents") {
		t.Errorf("agent_owner query should group by agent owner:\n%s", owner)
	}
	for _, m := range []string{"usage_proportional", "even", ""} {
		caller := partnerUsageSQL(m)
		if !strings.Contains(caller, "ua.caller_partner") || strings.Contains(caller, "owner_partner") {
			t.Errorf("method %q should group by caller:\n%s", m, caller)
		}
		// ADR-0046: an Associate's usage folds into their introducing Partner.
		if !strings.Contains(caller, "network_membership") || !strings.Contains(caller, "introducer_partner_id") {
			t.Errorf("method %q should attribute associate usage to the introducer:\n%s", m, caller)
		}
		if !strings.Contains(caller, "'associate'") {
			t.Errorf("method %q should only fold associate-tier edges:\n%s", m, caller)
		}
	}
}

func TestPartnerCostSQL(t *testing.T) {
	for _, m := range []string{"agent_owner", "usage_proportional", "even", ""} {
		q := partnerCostSQL(m)
		// Every variant sums the ledger's computed_cost split across the three
		// key_source buckets (ADR-0118/0119) — the true-cost basis, not counts.
		if !strings.Contains(q, "computed_cost") || strings.Contains(q, "interaction_count") {
			t.Errorf("method %q must sum computed_cost, not interactions:\n%s", m, q)
		}
		for _, src := range []string{"'platform'", "'collective'", "'partner'"} {
			if !strings.Contains(q, src) {
				t.Errorf("method %q missing key_source bucket %s:\n%s", m, src, q)
			}
		}
		// computed_cost is NUMERIC → cast to float8 for the wire (pgx numeric trap).
		if !strings.Contains(q, "::float8") {
			t.Errorf("method %q must cast computed_cost ::float8:\n%s", m, q)
		}
	}

	owner := partnerCostSQL("agent_owner")
	// agent_owner attributes agent rows to the owner, concierge rows to the caller.
	if !strings.Contains(owner, "ELSE u.owner_partner END") {
		t.Errorf("agent_owner must attribute agent rows to owner_partner:\n%s", owner)
	}
	for _, m := range []string{"usage_proportional", "even", ""} {
		caller := partnerCostSQL(m)
		// Caller attribution with the associate→introducer fold (ADR-0046/0049).
		if !strings.Contains(caller, "COALESCE(nm.introducer_partner_id, u.caller_partner)") {
			t.Errorf("method %q should attribute to the caller (folded):\n%s", m, caller)
		}
		if !strings.Contains(caller, "'associate'") || !strings.Contains(caller, "network_membership") {
			t.Errorf("method %q should fold only active associate edges:\n%s", m, caller)
		}
	}
}

// policy helpers keep the compute tests readable.
func passThrough(method string) distributionPolicy {
	return distributionPolicy{Method: method, MarkupMultiplier: 1.0, ConciergeAllocation: "even", Currency: "USD"}
}

func TestComputeDistribution(t *testing.T) {
	// Two partners, agent-attributable platform-key cost only (the common case).
	agentRows := func() []partnerCostRow {
		return []partnerCostRow{
			{PartnerID: "p1", Username: "kai", AgentPlatform: 0.03},
			{PartnerID: "p2", Username: "sam", AgentPlatform: 0.02},
		}
	}
	interactions := []partnerCost{
		{PartnerID: "p1", Username: "kai", Interactions: 3},
		{PartnerID: "p2", Username: "sam", Interactions: 2},
	}

	t.Run("calls with no price stay counted against who made them", func(t *testing.T) {
		rows := agentRows()
		rows[1].UnpricedCalls = 4
		for _, method := range []string{"usage_proportional", "even"} {
			d := computeDistribution(passThrough(method), rows, interactions)
			if d.Partners[0].UnpricedCalls != 0 || d.Partners[1].UnpricedCalls != 4 {
				t.Errorf("%s: unpriced calls wrong: %+v", method, d.Partners)
			}
		}
	})

	t.Run("usage_proportional bills each Partner their own true cost", func(t *testing.T) {
		d := computeDistribution(passThrough("usage_proportional"), agentRows(), interactions)
		if !approx(d.TotalCost, 0.05) || !approx(d.TotalTrueCost, 0.05) {
			t.Fatalf("totals wrong: billed %v true %v", d.TotalCost, d.TotalTrueCost)
		}
		if d.TotalInteractions != 5 {
			t.Errorf("interactions side should still flow through: %d", d.TotalInteractions)
		}
		if !approx(d.Partners[0].Cost, 0.03) || !approx(d.Partners[1].Cost, 0.02) {
			t.Errorf("per-partner billed wrong: %+v", d.Partners)
		}
	})

	t.Run("even splits the total true cost equally", func(t *testing.T) {
		d := computeDistribution(passThrough("even"), agentRows(), interactions)
		if !approx(d.TotalCost, 0.05) {
			t.Fatalf("total billed = %v, want 0.05", d.TotalCost)
		}
		for _, p := range d.Partners {
			if !approx(p.Cost, 0.025) {
				t.Errorf("even share = %v, want 0.025 (%s)", p.Cost, p.PartnerID)
			}
		}
	})

	t.Run("agent_owner uses each Partner's own attributed cost", func(t *testing.T) {
		d := computeDistribution(passThrough("agent_owner"), agentRows(), interactions)
		if !approx(d.Partners[0].Cost, 0.03) || !approx(d.Partners[1].Cost, 0.02) {
			t.Errorf("owner cost wrong: %+v", d.Partners)
		}
	})

	t.Run("markup_multiplier scales the platform bill, not the true cost", func(t *testing.T) {
		p := passThrough("usage_proportional")
		p.MarkupMultiplier = 2.0
		d := computeDistribution(p, agentRows(), interactions)
		if !approx(d.TotalCost, 0.10) || !approx(d.TotalTrueCost, 0.05) {
			t.Errorf("markup should double the bill only: billed %v true %v", d.TotalCost, d.TotalTrueCost)
		}
		if !approx(d.Partners[0].Cost, 0.06) {
			t.Errorf("p1 billed = %v, want 0.06", d.Partners[0].Cost)
		}
	})

	t.Run("BYOK partner-key cost bills 0 by default but shows as true cost", func(t *testing.T) {
		rows := []partnerCostRow{{PartnerID: "p1", Username: "kai", AgentPlatform: 0.05, AgentPartner: 0.03}}
		d := computeDistribution(passThrough("usage_proportional"), rows, nil)
		// Billed excludes the BYOK row (partner_key_markup 0); true cost includes it.
		if !approx(d.Partners[0].Cost, 0.05) {
			t.Errorf("BYOK row must not be billed: billed %v, want 0.05", d.Partners[0].Cost)
		}
		if !approx(d.Partners[0].TrueCost, 0.08) {
			t.Errorf("BYOK row must surface in true cost: %v, want 0.08", d.Partners[0].TrueCost)
		}
	})

	t.Run("collective-key cost bills 0 by default but shows as true cost", func(t *testing.T) {
		rows := []partnerCostRow{{PartnerID: "p1", AgentPlatform: 0.05, AgentCollective: 0.04}}
		d := computeDistribution(passThrough("usage_proportional"), rows, nil)
		if !approx(d.Partners[0].Cost, 0.05) || !approx(d.Partners[0].TrueCost, 0.09) {
			t.Errorf("collective-key default: billed %v (want 0.05) true %v (want 0.09)", d.Partners[0].Cost, d.Partners[0].TrueCost)
		}
	})

	t.Run("a collective-key tax is a value change (markup > 0 bills it)", func(t *testing.T) {
		p := passThrough("usage_proportional")
		p.CollectiveKeyMarkup = 1.0 // recover collective-key cost fully
		p.PartnerKeyMarkup = 0.5    // a small fee on BYOK
		rows := []partnerCostRow{{PartnerID: "p1", AgentPlatform: 0.05, AgentCollective: 0.04, AgentPartner: 0.02}}
		d := computeDistribution(p, rows, nil)
		// 0.05*1.0 + 0.04*1.0 + 0.02*0.5 = 0.10
		if !approx(d.Partners[0].Cost, 0.10) {
			t.Errorf("taxed bill = %v, want 0.10", d.Partners[0].Cost)
		}
		if !approx(d.Partners[0].TrueCost, 0.11) {
			t.Errorf("true cost unchanged by markup: %v, want 0.11", d.Partners[0].TrueCost)
		}
	})

	t.Run("concierge per_caller attributes the discovery row to its caller", func(t *testing.T) {
		rows := []partnerCostRow{
			{PartnerID: "p1", ConciergePlatform: 0.10},
			{PartnerID: "p2"},
		}
		p := passThrough("usage_proportional")
		p.ConciergeAllocation = "per_caller"
		d := computeDistribution(p, rows, nil)
		if !approx(d.Partners[0].Cost, 0.10) || !approx(d.Partners[1].Cost, 0) {
			t.Errorf("per_caller should bill the trigger only: %+v", d.Partners)
		}
	})

	t.Run("concierge even spreads the discovery pool across participants", func(t *testing.T) {
		rows := []partnerCostRow{
			{PartnerID: "p1", ConciergePlatform: 0.10},
			{PartnerID: "p2"},
		}
		d := computeDistribution(passThrough("usage_proportional"), rows, nil) // even is the default
		if !approx(d.Partners[0].Cost, 0.05) || !approx(d.Partners[1].Cost, 0.05) {
			t.Errorf("even concierge pool should split 0.10 → 0.05 each: %+v", d.Partners)
		}
	})

	t.Run("method (agent) and concierge dial are independent", func(t *testing.T) {
		// agent cost proportional to the caller; concierge cost split evenly.
		rows := []partnerCostRow{
			{PartnerID: "p1", AgentPlatform: 0.06, ConciergePlatform: 0.10},
			{PartnerID: "p2", AgentPlatform: 0.02},
		}
		d := computeDistribution(passThrough("usage_proportional"), rows, nil)
		// p1: 0.06 agent + 0.05 concierge-even = 0.11; p2: 0.02 + 0.05 = 0.07.
		if !approx(d.Partners[0].Cost, 0.11) || !approx(d.Partners[1].Cost, 0.07) {
			t.Errorf("mixed dials wrong: %+v", d.Partners)
		}
	})

	t.Run("interactions-only Partner shows volume with zero cost", func(t *testing.T) {
		d := computeDistribution(passThrough("usage_proportional"), nil,
			[]partnerCost{{PartnerID: "p9", Username: "noor", Interactions: 4}})
		if len(d.Partners) != 1 || d.Partners[0].Interactions != 4 || d.Partners[0].Cost != 0 {
			t.Errorf("interactions-only partner wrong: %+v", d.Partners)
		}
	})

	t.Run("no rows is safe (no divide-by-zero on even)", func(t *testing.T) {
		d := computeDistribution(passThrough("even"), nil, nil)
		if d.TotalInteractions != 0 || d.TotalCost != 0 || len(d.Partners) != 0 {
			t.Errorf("empty distribution wrong: %+v", d)
		}
	})

	t.Run("policy fields echo through", func(t *testing.T) {
		p := distributionPolicy{Method: "even", MarkupMultiplier: 1.2, CollectiveKeyMarkup: 0.3, PartnerKeyMarkup: 0.1, ConciergeAllocation: "per_caller", Currency: "GBP"}
		d := computeDistribution(p, agentRows(), nil)
		if d.Method != "even" || d.Currency != "GBP" || !approx(d.MarkupMultiplier, 1.2) ||
			!approx(d.CollectiveKeyMarkup, 0.3) || !approx(d.PartnerKeyMarkup, 0.1) || d.ConciergeAllocation != "per_caller" {
			t.Errorf("policy echo wrong: %+v", d)
		}
	})
}

// A ledger row that names nobody comes back with an empty PartnerID. Its cost
// stays in the totals under every policy and never becomes a Partner row.
func TestComputeDistributionUnattributed(t *testing.T) {
	rows := []partnerCostRow{
		{PartnerID: "", AgentPlatform: 4, ConciergePlatform: 6},
		{PartnerID: "p1", Username: "kai", AgentPlatform: 3},
		{PartnerID: "p2", Username: "sam", AgentPlatform: 1},
	}
	cases := []struct {
		name, method, concierge string
		kai, unattributed       float64
	}{
		{"nothing pooled", "usage_proportional", "per_caller", 3, 10},
		{"concierge pooled", "usage_proportional", "even", 6, 4},
		{"agent pool only", "even", "per_caller", 4, 6},
		{"everything pooled", "even", "even", 7, 0},
		{"by owner", "agent_owner", "per_caller", 3, 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := passThrough(tc.method)
			p.ConciergeAllocation = tc.concierge
			p.MarkupMultiplier = 2
			d := computeDistribution(p, rows, nil)
			if len(d.Partners) != 2 || !approx(d.Partners[0].TrueCost, tc.kai) {
				t.Fatalf("partners = %+v, want two with kai at %v", d.Partners, tc.kai)
			}
			if !approx(d.UnattributedTrueCost, tc.unattributed) || !approx(d.UnattributedCost, 2*tc.unattributed) {
				t.Errorf("unattributed = %v true %v billed, want %v", d.UnattributedTrueCost, d.UnattributedCost, tc.unattributed)
			}
			if !approx(d.TotalTrueCost, 14) || !approx(d.TotalCost, 28) {
				t.Errorf("totals = %v true %v billed, want 14 and 28", d.TotalTrueCost, d.TotalCost)
			}
		})
	}
}

// With nobody to share it, even a pooled cost is reported, not dropped.
func TestComputeDistributionOnlyUnattributed(t *testing.T) {
	d := computeDistribution(passThrough("even"),
		[]partnerCostRow{{AgentCollective: 1, AgentPartner: 2, ConciergePlatform: 5}}, nil)
	if len(d.Partners) != 0 || !approx(d.TotalTrueCost, 8) || !approx(d.UnattributedTrueCost, 8) || !approx(d.TotalCost, 5) {
		t.Errorf("got %+v", d)
	}
}

// NULL does not scan into a string, so neither query may return one.
func TestDistributionSQLNeverReturnsNullPartner(t *testing.T) {
	for _, m := range []string{"even", "usage_proportional", "agent_owner"} {
		if q := partnerCostSQL(m); !strings.Contains(q, "'') AS partner_id") {
			t.Errorf("method %q: cost partner_id can be NULL:\n%s", m, q)
		}
	}
	if q := partnerUsageSQL("agent_owner"); !strings.Contains(q, "COALESCE(a.owner_partner, ua.owner_partner)::text") {
		t.Errorf("agent_owner usage does not fall back for a collective-owned agent:\n%s", q)
	}
}

// A record the collective pays for (ADR-0156 §4) is shared evenly, whatever the
// method and the concierge allocation, and at its key source's markup.
func TestComputeDistributionCollectivePaid(t *testing.T) {
	rows := []partnerCostRow{
		// The runner: the collective-paid pool sits on their row, as caller.
		{PartnerID: "runner", SharedPlatform: 6, SharedCollective: 4},
		// Another member with spend of their own.
		{PartnerID: "other", AgentPlatform: 1},
	}
	for _, method := range []string{"usage_proportional", "agent_owner", "even"} {
		for _, allocation := range []string{"even", "per_caller"} {
			p := passThrough(method)
			p.ConciergeAllocation = allocation
			got := computeDistribution(p, rows, nil)
			own := map[bool]float64{true: 0.5, false: 0}[method == "even"]
			// Shares: half of 6 platform (billed) and half of 4 collective-key
			// (billed at its 0 markup, shown as true cost).
			want := map[string][2]float64{"runner": {3 + own, 5 + own}, "other": {3 + 1 - own, 5 + 1 - own}}
			for _, c := range got.Partners {
				if !approx(c.Cost, want[c.PartnerID][0]) || !approx(c.TrueCost, want[c.PartnerID][1]) {
					t.Errorf("%s/%s: %s billed %v, true %v; want %v", method, allocation, c.PartnerID, c.Cost, c.TrueCost, want[c.PartnerID])
				}
			}
			if !approx(got.TotalCost, 7) || !approx(got.TotalTrueCost, 11) || !approx(got.UnattributedTrueCost, 0) {
				t.Errorf("%s/%s: total %v, true %v, unattributed %v", method, allocation, got.TotalCost, got.TotalTrueCost, got.UnattributedTrueCost)
			}
		}
	}
}

// With nobody to share it between, a collective-paid record is reported as
// unattributed, never dropped.
func TestComputeDistributionCollectivePaidUnattributed(t *testing.T) {
	got := computeDistribution(passThrough("even"), []partnerCostRow{{SharedPlatform: 2}}, nil)
	if !approx(got.TotalCost, 2) || !approx(got.UnattributedCost, 2) || len(got.Partners) != 0 {
		t.Errorf("total %v, unattributed %v, partners %v", got.TotalCost, got.UnattributedCost, got.Partners)
	}
}
