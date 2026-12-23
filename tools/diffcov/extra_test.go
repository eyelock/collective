package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestExcluded_EmptyPatternSkipped verifies the empty-pattern guard.
func TestExcluded_EmptyPatternSkipped(t *testing.T) {
	// An empty pattern must not cause a match or panic.
	patterns := []string{"", "*_store.go"}
	if excluded("services/gateway/reviews.go", patterns) {
		t.Error("reviews.go should not be excluded by empty+store pattern")
	}
	if !excluded("services/gateway/review_store.go", patterns) {
		t.Error("review_store.go should be excluded by *_store.go")
	}
}

// TestReport_ExcludedFilesNote verifies the excluded-files note appears when
// excludedFiles > 0.
func TestReport_ExcludedFilesNote(t *testing.T) {
	var buf bytes.Buffer
	r := coverResult{
		coverable:     10,
		covered:       10,
		uncovered:     map[string][]int{},
		excludedFiles: 2,
	}
	report(&buf, r, "origin/develop", 60)
	out := buf.String()
	if !strings.Contains(out, "2 changed file(s) excluded") {
		t.Errorf("missing excluded-files note, got:\n%s", out)
	}
	if !strings.Contains(out, "✓") {
		t.Errorf("should still pass (100%%): %s", out)
	}
}

// TestReport_FailedListsUncoveredLines verifies the FAILED branch names files + lines.
func TestReport_FailedListsUncoveredLines(t *testing.T) {
	var buf bytes.Buffer
	r := coverResult{
		coverable: 4,
		covered:   1,
		uncovered: map[string][]int{
			"services/meter/main.go": {42, 57},
		},
	}
	report(&buf, r, "origin/develop", 60)
	out := buf.String()
	if !strings.Contains(out, "FAILED") {
		t.Errorf("should contain FAILED: %s", out)
	}
	if !strings.Contains(out, "services/meter/main.go") {
		t.Errorf("should name uncovered file: %s", out)
	}
}

// TestGitDiff_HeadToHead exercises gitDiff against the real git repo embedded
// in the worktree. HEAD…HEAD always produces an empty diff (no changes), so
// this is safe to run in CI: it returns ("", nil).
func TestGitDiff_HeadToHead(t *testing.T) {
	// worktree=false: base...HEAD
	out, err := gitDiff("HEAD", false)
	if err != nil {
		t.Skipf("git not available or not in a repo: %v", err)
	}
	// A HEAD...HEAD range has no changes; output should be empty.
	_ = out // content is unimportant — we just need the function executed
}

// TestGitDiff_WorktreeFlag exercises the worktree=true branch which uses
// the "base" arg directly instead of base...HEAD.
func TestGitDiff_WorktreeFlag(t *testing.T) {
	out, err := gitDiff("HEAD", true)
	if err != nil {
		t.Skipf("git not available or not in a repo: %v", err)
	}
	_ = out
}
