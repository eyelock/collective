// Phase 4 Track B Step 3 — Discover: the collective's front door.
//
//	GET /discover[?q=…]   browse the collective's published agents and the
//	                      people behind them; "Ask this agent" points the
//	                      persistent Concierge drawer at that agent.
//
// The concierge mask and the onboarding guide are internal plumbing, so
// they're hidden from the browse list. Template agents (ADR-0095) are copy
// sources — admin-curated, never browsable here; every partner's own copy of
// them lists like any other agent, unless its owner has hidden it.
package main

import (
	"net/http"
	"net/url"
	"sort"
	"strings"
)

type DiscoverPage struct {
	basePage
	Query         string
	Agents        []discoverCard // the collective's browsable agents, one card per NAME
	Opportunities []Opportunity  // collective capability gaps any Partner can fill
	OppNote       string         // empty/error note for the Opportunities section
	Error         string
}

// discoverCard is one card on the Discover grid. ADR-0095 made agent names
// non-unique (every partner holds a copy of the demo agents), so same-named
// agents collapse into ONE card; the ask control becomes a picker of whose
// agent to ask when more than one member offers the name.
type discoverCard struct {
	Name        string
	Description string
	Variants    []discoverVariant // one per owner, sorted by owner
}

// discoverVariant is one owner's agent behind a collapsed card.
type discoverVariant struct {
	AgentID string
	Owner   string // username, or "the collective" for an ownerless row
}

// groupDiscoverCards collapses the filtered agent rows by name, preserving the
// listing's name order; variants sort by owner for a deterministic picker.
// Pure — unit-tested.
func groupDiscoverCards(agents []map[string]any) []discoverCard {
	byName := map[string]int{}
	out := []discoverCard{}
	for _, a := range agents {
		name := asString(a["name"])
		owner := asString(a["owner_username"])
		if owner == "" {
			owner = "the collective"
		}
		v := discoverVariant{AgentID: asString(a["agent_id"]), Owner: owner}
		if i, ok := byName[name]; ok {
			out[i].Variants = append(out[i].Variants, v)
			continue
		}
		byName[name] = len(out)
		out = append(out, discoverCard{Name: name, Description: asString(a["description"]), Variants: []discoverVariant{v}})
	}
	for i := range out {
		vs := out[i].Variants
		sort.Slice(vs, func(a, b int) bool { return vs[a].Owner < vs[b].Owner })
	}
	return out
}

func (s *server) handleDiscover(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	page := DiscoverPage{
		basePage: basePage{Title: "Discover", Me: sess, Section: "discover"},
		Query:    q,
	}

	path := "/v1/agents"
	if q != "" {
		path += "?q=" + url.QueryEscape(q)
	}
	rows, err := s.registryListAll(r.Context(), sess, path)
	if err != nil {
		page.Error = "Couldn't load the collective's agents right now."
		s.render(w, "discover.html", page)
		return
	}
	browsable := []map[string]any{}
	for _, a := range rows {
		name, _ := a["name"].(string)
		// The concierge (drawer) and onboarding-guide (welcome page) are
		// collective-owned UI plumbing reached from their own surfaces, never
		// browsed. Hide by name+scope — their ids differ per collective since
		// ADR-0094 (#222). agent-builder stays browsable (members open reviews
		// with it directly).
		if scope, _ := a["owner_scope"].(string); scope == "collective" &&
			(name == "concierge" || name == "onboarding-guide") {
			continue
		}
		// Templates are copy sources (ADR-0095) — admin console only; a
		// partner-hidden copy drops from every discovery surface (hide ≠ delete).
		if isTemplate, _ := a["is_template"].(bool); isTemplate {
			continue
		}
		if str(a["hidden_at"]) != "" {
			continue
		}
		// Test fixtures use the "-e2e" name suffix by convention (the E2E
		// harness seeds agents like "reviewer-e2e"). Hide them from the
		// browse list so dogfooders don't trip over them. They remain visible
		// on admin surfaces — this filter is Discover-only.
		if strings.HasSuffix(name, "-e2e") {
			continue
		}
		browsable = append(browsable, a)
	}
	page.Agents = groupDiscoverCards(browsable)

	// "Opportunities to fill" — collective capability gaps, shared so any Partner
	// can spot one and act on it. Best-effort: a failed read just leaves a note.
	// The browsable agents are threaded through so gaps already served by an
	// existing agent are curated out.
	page.Opportunities, page.OppNote = s.gatherGaps(r, sess, page.Agents)
	s.render(w, "discover.html", page)
}
