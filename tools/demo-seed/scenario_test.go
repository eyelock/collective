package main

import "testing"

// TestScenarioLoads guards against a YAML syntax error in the canonical
// scenario file (the kind of mistake that only otherwise surfaces mid-seed
// against a live stack).
func TestScenarioLoads(t *testing.T) {
	sc, err := loadScenario("scenario.yaml")
	if err != nil {
		t.Fatalf("loadScenario: %v", err)
	}
	if len(sc.Partners) == 0 {
		t.Fatal("expected at least one partner")
	}
}

// TestEveryPartnerHasASkill guards the "every persona should have a relevant
// seeded skill" narrative requirement — a persona with zero skills (like
// kai/noor before this) is a silent seed-data gap, not a deliberate choice.
func TestEveryPartnerHasASkill(t *testing.T) {
	sc, err := loadScenario("scenario.yaml")
	if err != nil {
		t.Fatalf("loadScenario: %v", err)
	}
	owners := map[string]bool{}
	for _, sk := range sc.Skills {
		owners[sk.Owner] = true
	}
	for _, p := range sc.Partners {
		if !owners[p.Ref] {
			t.Errorf("partner %q has no seeded skill", p.Ref)
		}
	}
}

// TestScheduleSpineCoverage guards the schedule-spine seed content: every
// persona needs at least one weekly availability window (or bookings against
// them have nothing to land on), every persona should be involved (as booker
// or bookee) in a handful of bookings, and every booking lifecycle state
// should appear at least once — a silent gap here is exactly how the spine
// went completely unseeded before this.
func TestScheduleSpineCoverage(t *testing.T) {
	sc, err := loadScenario("scenario.yaml")
	if err != nil {
		t.Fatalf("loadScenario: %v", err)
	}

	windowOwners := map[string]bool{}
	for _, w := range sc.Availability {
		windowOwners[w.Owner] = true
	}
	for _, p := range sc.Partners {
		if !windowOwners[p.Ref] {
			t.Errorf("partner %q has no seeded availability window", p.Ref)
		}
	}

	const minInvolvement = 3
	involvement := map[string]int{}
	states := map[string]int{}
	for _, b := range sc.Bookings {
		involvement[b.Booker]++
		involvement[b.Bookee]++
		state := b.State
		if state == "" {
			state = "hold"
		}
		states[state]++
	}
	for _, p := range sc.Partners {
		if involvement[p.Ref] < minInvolvement {
			t.Errorf("partner %q is only involved in %d bookings, want at least %d", p.Ref, involvement[p.Ref], minInvolvement)
		}
	}
	for _, want := range []string{"hold", "confirmed", "declined", "cancelled", "escalated"} {
		if states[want] == 0 {
			t.Errorf("no booking has state %q", want)
		}
	}
}

// TestReviewStateCoverage guards that every review lifecycle status appears
// at least once. 'expired' has no live API trigger — it must be seeded via
// backdate.reviews.<ref>.expire, so this also confirms that path is wired for
// at least one review.
func TestReviewStateCoverage(t *testing.T) {
	sc, err := loadScenario("scenario.yaml")
	if err != nil {
		t.Fatalf("loadScenario: %v", err)
	}
	openerCounts := map[string]int{}
	resolvedCount, openCount := 0, 0
	for _, rev := range sc.Reviews {
		openerCounts[rev.Opener]++
		if rev.Resolve {
			resolvedCount++
		} else {
			openCount++
		}
	}
	if resolvedCount == 0 {
		t.Error("no review has resolve: true")
	}
	if openCount == 0 {
		t.Error("no review is left open (resolve: false)")
	}
	expired := false
	for ref, bt := range sc.Backdate.Reviews {
		if bt.Expire {
			expired = true
			if _, ok := findReview(sc, ref); !ok {
				t.Errorf("backdate.reviews.%s.expire is set but no review has that ref", ref)
			}
		}
	}
	if !expired {
		t.Error("no review is backdated with expire: true — the 'expired' status is never reached")
	}
	const minOpener = 1
	for _, p := range sc.Partners {
		if openerCounts[p.Ref] < minOpener {
			t.Errorf("partner %q never opens a review", p.Ref)
		}
	}
}

func findReview(sc *Scenario, ref string) (ReviewSpec, bool) {
	for _, rev := range sc.Reviews {
		if rev.Ref == ref {
			return rev, true
		}
	}
	return ReviewSpec{}, false
}

// TestConsultancyStateCoverage guards that every consultancy lifecycle status
// (proposed/accepted/declined/resolved) appears at least once — the
// 'declined' state had no seed coverage before this.
func TestConsultancyStateCoverage(t *testing.T) {
	sc, err := loadScenario("scenario.yaml")
	if err != nil {
		t.Fatalf("loadScenario: %v", err)
	}
	var proposed, accepted, declined, resolved int
	for _, c := range sc.Consultancies {
		switch {
		case c.Decline:
			declined++
		case c.Resolve:
			resolved++
		case c.Accept:
			accepted++
		default:
			proposed++
		}
		if c.Accept && c.Decline {
			t.Errorf("consultancy %q sets both accept and decline", c.Ref)
		}
	}
	for state, n := range map[string]int{"proposed": proposed, "accepted": accepted, "declined": declined, "resolved": resolved} {
		if n == 0 {
			t.Errorf("no consultancy reaches the %q state", state)
		}
	}
}

// TestSkillBundleCoverage guards the richer skills/agents/bundles content:
// every persona needs at least one skill that's actually ATTACHED to an
// agent (not just sitting unused in the workspace library) and at least one
// skill bundle (plugin). kai and noor specifically need their own agent —
// before this, kai's only agents were the two toy demo agents and noor had
// none at all, so neither could carry a skill that does anything.
func TestSkillBundleCoverage(t *testing.T) {
	sc, err := loadScenario("scenario.yaml")
	if err != nil {
		t.Fatalf("loadScenario: %v", err)
	}

	attachedOwners := map[string]bool{}
	for _, sk := range sc.Skills {
		if len(sk.AttachTo) > 0 {
			attachedOwners[sk.Owner] = true
		}
	}
	for _, p := range sc.Partners {
		if !attachedOwners[p.Ref] {
			t.Errorf("partner %q has no skill attached to an agent", p.Ref)
		}
	}

	pluginOwners := map[string]bool{}
	for _, pl := range sc.Plugins {
		pluginOwners[pl.Owner] = true
	}
	for _, p := range sc.Partners {
		if !pluginOwners[p.Ref] {
			t.Errorf("partner %q has no seeded skill bundle (plugin)", p.Ref)
		}
	}

	agentOwners := map[string]bool{"kai": true, "noor": true}
	for _, a := range sc.Agents {
		delete(agentOwners, a.Owner)
	}
	for owner := range agentOwners {
		t.Errorf("expected a seeded agent for %q (previously had none reflecting their actual role)", owner)
	}

	// AttachTo and PrimaryAgent refs must resolve to either a migration-seeded
	// baseline agent (referenced elsewhere via reviews/consultancies/questions)
	// or one created in sc.Agents — otherwise the runner fails at seed time.
	knownAgents := map[string]bool{}
	for _, a := range sc.Agents {
		knownAgents[a.Owner+"/"+a.Name] = true
	}
	for _, rev := range sc.Reviews {
		knownAgents[rev.Agent] = true
	}
	for _, c := range sc.Consultancies {
		knownAgents[c.Agent] = true
	}
	for _, q := range sc.Questions {
		knownAgents[q.Agent] = true
	}
	for _, sk := range sc.Skills {
		for _, ref := range sk.AttachTo {
			if !knownAgents[ref] {
				t.Errorf("skill %q attaches to unresolved agent ref %q", sk.Name, ref)
			}
		}
	}
	for _, pl := range sc.Plugins {
		if pl.PrimaryAgent == "" {
			continue
		}
		if ref := pl.Owner + "/" + pl.PrimaryAgent; !knownAgents[ref] {
			t.Errorf("plugin %q primary_agent resolves to unresolved agent ref %q", pl.Name, ref)
		}
	}
}
