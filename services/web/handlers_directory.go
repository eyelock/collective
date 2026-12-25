// Context directory (ADR-0096) — a first-class surface for finding a context to
// open: every collective member (Partner / Associate, ADR-0077) and every live
// agent, as ONE filterable list with tier/type filters (not tabs — the ADR-0092
// one-surface lesson).
//
//	GET /directory   the directory (requireAuth)
//
// Built from the REGISTRY (members + agents), never from interaction history —
// so by construction it lists only entities that currently resolve. The
// deleted-counterparty 404 class (the footer's fault) dies here: a name the
// registry no longer knows simply isn't on the list. /people/{handle} keeps its
// honest 404 for stale/direct links (NFR10); the directory just never offers a
// dead one.
//
// It is NOT the Network page (ADR-0096 §5): Network curates the caller's private
// rolodex + associate edges with management verbs; the directory is read-only
// "find a context to open" scoped to what the collective can serve. They
// cross-link, never merge — contractor cards (contacts, not openable contexts)
// stay on Network.
//
// Pagination (#599, CONTRIBUTING.md's web-consumption-pattern split):
//   - A single-tier filter (Partners/Associates/Agents) is one source, one
//     paginated query — real numbered pager (pager.go), same as Admin Members.
//     Agents is the exception: unlisted rows are dropped here, so every page
//     is read and the pager runs over what is left.
//   - The unfiltered "All" view mixes two independently-sorted sources
//     (people-group-entirely-before-agents-group, not an alphabetical
//     interleave) — a true merge-pager is real complexity for a rare case.
//     It stays a defensive-cap render instead: first page of each source,
//     concatenated, no page-N nav, "N+" chip counts when either source has
//     more (CONTRIBUTING.md's capped-count convention).
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"

	"github.com/eyelock/collective/libs/svcclient"
)

// directoryEntry is one openable context — a person or an agent.
type directoryEntry struct {
	// Handle is the resolvable identifier: a member's username, or an agent's
	// name.
	Handle string
	// Href is the row's opened-context destination, built server-side: people →
	// /people/<handle>; agents → /agents/<owner>/<name> (owner-qualified —
	// agent names are only unique per owner) or /agents/collective/<name> for
	// collective-scoped agents (ADR-0098). The directory tags ?from=directory
	// in the template, marking itself as the provenance.
	Href string
	// Display is the human-readable label (display name, falling back to handle).
	// No UUIDs ever reach the UI (standing product rule).
	Display string
	// Kind is "person" or "agent" — the type axis.
	Kind string
	// Tier is the filter/badge axis:
	//   person → "partner" | "associate" (ADR-0077, from the registry's member data)
	//   agent  → "agent" (partner-owned) | "collective" (collective-scoped, ADR-0094)
	Tier string
	// Owner is the agent's owner handle, when partner-owned — shown so an agent
	// reads as "by <owner>". Empty for people and for collective-scoped agents
	// (which belong to no partner).
	Owner string
}

// DirectoryPage backs templates/directory.html.
type DirectoryPage struct {
	basePage
	Entries []directoryEntry
	Notes   []string
	// Filter is the active type/tier filter, echoed so the chip marks itself
	// current: "" (everything) | "partners" | "associates" | "agents".
	Filter string
	// Counts for the filter chips — CountPartners/CountAssociates from
	// /v1/members/counts, CountAgents from the listed agents, always exact
	// regardless of the active filter or page.
	CountAll, CountPartners, CountAssociates, CountAgents int
	// Pager — a real numbered pager, populated only for a single-tier filter
	// (Partners/Associates/Agents). Empty (zero value) for the unfiltered
	// "All" view, which renders no page-N nav — see Capped.
	Pager Pager
	// Capped marks the unfiltered "All" view when at least one source has
	// more rows than its shown first page — the template renders "N+" rather
	// than implying the list end is where it happens to trail off.
	Capped bool
}

// directoryFilterValid is the small allow-list for the ?filter= chip.
func directoryFilterValid(v string) string {
	switch v {
	case "partners", "associates", "agents":
		return v
	default:
		return ""
	}
}

// handleDirectory renders the context directory. Best-effort per source — a
// failed read becomes a Note and drops that source's rows, never the whole
// page. It always renders 200.
func (s *server) handleDirectory(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	filter := directoryFilterValid(r.URL.Query().Get("filter"))

	page := DirectoryPage{
		basePage: basePage{Title: "Directory", Me: sess, Section: "directory"},
		Filter:   filter,
	}

	// Chip counts are always the full, exact breakdown — independent of
	// whichever filter/page is currently active, so a chip never lies about
	// what switching to it would show.
	partnerN, associateN, countNote := s.directoryTierCounts(r.Context(), sess)
	page.CountPartners = partnerN
	page.CountAssociates = associateN
	if countNote != "" {
		page.Notes = append(page.Notes, countNote)
	}
	// One read serves the chip, the rows and the pager, so they cannot disagree.
	agents, agentsNote := s.directoryAgents(r.Context(), sess)
	page.CountAgents = len(agents)
	if agentsNote != "" {
		page.Notes = append(page.Notes, agentsNote)
	}
	page.CountAll = page.CountPartners + page.CountAssociates + page.CountAgents

	switch filter {
	case "partners", "associates":
		tier := "partner"
		if filter == "associates" {
			tier = "associate"
		}
		entries, hdr, note := s.directoryMembersPage(r, sess, tier)
		page.Entries = entries
		if note != "" {
			page.Notes = append(page.Notes, note)
		} else {
			page.Pager = buildPager(r, "/directory", url.Values{"filter": {filter}}, "", svcclient.TotalCount(hdr), s.effectivePageSize(r.Context(), sess))
		}
	case "agents":
		limit := s.directoryPageSize(r, sess)
		page.Entries = pageOf(agents, r, limit)
		page.Pager = buildPager(r, "/directory", url.Values{"filter": {"agents"}}, "", len(agents), limit)
	default:
		people, peopleHdr, peopleNote := s.directoryMembersPage(r, sess, "")
		if peopleNote != "" {
			page.Notes = append(page.Notes, peopleNote)
		} else if svcclient.NextLink(peopleHdr) != "" {
			page.Capped = true
		}
		limit := s.directoryPageSize(r, sess)
		if len(agents) > limit {
			page.Capped = true
		}
		// People-group-entirely-before-agents-group (not an alphabetical
		// interleave) — see the package doc comment for why this makes the
		// capped concatenation coherent without a merge-pager.
		page.Entries = append(people, agents[:min(limit, len(agents))]...)
	}

	s.render(w, "directory.html", page)
}

// directoryTierCounts reads the Directory filter chips' Partners/Associates
// breakdown from GET /v1/members/counts (#599) — always the caller's full
// unfiltered visible set, independent of whichever chip is currently active.
func (s *server) directoryTierCounts(ctx context.Context, sess *session) (partner, associate int, note string) {
	body, err := s.registryGetJSON(ctx, sess, "/v1/members/counts")
	if err != nil {
		return 0, 0, "Couldn't load member counts right now."
	}
	if v, ok := body["partner"].(float64); ok {
		partner = int(v)
	}
	if v, ok := body["associate"].(float64); ok {
		associate = int(v)
	}
	return partner, associate, ""
}

// listedInDirectory reports whether an agent row has a Directory entry.
// ADR-0095: templates are copy sources, not openable contexts (they render in
// admin only); a partner-hidden copy drops from the directory.
func listedInDirectory(a map[string]any) bool {
	isTemplate, _ := a["is_template"].(bool)
	return str(a["name"]) != "" && !isTemplate && str(a["hidden_at"]) == ""
}

// directoryMembersPage fetches ONE page of the visibility-scoped member list
// (#599, ADR-0139) — tier="" for the unfiltered capped "All" view (mixed
// tiers, first page only), "partner"/"associate" for a filtered chip (pages
// over the filtered set via the registry's ?tier=, not a client-side slice of
// a mixed page). Forwards the request's own ?limit=/?offset= (the pager's
// cursor) straight through.
func (s *server) directoryMembersPage(r *http.Request, sess *session, tier string) ([]directoryEntry, http.Header, string) {
	q := url.Values{}
	if tier != "" {
		q.Set("tier", tier)
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		q.Set("limit", v)
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		q.Set("offset", v)
	}
	path := "/v1/members"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	resp, err := s.registry.CallResp(r.Context(), http.MethodGet, path, nil, registryIdentity(sess))
	if err != nil || resp.Status != http.StatusOK {
		return nil, nil, "Couldn't load members right now — the people list may be incomplete."
	}
	// ADR-0139 (#709): /v1/members is a bare array — never a {"members": …}
	// envelope, which unmarshals to nothing and renders a silently-empty page.
	var rows []map[string]any
	_ = json.Unmarshal(resp.Body, &rows)
	var out []directoryEntry
	for _, m := range rows {
		handle := str(m["username"])
		if handle == "" {
			continue
		}
		mtier := str(m["tier"])
		if mtier != "associate" {
			mtier = "partner" // default + forward-compat if the field is absent
		}
		out = append(out, directoryEntry{
			Handle:  handle,
			Href:    "/people/" + url.PathEscape(handle),
			Display: displayOrHandle(str(m["display_name"]), handle),
			Kind:    "person",
			Tier:    mtier,
		})
	}
	return out, resp.Header, ""
}

// directoryAgents returns every agent the Directory lists, by name. The
// registry's pages and X-Total-Count also hold templates and hidden copies,
// which have no row here, so every page is read, filtered and then paged here.
// owner_scope is read DEFENSIVELY (ADR-0094): a "collective" scope renders the
// agent as collective-scoped, under no partner; an absent field degrades to
// partner-owned, attributed to its owner.
func (s *server) directoryAgents(ctx context.Context, sess *session) ([]directoryEntry, string) {
	rows, err := s.registryListAll(ctx, sess, "/v1/agents")
	if err != nil {
		return nil, "Couldn't load agents right now — the agent list may be incomplete."
	}
	var out []directoryEntry
	for _, a := range rows {
		if !listedInDirectory(a) {
			continue
		}
		name := str(a["name"])
		e := directoryEntry{
			Handle:  name,
			Display: name,
			Kind:    "agent",
			Tier:    "agent",
		}
		// The opened-context URL is owner-qualified (ADR-0098): "collective"
		// is the reserved segment for collective-scoped agents; partner rows
		// always carry their owner's username (NOT NULL + join).
		if str(a["owner_scope"]) == "collective" {
			e.Tier = "collective"
			e.Href = "/agents/collective/" + url.PathEscape(name)
		} else {
			e.Owner = str(a["owner_username"])
			e.Href = "/agents/" + url.PathEscape(e.Owner) + "/" + url.PathEscape(name)
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Display < out[j].Display })
	return out, ""
}

// directoryPageSize is the request's ?limit=, else the caller's stored size.
func (s *server) directoryPageSize(r *http.Request, sess *session) int {
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		return v
	}
	return s.effectivePageSize(r.Context(), sess)
}

// pageOf is the slice of entries at the request's ?offset=, at most limit long.
func pageOf(entries []directoryEntry, r *http.Request, limit int) []directoryEntry {
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	offset = min(max(offset, 0), len(entries))
	return entries[offset : offset+min(limit, len(entries)-offset)]
}

// displayOrHandle returns the display name when present, else the handle —
// never an empty label, never a UUID.
func displayOrHandle(display, handle string) string {
	if display != "" {
		return display
	}
	return handle
}
