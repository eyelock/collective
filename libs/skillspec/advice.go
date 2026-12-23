package skillspec

import (
	"fmt"
	"strings"
)

// SeveritySuggestion is the advisory severity: best-practice coaching that is
// NOT part of the conformance contract. Validate never emits it and OK/Errors/
// Warnings ignore it, so the registry's accept/reject (error) and warn behaviour
// is untouched — only Advise produces suggestions.
const SeveritySuggestion Severity = "suggestion"

// Advisory body-length nudges. A skill body loads in full on every use, so a long
// one is a sign that detail belongs in references/ (progressive disclosure). The
// token figure is the conventional chars/4 approximation.
const (
	adviceMaxBodyLines  = 500
	adviceMaxBodyTokens = 5000
)

// Advise runs the advisory (best-practice) pass over a skill's decomposed parts.
// It is a deliberate SIBLING to Validate, kept out of the conformance set: every
// finding it returns is SeveritySuggestion and never gates a save. The checks
// distil the agentskills.io authoring guidance — a description that says what AND
// when, a description that isn't generic, and a body short enough to stay lean.
//
// Advise is pure and never panics; frontmatter may be nil.
func Advise(name string, frontmatter map[string]any, body []byte) []Finding {
	var out []Finding
	add := func(field, msg string) {
		out = append(out, Finding{Field: field, Message: msg, Severity: SeveritySuggestion})
	}

	if frontmatter == nil {
		frontmatter = map[string]any{}
	}

	if desc, ok := frontmatter["description"].(string); ok {
		lower := strings.ToLower(strings.TrimSpace(desc))
		if lower != "" {
			// (a) what AND when: a description an agent can route on names the
			// trigger ("use when…", "when the user…"), not just the capability.
			if !hasWhenClause(lower) {
				add("description", `say WHEN to use this skill, not just what it does — add a "use when…" clause so an agent knows when to reach for it`)
			}
			// (b) generic opener: "helps with X" / "a skill for X" give an agent
			// nothing to discriminate on — name the concrete job and trigger.
			if isGenericDescription(lower) {
				add("description", `reads as generic — replace "helps with…" / "a skill for…" with the specific task and when it applies`)
			}
		}
	}

	// (c) progressive disclosure: past ~500 lines or ~5000 tokens, push detail
	// into references/ and link to it so the always-loaded body stays lean.
	lines := strings.Count(string(body), "\n") + 1
	approxTokens := len(body) / 4
	if lines > adviceMaxBodyLines || approxTokens > adviceMaxBodyTokens {
		add("body", fmt.Sprintf(
			"is long (%d lines, ~%d tokens) — move detail into references/ and link to it so the skill body stays lean (progressive disclosure)",
			lines, approxTokens))
	}

	return out
}

// hasWhenClause reports whether a (lowercased) description tells the agent WHEN
// to use the skill, not only what it does. "when" covers "use when…", "when the
// user…", "whenever…"; "use this" covers "use this to/for…".
func hasWhenClause(lowerDesc string) bool {
	return strings.Contains(lowerDesc, "when") || strings.Contains(lowerDesc, "use this")
}

// isGenericDescription reports whether a (lowercased) description leans on the
// filler openers that carry no routing signal.
func isGenericDescription(lowerDesc string) bool {
	for _, p := range []string{
		"helps with", "help with", "helps you", "helps the",
		"a skill for", "a skill that", "skill for ",
		"helper for", "helper that", "utility for",
	} {
		if strings.Contains(lowerDesc, p) {
			return true
		}
	}
	return false
}
