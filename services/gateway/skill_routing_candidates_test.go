package main

import (
	"testing"
)

// --- cheapestCandidates ------------------------------------------------------

func TestCheapestCandidates_SortsCheapestFirstAndCaps(t *testing.T) {
	catalogue := []ratedModel{
		{Vendor: "anthropic", Model: "claude-opus-4-8", Rate: 30},
		{Vendor: "anthropic", Model: "claude-sonnet-4-6", Rate: 18},
		{Vendor: "anthropic", Model: "claude-haiku-4-5", Rate: 6},
		{Vendor: "other", Model: "cheap-2", Rate: 4},
		{Vendor: "other", Model: "cheap-1", Rate: 2},
	}
	got := cheapestCandidates(catalogue, "anthropic", "claude-opus-4-8", 30, 3)
	if len(got) != 3 {
		t.Fatalf("expected 3 (capped), got %d: %+v", len(got), got)
	}
	if got[0].Model != "cheap-1" || got[1].Model != "cheap-2" || got[2].Model != "claude-haiku-4-5" {
		t.Fatalf("expected cheapest-first ordering, got %+v", got)
	}
}

func TestCheapestCandidates_ExcludesCurrentModel(t *testing.T) {
	catalogue := []ratedModel{
		{Vendor: "anthropic", Model: "claude-haiku-4-5", Rate: 6},
	}
	got := cheapestCandidates(catalogue, "anthropic", "claude-haiku-4-5", 6, 3)
	if len(got) != 0 {
		t.Fatalf("expected the currently-serving model excluded from its own candidate list, got %+v", got)
	}
}

func TestCheapestCandidates_NoCheaperModelYieldsNone(t *testing.T) {
	catalogue := []ratedModel{
		{Vendor: "anthropic", Model: "claude-opus-4-8", Rate: 30},
	}
	got := cheapestCandidates(catalogue, "anthropic", "claude-haiku-4-5", 6, 3)
	if len(got) != 0 {
		t.Fatalf("expected no candidates when nothing is cheaper than current, got %+v", got)
	}
}

func TestCheapestCandidates_ZeroCurrentRateYieldsNone(t *testing.T) {
	catalogue := []ratedModel{{Vendor: "anthropic", Model: "claude-haiku-4-5", Rate: 6}}
	got := cheapestCandidates(catalogue, "", "", 0, 3)
	if len(got) != 0 {
		t.Fatalf("expected no candidates with an unknown (zero) current rate, got %+v", got)
	}
}

// --- priceRatio / projectedMonthlySaving ------------------------------------

func TestPriceRatio(t *testing.T) {
	if got := priceRatio(6, 30); got != 0.2 {
		t.Fatalf("got %v, want 0.2", got)
	}
	if got := priceRatio(6, 0); got != 1 {
		t.Fatalf("zero current rate must yield ratio=1 (no saving), got %v", got)
	}
}

func TestProjectedMonthlySaving(t *testing.T) {
	if got := projectedMonthlySaving(1000, 0.2); got != 800 {
		t.Fatalf("got %v, want 800", got)
	}
	if got := projectedMonthlySaving(1000, 1.2); got != 0 {
		t.Fatalf("a ratio >= 1 (no cheaper model) must never yield a negative saving, got %v", got)
	}
}

// --- perCaseCostEstimate / sweepCostEstimate --------------------------------

func TestPerCaseCostEstimate_FallsBackWithNoHistory(t *testing.T) {
	if got := perCaseCostEstimate(0, 0); got != defaultPerCaseCostEstimate {
		t.Fatalf("got %v, want the platform default %v", got, defaultPerCaseCostEstimate)
	}
}

func TestPerCaseCostEstimate_UsesOwnHistoryWhenPresent(t *testing.T) {
	got := perCaseCostEstimate(10, 0.01)
	want := 0.01 * callsPerCaseApprox
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestSweepCostEstimate(t *testing.T) {
	if got := sweepCostEstimate(5, 2, 0.03); got != 0.3 {
		t.Fatalf("got %v, want 0.3", got)
	}
	if got := sweepCostEstimate(0, 2, 0.03); got != 0 {
		t.Fatalf("zero cases must estimate zero sweep cost, got %v", got)
	}
	if got := sweepCostEstimate(5, 0, 0.03); got != 0 {
		t.Fatalf("zero candidate models must estimate zero sweep cost, got %v", got)
	}
}

// --- isRoutingCandidate (the trigger itself) --------------------------------

func TestIsRoutingCandidate_ColdSkillNeverTrips(t *testing.T) {
	// Near-zero volume → near-zero window cost → near-zero projected saving,
	// which never clears any positive sweep cost. This is the YAGNI
	// structural guarantee, not a special-cased branch.
	saving := projectedMonthlySaving(0.02, 0.2) // a couple of calls' worth of cost
	sweepCost := sweepCostEstimate(5, 2, 0.03)
	if isRoutingCandidate(5, 2, saving, sweepCost) {
		t.Fatalf("a cold skill (near-zero window cost) must never trip the trigger")
	}
}

func TestIsRoutingCandidate_NoEvalSuiteNeverTrips(t *testing.T) {
	// Even with a huge projected saving, a skill with no eval suite
	// (nCases=0) can never become a candidate — permanently Static by
	// design (ADR-0159 Consequences).
	if isRoutingCandidate(0, 2, 100000, 0) {
		t.Fatalf("a skill with zero eval cases must never trip the trigger, regardless of saving")
	}
}

func TestIsRoutingCandidate_NoCandidateModelsNeverTrips(t *testing.T) {
	if isRoutingCandidate(5, 0, 100000, 0) {
		t.Fatalf("zero candidate models (nothing cheaper to prove) must never trip the trigger")
	}
}

func TestIsRoutingCandidate_HotSkillTrips(t *testing.T) {
	windowCost := 500.0 // a genuinely hot skill: $500/30d
	ratio := priceRatio(6, 30)
	saving := projectedMonthlySaving(windowCost, ratio)
	sweepCost := sweepCostEstimate(5, 2, 0.03) // $0.30
	if !isRoutingCandidate(5, 2, saving, sweepCost) {
		t.Fatalf("a hot skill with a big price gap must trip the trigger (saving=%v sweepCost=%v)", saving, sweepCost)
	}
}

func TestIsRoutingCandidate_SweepTooExpensiveForTheSaving(t *testing.T) {
	// A modest saving that doesn't clear a large sweep cost (many candidate
	// models × many cases) must not trip.
	saving := projectedMonthlySaving(1.0, 0.9) // tiny gap, tiny volume
	sweepCost := sweepCostEstimate(50, 3, 0.03)
	if isRoutingCandidate(50, 3, saving, sweepCost) {
		t.Fatalf("saving=%v must not clear sweepCost=%v", saving, sweepCost)
	}
}
