package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun_PassAndFail(t *testing.T) {
	profile := `mode: set
github.com/eyelock/collective/x/a.go:10.1,10.10 1 1
github.com/eyelock/collective/x/a.go:20.1,20.10 1 0
`
	// Change line 10 (covered) only → 100% → pass.
	diffPass := "+++ b/x/a.go\n@@ -10 +10 @@\n+\tcovered := true\n"
	var bufP bytes.Buffer
	if !run(&bufP, profile, diffPass, "origin/develop", 60, nil) {
		t.Errorf("expected pass; output:\n%s", bufP.String())
	}
	if !strings.Contains(bufP.String(), "✓") {
		t.Errorf("pass output missing ✓: %s", bufP.String())
	}

	// Change line 20 (uncovered) only → 0% → fail, and name the line.
	diffFail := "+++ b/x/a.go\n@@ -20 +20 @@\n+\tuncovered := true\n"
	var bufF bytes.Buffer
	if run(&bufF, profile, diffFail, "origin/develop", 60, nil) {
		t.Errorf("expected fail; output:\n%s", bufF.String())
	}
	out := bufF.String()
	if !strings.Contains(out, "FAILED") || !strings.Contains(out, "x/a.go") || !strings.Contains(out, "20") {
		t.Errorf("fail output should name the uncovered line: %s", out)
	}
}

func TestRun_NothingCoverablePasses(t *testing.T) {
	// Changed line hits no block → vacuously passing even at a high threshold.
	var buf bytes.Buffer
	if !run(&buf, "mode: set\n", "+++ b/x/a.go\n@@ -1 +1 @@\n+// a comment\n", "origin/main", 90, nil) {
		t.Errorf("docs-only change should pass; output:\n%s", buf.String())
	}
}

func TestParseProfile_StripsModulePrefixAndReadsBlocks(t *testing.T) {
	prof := `mode: set
github.com/eyelock/collective/services/meter/usage_grouped.go:44.55,48.16 3 1
github.com/eyelock/collective/services/meter/usage_grouped.go:122.80,130.2 5 0
github.com/eyelock/collective/libs/auth/calltoken.go:114.90,149.2 12 2
not a profile line — ignored
`
	got := parseProfile(prof)
	meter := got["services/meter/usage_grouped.go"]
	if len(meter) != 2 {
		t.Fatalf("meter blocks = %d, want 2", len(meter))
	}
	if meter[0].start != 44 || meter[0].end != 48 || !meter[0].covered {
		t.Errorf("block0 = %+v", meter[0])
	}
	if meter[1].start != 122 || meter[1].end != 130 || meter[1].covered {
		t.Errorf("block1 = %+v (count 0 → not covered)", meter[1])
	}
	if _, ok := got["libs/auth/calltoken.go"]; !ok {
		t.Error("libs path not prefix-stripped")
	}
}

func TestParseDiff_NewSideLines(t *testing.T) {
	diff := `diff --git a/services/meter/usage_grouped.go b/services/meter/usage_grouped.go
--- a/services/meter/usage_grouped.go
+++ b/services/meter/usage_grouped.go
@@ -44,0 +45,3 @@ func buildGroupedQuery() {
+	case "week":
+		groupCol = "x"
+		orderBy = "y"
@@ -120,1 +130 @@ func other() {
+	changed := true
`
	got := parseDiff(diff)
	lines := got["services/meter/usage_grouped.go"]
	for _, want := range []int{45, 46, 47, 130} {
		if !lines[want] {
			t.Errorf("line %d not marked changed", want)
		}
	}
	if lines[44] || lines[48] {
		t.Error("lines outside the hunks should not be marked")
	}
}

func TestComputeDiffCoverage(t *testing.T) {
	blocks := map[string][]block{
		"a.go": {
			{start: 10, end: 12, covered: true},  // covered region
			{start: 20, end: 22, covered: false}, // uncovered region
		},
	}
	changed := map[string]map[int]bool{
		"a.go": {
			11: true, // inside covered → covered
			21: true, // inside uncovered → coverable, not covered
			99: true, // outside any block (comment/decl) → not coverable
		},
		"untracked.go": {5: true}, // no coverage data → skipped
	}
	r := computeDiffCoverage(changed, blocks, nil)
	if r.coverable != 2 {
		t.Errorf("coverable = %d, want 2 (lines 11 + 21; 99 not coverable)", r.coverable)
	}
	if r.covered != 1 {
		t.Errorf("covered = %d, want 1 (line 11)", r.covered)
	}
	if r.pct() != 50 {
		t.Errorf("pct = %.1f, want 50", r.pct())
	}
	if got := r.uncovered["a.go"]; len(got) != 1 || got[0] != 21 {
		t.Errorf("uncovered = %v, want [21]", got)
	}
}

func TestComputeDiffCoverage_NothingCoverableIsVacuouslyPassing(t *testing.T) {
	// A docs-only / pure-declaration change: changed lines hit no coverage block.
	r := computeDiffCoverage(
		map[string]map[int]bool{"a.go": {1: true, 2: true}},
		map[string][]block{"a.go": {{start: 50, end: 60, covered: true}}},
		nil,
	)
	if r.coverable != 0 || r.pct() != 100 {
		t.Errorf("coverable=%d pct=%.1f, want 0 / 100", r.coverable, r.pct())
	}
}

func TestComputeDiffCoverage_LineInOverlappingBlocksCoveredIfAnyCovered(t *testing.T) {
	blocks := map[string][]block{"a.go": {
		{start: 5, end: 15, covered: false},
		{start: 10, end: 12, covered: true}, // overlaps; covered
	}}
	r := computeDiffCoverage(map[string]map[int]bool{"a.go": {11: true}}, blocks, nil)
	if r.covered != 1 || r.coverable != 1 {
		t.Errorf("overlapping: covered=%d coverable=%d, want 1/1", r.covered, r.coverable)
	}
}

func TestComputeDiffCoverage_ExcludesSeamFiles(t *testing.T) {
	// review_store.go's uncovered SQL is excluded (ADR-0036) → it neither counts
	// nor drags the percentage; only the handler logic in reviews.go is measured.
	blocks := map[string][]block{
		"services/gateway/review_store.go": {{start: 10, end: 20, covered: false}},
		"services/gateway/reviews.go":      {{start: 5, end: 8, covered: true}},
	}
	changed := map[string]map[int]bool{
		"services/gateway/review_store.go": {12: true}, // uncovered SQL, but excluded
		"services/gateway/reviews.go":      {6: true},  // covered logic → counts
	}
	r := computeDiffCoverage(changed, blocks, []string{"*_store.go", "main.go"})
	if r.excludedFiles != 1 {
		t.Errorf("excludedFiles = %d, want 1", r.excludedFiles)
	}
	if r.coverable != 1 || r.covered != 1 || r.pct() != 100 {
		t.Errorf("seam excluded: coverable=%d covered=%d pct=%.1f, want 1/1/100", r.coverable, r.covered, r.pct())
	}
}

func TestExcluded(t *testing.T) {
	patterns := []string{"*_store.go", "main.go", "gen/*.go"}
	cases := map[string]bool{
		"services/gateway/review_store.go": true,  // basename matches *_store.go
		"services/web/main.go":             true,  // basename matches main.go
		"gen/foo.go":                       true,  // path glob (contains '/')
		"services/gateway/reviews.go":      false, // handler logic — measured
		"services/gateway/runtime.go":      false,
		"deep/gen/foo.go":                  false, // gen/*.go is anchored, not a basename rule
	}
	for p, want := range cases {
		if got := excluded(p, patterns); got != want {
			t.Errorf("excluded(%q) = %v, want %v", p, got, want)
		}
	}
}
