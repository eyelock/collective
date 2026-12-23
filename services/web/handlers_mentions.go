// @-mention candidates — a single collective-wide source for the compose
// autocomplete that now backs (almost) every textarea. The base-template JS
// fetches this once and caches it, so individual pages don't each pay to
// assemble the list. Candidates carry a kind ("member" | "agent") so the
// dropdown can show whether you're tagging a person or an agent.
package main

import (
	"encoding/json"
	"net/http"
	"sort"
)

type mentionCandidate struct {
	Handle string `json:"handle"`
	Kind   string `json:"kind"` // "member" | "agent"
}

// mentionCandidateList assembles every collective member (by username) plus
// every agent (by name). Deduped by handle (members win on collision), sorted
// by handle. Best-effort: a failed upstream read just yields fewer suggestions.
func (s *server) mentionCandidateList(r *http.Request, sess *session) []mentionCandidate {
	seen := map[string]bool{}
	out := []mentionCandidate{}
	add := func(handle, kind string) {
		if handle != "" && !seen[handle] {
			seen[handle] = true
			out = append(out, mentionCandidate{Handle: handle, Kind: kind})
		}
	}
	if members, err := s.allMembers(r.Context(), sess); err == nil {
		for _, m := range members {
			// ADR-0099: only mentions that can land are offered — partners, plus
			// the caller's OWN associates (a mention is the draw-in verb; anyone
			// else's associate would silently resolve to nothing at the gateway).
			if str(m["tier"]) == "associate" && m["introduced_by_me"] != true {
				continue
			}
			if u, _ := m["username"].(string); u != "" {
				add(u, "member")
			}
		}
	}
	if rows, err := s.registryListAll(r.Context(), sess, "/v1/agents"); err == nil {
		for _, a := range rows {
			if n, _ := a["name"].(string); n != "" {
				add(n, "agent")
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Handle < out[j].Handle })
	return out
}

// handleMentionCandidates serves the candidate list as JSON for the compose
// autocomplete. Auth is required (it's mounted behind requireAuth).
func (s *server) handleMentionCandidates(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"candidates": s.mentionCandidateList(r, sess)})
}
