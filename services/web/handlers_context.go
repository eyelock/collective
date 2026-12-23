// Screen 2 — a Context, opened (ADR-0073). The handler for opening a *person*:
// their public side plus every collaboration between you two, laid out over one
// stream with a within-context medium filter.
//
//	GET /people/{handle}   one person's context (requireAuth)
//
// Reached from the Directory (ADR-0096), Network, or the dashboard quick-links;
// the page is provenance-aware via the ?from= token (ADR-0098). It never 500s —
// an unknown (or unviewable — deliberately indistinguishable) handle renders the
// graceful "unknown person" page with an honest HTTP 404, and any dead source
// degrades to a Note. Renamed from /c/{handle} in pass A.
package main

import (
	"context"
	"net/http"
	"net/url"
)

// contextProvenance is what the validated ?from= token drives on an opened
// context: the sidebar section and the back affordance (ADR-0098). Label and
// href come from the allow-list map below, never from the request — the query
// value itself can't reach an href, so the token is injection-safe by
// construction.
type contextProvenance struct {
	Token     string // the validated token, echoed into within-page links
	Section   string
	BackLabel string
	BackHref  string
}

// contextOwners is the closed allow-list for ?from=.
var contextOwners = map[string]contextProvenance{
	"directory": {Token: "directory", Section: "directory", BackLabel: "Directory", BackHref: "/directory"},
	"network":   {Token: "network", Section: "network", BackLabel: "Network", BackHref: "/network"},
	"home":      {Token: "home", Section: "home", BackLabel: "Dashboard", BackHref: "/"},
	// The admin console's User-agents oversight rows open an agent's context
	// READ-ONLY: admins see, never manage — a partner agent's management stays
	// behind its owner's workspace gates (ADR-0015/0095).
	"admin": {Token: "admin", Section: "admin", BackLabel: "Collective admin", BackHref: "/admin#agents-collective"},
	// The Nominations queue (ADR-0109): an admin opens a nominated agent to try it
	// before approving the promotion, then returns to the queue.
	"nominations": {Token: "nominations", Section: "nominations", BackLabel: "Nominations", BackHref: "/nominations"},
}

// contextOwnerFrom resolves ?from= against the allow-list. Anything absent or
// unrecognised degrades to the Directory — the canonical surface listing every
// openable context is the honest "up" when provenance is unknown (ADR-0098).
func contextOwnerFrom(r *http.Request) contextProvenance {
	if p, ok := contextOwners[r.URL.Query().Get("from")]; ok {
		return p
	}
	return contextOwners["directory"]
}

// ContextPage backs templates/context.html.
type ContextPage struct {
	basePage
	View  ContextView
	Notes []string
	// Rel is the viewer's associate relationship with this person, when one
	// exists — the durable edge (ADR-0077) managed from this page ("navigate
	// by who it's about"). Nil = no panel.
	Rel    map[string]any
	Medium string            // within-context medium filter: "" | "talk" | "tasks" | "store"
	From   contextProvenance // where the user came from (ADR-0098) — drives Section + back link
}

// handleContextPage renders Screen 2 for the person named by {handle}. The page
// model comes from contextFor (best-effort). The within-context medium filter is
// applied here over the assembled collabs, mirroring the home stream's chips.
func (s *server) handleContextPage(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	handle := r.PathValue("handle")

	view, notes := s.contextFor(r.Context(), sess, handle)
	s.markStoreMedium(r.Context(), sess, view.Collabs)

	// Viewing yourself in a person-context shows the nonsensical "between you & you"
	// pairing. Redirect any self-reference to /me — caught here regardless of which
	// link sent the user (home footer, a stale bookmark, a discussion you started).
	// Match on handle (the username) or the resolved partner id, since either can
	// identify the session user.
	if sess != nil && (handle == sess.Username || (view.PartnerID != "" && view.PartnerID == sess.PartnerID)) {
		http.Redirect(w, r, "/me", http.StatusFound)
		return
	}

	rel := s.associateEdgeWith(r.Context(), sess, handle)

	medium := r.URL.Query().Get("medium")
	if medium != "" {
		filtered := make([]Collab, 0, len(view.Collabs))
		for _, c := range view.Collabs {
			if c.HasMedium(medium) {
				filtered = append(filtered, c)
			}
		}
		view.Collabs = filtered
	}

	title := handle
	if view.DisplayName != "" {
		title = view.DisplayName
	}
	// Unknown handle (or a profile the viewer may not see — deliberately
	// indistinguishable, NFR10) is a real 404: the graceful page is the body,
	// the status tells the truth.
	status := http.StatusOK
	if !view.Found() {
		status = http.StatusNotFound
	}
	from := contextOwnerFrom(r)
	s.renderStatus(w, "context.html", status, ContextPage{
		basePage: basePage{Title: title, Me: sess, Section: from.Section},
		View:     view,
		Notes:    notes,
		Rel:      rel,
		Medium:   medium,
		From:     from,
	})
}

// associateEdgeWith returns the viewer's associate edge to handle, when one
// exists — the row the registry's network read returns (edge_id, annotation,
// created_at, projects, shared_agents). Best-effort: any failure or no match
// means no relationship panel, never a broken page.
func (s *server) associateEdgeWith(ctx context.Context, sess *session, handle string) map[string]any {
	if sess == nil || handle == "" {
		return nil
	}
	resp, err := s.registryGetJSON(ctx, sess, "/v1/workspaces/"+url.PathEscape(sess.Username)+"/network")
	if err != nil {
		return nil
	}
	for _, row := range listFromMap(resp, "associates") {
		if str(row["member_username"]) == handle {
			return row
		}
	}
	return nil
}
