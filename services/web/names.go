// Name resolution (ADR-0073 global rule: NO UUIDs in the UI). Every party,
// assignee and author shown on the collaboration screens must be a NAME, never a
// raw id — people/agents BY NAME, never "10000000 (agent)".
//
// A nameResolver is built ONCE per request off the reads that already carry the
// id→name mapping: /v1/members/names (partner_id → handle, spanning the
// caller's HISTORICAL counterparties — ADR-0099 §3: a lapsed associate still
// names cleanly in old turns) and the collective-wide /v1/agents listing
// (agent_id → name), plus the caller's own workspace agents (so my agents
// resolve even before they're published collective-wide). It is best-effort: a
// failed source just leaves that map sparser, and resolution falls back to a
// clean label, never a leaked UUID.
package main

import (
	"context"
	"net/url"
)

// nameResolver maps the two id kinds the collaboration screens encounter to a
// human name. Built per request by (*server).newResolver; passed by value-ish
// pointer through the read composers (streamForMe / contextFor / collabDetail).
type nameResolver struct {
	people map[string]string // partner_id → handle (username, else display_name)
	agents map[string]string // agent_id   → name
}

// allMembers reads the caller's full visibility-scoped member list.
// GET /v1/members is an ADR-0139 bare array (#709), paginated — a single-page
// read silently caps pickers and id→name maps at the default page size once
// the collective outgrows it. registryListAll follows Link: rel="next" to
// exhaustion (ADR-0139's internal-consumer rule). NEVER parse this endpoint
// with a raw CallResp + map unmarshal — the old {"members":[...]} envelope is
// gone and that combination yields zero members with no error (the Directory
// regression; #752's sibling).
func (s *server) allMembers(ctx context.Context, sess *session) ([]map[string]any, error) {
	return s.registryListAll(ctx, sess, "/v1/members")
}

// newResolver assembles the per-request id→name maps from the existing reads.
// Every fetch is best-effort: a dead source contributes nothing and resolution
// degrades to a clean fallback, never an error.
func (s *server) newResolver(ctx context.Context, sess *session) *nameResolver {
	r := &nameResolver{people: map[string]string{}, agents: map[string]string{}}

	// partner_id → handle, off the names-only historical read — NOT the
	// relationship-scoped /v1/members, which would blank lapsed counterparties
	// out of rendered history (ADR-0099 §3).
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/members/names"); err == nil {
		for _, m := range listFromMap(resp, "names") {
			if id := str(m["partner_id"]); id != "" {
				r.people[id] = firstNonEmpty(str(m["username"]), str(m["display_name"]))
			}
		}
	}

	// agent_id → name, off the collective-wide published agents (ADR-0139 bare array).
	if rows, err := s.registryListAll(ctx, sess, "/v1/agents"); err == nil {
		for _, a := range rows {
			if id := str(a["agent_id"]); id != "" {
				r.agents[id] = firstNonEmpty(str(a["name"]), r.agents[id])
			}
		}
	}

	// The caller's own agents ("agents") — covers private/unpublished agents that
	// the collective-wide listing omits, so my-assigned tasks still name them.
	if sess != nil && sess.Username != "" {
		if resp, err := s.registryGetJSON(ctx, sess, "/v1/workspaces/"+url.PathEscape(sess.Username)+"/agents"); err == nil {
			for _, a := range listFromMap(resp, "agents") {
				if id := str(a["agent_id"]); id != "" {
					if name := str(a["name"]); name != "" {
						r.agents[id] = name
					}
				}
			}
		}
	}

	return r
}

// person returns a partner's handle for a raw partner_id. Falls back to a
// preferred name (e.g. a *_username the source already carried) when the id
// isn't in the map; never returns a raw UUID.
func (r *nameResolver) person(id, preferred string) string {
	if r != nil {
		if h := r.people[id]; h != "" {
			return h
		}
	}
	if preferred != "" {
		return preferred
	}
	// Last resort: a generic label, never the UUID itself.
	if id != "" {
		return "a member"
	}
	return ""
}

// agent returns an agent's name (suffixed "(agent)") for a raw agent_id, using a
// preferred name when given (e.g. assignee_agent_name on the row). Never leaks a
// UUID — an unresolved id becomes the generic "an agent".
func (r *nameResolver) agent(id, preferred string) string {
	if preferred != "" {
		return preferred + " (agent)"
	}
	if r != nil {
		if n := r.agents[id]; n != "" {
			return n + " (agent)"
		}
	}
	if id != "" {
		return "an agent"
	}
	return ""
}

// handleMap exposes the partner_id→handle map for callers that already do their
// own per-row resolution against it (the context/stream composers built before
// the resolver existed). Read-only view of the same data.
func (r *nameResolver) handleMap() map[string]string {
	if r == nil {
		return map[string]string{}
	}
	return r.people
}
