// Screen 2 for an *agent* — a context you open (ADR-0098), the agent twin of
// handlers_context.go: the agent's identity (name, owner or collective badge,
// description) plus every collaboration between the caller and THIS agent.
//
//	GET /agents/{owner}/{name}   one agent's context (requireAuth)
//
// The URL mirrors the database's unique keys (ADR-0098): agent names are
// unique per owner — (collective_id, owner_partner, name) — so the owner is in
// the path; the reserved segment "collective" addresses collective-owned
// agents, whose names are collective-unique (ADR-0094). Resolution is exact
// (owner segment + name). An unknown pair renders the graceful "unknown agent"
// page with an honest 404 (NFR10 symmetry with /people), and any dead source
// degrades to a Note.
package main

import (
	"context"
	"net/http"
	"net/url"
	"sort"
)

// AgentContextView backs the identity half of templates/agent_context.html.
type AgentContextView struct {
	OwnerSegment string // the {owner} path segment: a username or "collective"
	Name         string // the {name} path segment
	AgentID      string
	Description  string
	OwnerScope   string // "partner" | "collective" (ADR-0094)
}

// Found reports whether the (owner, name) pair resolved to a live agent.
func (v AgentContextView) Found() bool { return v.AgentID != "" }

// AgentContextPage backs templates/agent_context.html.
type AgentContextPage struct {
	basePage
	View    AgentContextView
	Collabs []Collab
	Notes   []string
	Medium  string                 // within-context medium filter: "" | "talk" | "tasks" | "store"
	From    contextProvenance      // where the user came from (ADR-0098) — drives Section + back link
	Review  *AgentNominationReview // set when the caller may review a pending nomination of THIS agent (ADR-0109)
}

// AgentNominationReview is the pending agent-nomination an admin viewing this
// agent may act on (ADR-0109). The agent page doubles as the review surface, so
// a collective admin can try the agent ("Ask this agent") and approve/decline it
// in place instead of bouncing back to the queue.
type AgentNominationReview struct {
	NominationID string
	IsTemplate   bool
	Rationale    string
	NominatedBy  string
}

// handleAgentContextPage renders Screen 2 for the agent named by
// {owner}/{name}. Mirrors handleContextPage: resolve, assemble, medium-filter,
// honest status.
func (s *server) handleAgentContextPage(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	owner := r.PathValue("owner")
	name := r.PathValue("name")

	view, notes := s.agentContextFor(r.Context(), sess, owner, name)

	var collabs []Collab
	if view.Found() {
		between, ns := s.collabsWithAgent(r.Context(), sess, view)
		collabs = between
		notes = append(notes, ns...)
		s.markStoreMedium(r.Context(), sess, collabs)
	}

	medium := r.URL.Query().Get("medium")
	if medium != "" {
		filtered := make([]Collab, 0, len(collabs))
		for _, c := range collabs {
			if c.HasMedium(medium) {
				filtered = append(filtered, c)
			}
		}
		collabs = filtered
	}

	// Most-recently-updated first (RFC3339 sorts lexically; empties sink).
	sort.SliceStable(collabs, func(i, j int) bool { return collabs[i].Updated > collabs[j].Updated })

	// Unknown (or withdrawn — indistinguishable, NFR10) is a real 404: the
	// graceful page is the body, the status tells the truth.
	status := http.StatusOK
	if !view.Found() {
		status = http.StatusNotFound
	}
	// If this agent has a pending nomination and the caller may review it, the
	// page doubles as the review surface (ADR-0109): banner + approve/decline.
	var review *AgentNominationReview
	if view.Found() {
		review = s.pendingNominationReview(r.Context(), sess, view)
	}

	from := contextOwnerFrom(r)
	s.renderStatus(w, "agent_context.html", status, AgentContextPage{
		basePage: basePage{Title: name, Me: sess, Section: from.Section},
		View:     view,
		Collabs:  collabs,
		Notes:    notes,
		Medium:   medium,
		From:     from,
		Review:   review,
	})
}

// pendingNominationReview returns the pending agent-nomination for THIS agent
// when the caller may review it — a collective admin (ADR-0109). The agent page
// doubles as the review surface (try it, then approve/decline in place). The
// registry gates the queue read on agent:manage_collective, so a non-admin's
// read 403s and yields nil — the affordance simply doesn't appear. A
// collective-owned agent has no pending nomination by construction, so we don't
// even ask. Best-effort: any read error leaves the page a plain agent context.
func (s *server) pendingNominationReview(ctx context.Context, sess *session, view AgentContextView) *AgentNominationReview {
	if view.OwnerScope != "partner" {
		return nil
	}
	// /v1/ownership-transfers IS paginated server-side (httpx.ParseLimitOffset);
	// registryListAll follows Link: rel="next" to exhaustion so a queue past one
	// page can't make this agent's own pending nomination silently invisible
	// (the single-fetch call this replaced did exactly that — same bug fixed
	// for nominations.html's two lists and marketplace_requests.html, #768).
	rows, err := s.registryListAll(ctx, sess, "/v1/ownership-transfers?status=pending")
	if err != nil {
		return nil
	}
	for _, n := range rows {
		if str(n["agent_id"]) != view.AgentID {
			continue
		}
		isTemplate, _ := n["is_template"].(bool)
		return &AgentNominationReview{
			NominationID: str(n["nomination_id"]),
			IsTemplate:   isTemplate,
			Rationale:    str(n["rationale"]),
			NominatedBy:  str(n["nominated_by_username"]),
		}
	}
	return nil
}

// collectiveAgentID resolves a collective-owned platform agent (concierge,
// onboarding-guide, tell-me-a-joke, …) to its id in the caller's collective by
// name. ADR-0094 made these collective-owned, so their ids differ per
// collective and must never be hardcoded (#222). Returns "" if unresolved.
func (s *server) collectiveAgentID(ctx context.Context, sess *session, name string) string {
	view, _ := s.agentContextFor(ctx, sess, "collective", name)
	return view.AgentID
}

// agentContextFor resolves {owner}/{name} to a live agent via the registry's
// agent list (which excludes withdrawn agents by construction). The match is
// exact: owner segment "collective" matches collective-scoped agents by name;
// any other segment matches that owner's agent of that name. Best-effort — a
// dead registry leaves the view unresolved with a Note.
func (s *server) agentContextFor(ctx context.Context, sess *session, owner, name string) (AgentContextView, []string) {
	view := AgentContextView{OwnerSegment: owner, Name: name}
	var notes []string
	if owner == "" || name == "" {
		return view, notes
	}

	// ?q= narrows the list server-side (name/description ILIKE); the exact
	// match below picks the row. limit=100 is the registry's cap.
	q := url.Values{"q": []string{name}, "limit": []string{"100"}}
	rows, _, err := s.registryGetArray(ctx, sess, "/v1/agents?"+q.Encode())
	if err != nil {
		return view, append(notes, "The agent registry is unavailable right now.")
	}
	for _, a := range rows {
		if str(a["name"]) != name {
			continue
		}
		scope := str(a["owner_scope"])
		if owner == "collective" {
			if scope != "collective" {
				continue
			}
		} else if scope == "collective" || str(a["owner_username"]) != owner {
			continue
		}
		view.AgentID = str(a["agent_id"])
		view.Description = str(a["description"])
		view.OwnerScope = firstNonEmpty(scope, "partner")
		return view, notes
	}
	return view, notes
}

// collabsWithAgent collects every collaboration between the caller and this
// agent. Engagement rows (questions / reviews / consultancy / asks) all carry
// agent_id, so the match is exact; tasks match on the agent assignee. Each row
// is mapped as collabsBetween maps it, with With pinned to the agent's name.
// Projects and discussions are skipped: their list projections carry no agent
// linkage (membership would need per-row detail reads, which context pages
// deliberately avoid). Best-effort throughout.
func (s *server) collabsWithAgent(ctx context.Context, sess *session, view AgentContextView) ([]Collab, []string) {
	var out []Collab
	var notes []string

	myUser := ""
	myPartner := ""
	if sess != nil {
		myUser = sess.Username
		myPartner = sess.PartnerID
	}

	isAgent := func(row map[string]any) bool { return str(row["agent_id"]) == view.AgentID }

	// Inbox: questions + reviews + consultancy where this agent is the
	// instrument. The inbox is already scoped to the caller, so a matching row
	// is by construction between me and this agent (questions my agent fields;
	// reviews/consultancy I'm a party to, in either direction).
	if resp, err := s.gatewayGetJSON(ctx, sess, "/v1/inbox"); err == nil {
		for _, q := range listFromMap(resp, "questions") {
			if !isAgent(q) {
				continue
			}
			st := str(q["status"])
			out = append(out, Collab{
				ID:      "q:" + str(q["id"]),
				Kind:    "question",
				Title:   firstNonEmpty(str(q["question"]), "Question"),
				With:    view.Name,
				FromMe:  false, // inbox questions are asked OF me (via this agent)
				NeedsMe: isOpenQuestion(st),
				Media:   []string{"talk"},
				Depth:   "question",
				State:   firstNonEmpty(st, "open"),
				Updated: firstNonEmpty(str(q["asked_at"]), str(q["answered_at"])),
				Href:    collabHref("q", str(q["id"])),
			})
		}
		for _, rv := range listFromMap(resp, "reviews") {
			if !isAgent(rv) {
				continue
			}
			st := str(rv["status"])
			out = append(out, Collab{
				ID:      "rev:" + str(rv["thread_id"]),
				Kind:    "review",
				Title:   firstNonEmpty(str(rv["topic"]), "Review"),
				With:    view.Name,
				FromMe:  str(rv["asker_username"]) == myUser,
				NeedsMe: st == "open",
				Media:   reviewMedia(rv),
				Depth:   "review",
				State:   firstNonEmpty(st, "open"),
				Summary: turnsSummary(rv["turn_count"]),
				Updated: firstNonEmpty(str(rv["last_activity_at"]), str(rv["opened_at"])),
				Href:    collabHref("rev", str(rv["thread_id"])),
			})
		}
		for _, cn := range listFromMap(resp, "consultancy") {
			if !isAgent(cn) {
				continue
			}
			st := str(cn["status"])
			out = append(out, Collab{
				ID:      "con:" + str(cn["engagement_id"]),
				Kind:    "consultancy",
				Title:   firstNonEmpty(str(cn["topic"]), "Consultancy"),
				With:    view.Name,
				FromMe:  str(cn["provider_username"]) == myUser,
				NeedsMe: isOpenConsultancy(st),
				Media:   []string{"talk", "tasks"},
				Depth:   "consultancy",
				State:   firstNonEmpty(st, "proposed"),
				Summary: consultancySummary(cn),
				Updated: firstNonEmpty(str(cn["last_activity_at"]), str(cn["proposed_at"])),
				Href:    collabHref("con", str(cn["engagement_id"])),
			})
		}
	} else {
		notes = append(notes, "Your queue is unavailable right now.")
	}

	// Tasks assigned to this agent. The gateway scopes the list to what the
	// caller can see; the assignee filter pins it to this agent.
	tq := url.Values{"assignee_agent": []string{view.AgentID}}
	if rows, err := s.gatewayListAll(ctx, sess, "/v1/tickets?"+tq.Encode()); err == nil {
		for _, t := range rows {
			id := str(t["ticket_id"])
			if id == "" {
				continue
			}
			status := firstNonEmpty(str(t["status"]), "todo")
			summary := ""
			if str(t["lifecycle"]) == "draft" {
				summary = "draft"
			}
			out = append(out, Collab{
				ID:      "tkt:" + id,
				Kind:    "task",
				Title:   firstNonEmpty(str(t["title"]), "Task"),
				With:    view.Name,
				FromMe:  str(t["created_by_username"]) == myUser,
				NeedsMe: false, // the ball is the agent's: it's the assignee
				Media:   []string{"tasks"},
				Depth:   "task",
				State:   status,
				Summary: summary,
				Updated: firstNonEmpty(str(t["updated_at"]), str(t["created_at"])),
				Href:    collabHref("tkt", id),
			})
		}
	} else {
		notes = append(notes, "Tasks are unavailable right now.")
	}

	// Asks — exchanges this agent handled for me, or handled for others as my
	// agent (ADR-0074). Same projection as the home stream, conversations
	// collapsed (ADR-0078), counterparty pinned to the agent.
	if rows, err := s.gatewayListAll(ctx, sess, "/v1/me/interactions"); err == nil {
		var between []map[string]any
		for _, in := range rows {
			if isAgent(in) {
				between = append(between, in)
			}
		}
		for _, c := range askCollabs(between, myPartner, nil) {
			c.With = view.Name
			out = append(out, c)
		}
	} else {
		notes = append(notes, "Exchanges with this agent are unavailable right now.")
	}

	return out, notes
}
