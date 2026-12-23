package skillspec

import (
	"strings"
	"testing"
)

// hasField reports whether any finding is for field with the given severity.
func hasFieldSeverity(fs []Finding, field string, sev Severity) bool {
	for _, f := range fs {
		if f.Field == field && f.Severity == sev {
			return true
		}
	}
	return false
}

func TestAdvise_DescriptionMissingWhenClause(t *testing.T) {
	fm := map[string]any{"description": "Reviews Go code for security issues."}
	got := Advise("code-review", fm, []byte("# body"))
	if !hasFieldSeverity(got, "description", SeveritySuggestion) {
		t.Fatalf("expected a description suggestion for a missing when-clause, got %+v", got)
	}
	// Every advisory finding must be a suggestion, never an error/warning — the
	// conformance contract stays untouched.
	for _, f := range got {
		if f.Severity != SeveritySuggestion {
			t.Errorf("advice emitted non-suggestion severity %q: %+v", f.Severity, f)
		}
	}
}

func TestAdvise_DescriptionWithWhenClause_NoWhenSuggestion(t *testing.T) {
	fm := map[string]any{"description": "Reviews Go code for security issues when the user shares a function or PR diff."}
	got := Advise("code-review", fm, []byte("# body"))
	for _, f := range got {
		if strings.Contains(f.Message, "say WHEN") {
			t.Errorf("did not expect a when-clause suggestion: %+v", got)
		}
	}
}

func TestAdvise_GenericDescription(t *testing.T) {
	fm := map[string]any{"description": "A skill for code review."}
	got := Advise("code-review", fm, []byte("# body"))
	var generic bool
	for _, f := range got {
		if strings.Contains(f.Message, "generic") {
			generic = true
		}
	}
	if !generic {
		t.Fatalf("expected a generic-description suggestion, got %+v", got)
	}
}

// "Helps with PDFs" — the live-tested case: a generic opener AND no when-clause,
// so it should draw both suggestions.
func TestAdvise_HelpsWithOpener(t *testing.T) {
	got := Advise("pdf-skill", map[string]any{"description": "Helps with PDFs"}, []byte("# body"))
	var generic, missingWhen bool
	for _, f := range got {
		if strings.Contains(f.Message, "generic") {
			generic = true
		}
		if strings.Contains(f.Message, "say WHEN") {
			missingWhen = true
		}
	}
	if !generic || !missingWhen {
		t.Fatalf("expected both generic + missing-when suggestions for %q, got %+v", "Helps with PDFs", got)
	}
}

func TestAdvise_LongBody(t *testing.T) {
	body := []byte(strings.Repeat("line\n", adviceMaxBodyLines+10))
	got := Advise("big-skill", map[string]any{"description": "Does X when Y."}, body)
	if !hasFieldSeverity(got, "body", SeveritySuggestion) {
		t.Fatalf("expected a body-length suggestion past %d lines, got %+v", adviceMaxBodyLines, got)
	}
}

func TestAdvise_ShortGoodSkill_NoSuggestions(t *testing.T) {
	fm := map[string]any{"description": "Reviews Go code for security issues when the user shares a function or PR diff."}
	got := Advise("code-review", fm, []byte("# Review\n\nDo the thing.\n"))
	if len(got) != 0 {
		t.Fatalf("expected no suggestions for a clean skill, got %+v", got)
	}
}

func TestAdvise_NilFrontmatter_NoPanic(t *testing.T) {
	_ = Advise("", nil, nil)
}

// Advise must never affect the conformance Result — sanity-check that the new
// severity is excluded from OK/Errors/Warnings accounting.
func TestSeveritySuggestion_ExcludedFromConformance(t *testing.T) {
	r := Result{Findings: []Finding{{Field: "description", Message: "x", Severity: SeveritySuggestion}}}
	if !r.OK() {
		t.Errorf("a suggestion-only result must be OK")
	}
	if len(r.Errors()) != 0 {
		t.Errorf("suggestions must not count as errors")
	}
	if len(r.Warnings()) != 0 {
		t.Errorf("suggestions must not count as warnings")
	}
}
