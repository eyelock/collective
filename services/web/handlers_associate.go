// The Associate's face (ADR-0077 §5). A member-session user (an invited
// Associate, not a full Partner) logs in and lands here. Read-only and minimal
// by design — exactly three things: the projects they're on, the agents
// currently shared with them, and who brought them on board. web stays a thin
// proxy: every value is a registry read with the member's forwarded token.
package main

import (
	"net/http"
	"net/url"
)

type AssociateHomePage struct {
	basePage
	// Projects the member is on (GET /v1/projects is already member-scoped).
	Projects []map[string]any
	// SharedAgents are the agents currently shared with this member, aggregated
	// across their projects' shares (agent NAME + the project it rides on).
	SharedAgents []map[string]any
	// Introducer is who brought them on board (GET /v1/me/introducer); nil when
	// the caller has no inbound edge (e.g. a full Partner who reached this page).
	Introducer map[string]any
	Notice     string
}

// GET /associate — the member-session landing view.
func (s *server) handleAssociateHome(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	page := AssociateHomePage{
		basePage: basePage{Title: "Welcome", Me: sess, Section: "associate"},
		Notice:   s.pageMessage(w, r, "notice"),
	}
	// The projects they're on — /v1/projects only returns projects the caller
	// holds a project-scoped role on, so this is exactly "their" projects.
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/projects"); err == nil {
		page.Projects = listFromMap(resp, "projects")
	}
	// The agents currently shared with them — walk each of their projects' shares
	// and keep the rows whose subject is this member (by username), folding in the
	// project so they see where each share rides. Deduped by agent+project.
	me := sess.Username
	seen := map[string]bool{}
	for _, p := range page.Projects {
		slug := str(p["slug"])
		if slug == "" {
			continue
		}
		sresp, err := s.registryGetJSON(r.Context(), sess, "/v1/projects/"+url.PathEscape(slug)+"/shares")
		if err != nil {
			continue
		}
		for _, sh := range listFromMap(sresp, "shares") {
			if str(sh["member_username"]) != me {
				continue
			}
			key := slug + "|" + str(sh["agent_id"])
			if seen[key] {
				continue
			}
			seen[key] = true
			sh["project_name"] = firstNonEmpty(str(p["display_name"]), slug)
			page.SharedAgents = append(page.SharedAgents, sh)
		}
	}
	// Who introduced them (the inbound edge). 404 is expected for a full Partner;
	// best-effort — a miss just omits the line.
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/me/introducer"); err == nil {
		page.Introducer = resp
	}
	s.render(w, "associate_home.html", page)
}
