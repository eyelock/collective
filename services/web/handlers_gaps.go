// Capability-gap report — Phase 3 #7 (FR24), now folded into Discover.
//
// Collective-wide capability gaps (what the collective keeps being asked for but
// can't yet serve) are an OPPORTUNITY any Partner can fill, so they render as the
// "Opportunities to fill" section on /discover rather than a standalone page.
// gatherGaps is the shared read; the old /gaps URL now redirects to that section.
//
// A Partner's OWN unmet searches ("Looking for", FR25) live on /me — that's the
// per-Partner side and stays separate (gatherSuggestions, below).
package main

import (
	"net/http"
	"strconv"
	"strings"
)

// maxOpportunities caps the curated "Opportunities to fill" list.
const maxOpportunities = 6

// normPhrase lowercases and reduces a phrase to space-separated alphanumeric
// tokens, so two phrases compare on meaning rather than incidental case,
// spacing, or separators. Crucially this folds the agent-slug convention
// ("tell-me-a-joke") onto the natural phrase ("tell me a joke") so a gap and the
// agent that serves it compare equal.
func normPhrase(s string) string {
	var b strings.Builder
	prevSep := true // leading boundary, so we never emit a leading space
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevSep = false
			continue
		}
		// Any non-alphanumeric (space, hyphen, punctuation) is a separator;
		// collapse runs into a single space.
		if !prevSep {
			b.WriteByte(' ')
			prevSep = true
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// Opportunity is one collective capability gap, framed for the Discover
// "Opportunities to fill" section. The raw demand_signals dimensions are
// translated to user-friendly meaning here — no raw field names reach the UI.
type Opportunity struct {
	SampleQuery    string // the demand — what people keep asking for
	Total          int    // how often it's been asked
	StronglyWanted int    // probe_all_declined: asked, no agent could help
	NothingFound   int    // discover_empty: searched, nothing came back
	LastSeen       string
}

// gatherGaps reads the collective-wide demand report and maps each raw gap row
// to an Opportunity with friendly fields, then curates the list so it stays
// useful: it (a) dedups gaps by normalised phrase, (b) drops any gap already
// served by a browsable agent (its normalised phrase loosely matching that
// agent's name or description, containment either way), and (c) caps the result
// at maxOpportunities while preserving the report's ordering. browsable is the
// card list Discover already assembled. Best-effort: a failed read yields a
// nil slice plus a note for the section's empty/error state.
func (s *server) gatherGaps(r *http.Request, sess *session, browsable []discoverCard) (opps []Opportunity, note string) {
	resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/demand/report")
	if err != nil {
		return nil, "Capability gaps are unavailable right now."
	}

	// Normalised name/description phrases for every browsable agent, used to
	// drop gaps that an existing agent already serves.
	served := make([]string, 0, len(browsable)*2)
	for _, c := range browsable {
		if n := normPhrase(c.Name); n != "" {
			served = append(served, n)
		}
		if d := normPhrase(c.Description); d != "" {
			served = append(served, d)
		}
	}

	seen := map[string]bool{}
	for _, g := range listFromMap(resp, "gaps") {
		phrase := asString(g["sample_query"])
		norm := normPhrase(phrase)
		if norm == "" || seen[norm] {
			continue // (a) dedup by normalised phrase
		}
		if gapServed(norm, served) {
			continue // (b) drop gaps an existing agent already serves
		}
		seen[norm] = true
		opps = append(opps, Opportunity{
			SampleQuery:    phrase,
			Total:          asInt(g["total"]),
			StronglyWanted: asInt(g["probe_all_declined"]),
			NothingFound:   asInt(g["discover_empty"]),
			LastSeen:       asString(g["last_seen"]),
		})
		if len(opps) >= maxOpportunities {
			break // (c) cap, keeping the existing ordering
		}
	}
	return opps, ""
}

// gapServed reports whether the normalised gap phrase is loosely served by any
// agent phrase — a match in either direction (the gap contains an agent phrase
// or an agent phrase contains the gap). E.g. the seeded "tell me a joke" gap is
// served by the "tell-me-a-joke" agent (normalised "tell me a joke").
func gapServed(gap string, served []string) bool {
	for _, a := range served {
		if strings.Contains(gap, a) || strings.Contains(a, gap) {
			return true
		}
	}
	return false
}

// handleGapsRedirect keeps the retired /gaps URL alive as a muscle-memory
// redirect to the Discover "Opportunities to fill" section (remove-don't-
// deprecate).
func (s *server) handleGapsRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/discover#opportunities", http.StatusMovedPermanently)
}

// asString coerces a JSON-decoded value to a string for template-free fields.
func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// asInt coerces a JSON-decoded number (json.Unmarshal yields float64) to an int.
func asInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		if i, err := strconv.Atoi(n); err == nil {
			return i
		}
	}
	return 0
}

// gatherSuggestions reads the caller's "Looking for" prompts (FR25) — the
// per-Partner, opt-in side of gap awareness: advisory prompts from the caller's
// own recurring unmatched requests. Best-effort; a failed read yields a nil
// slice (the panel shows its empty state) plus a note. Extracted from the old
// standalone /suggestions handler so /me's "Looking for" tab reuses the read.
func (s *server) gatherSuggestions(r *http.Request, sess *session) (suggestions []map[string]any, note string) {
	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/suggestions"); err == nil {
		suggestions = listFromMap(resp, "suggestions")
	} else {
		note = "What you've been looking for is unavailable right now."
	}
	return suggestions, note
}
