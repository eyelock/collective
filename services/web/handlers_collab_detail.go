// Screen 3 — one collaboration, opened (ADR-0073). The handler for opening a
// single collaboration by its readable {kind}/{id} URL, showing the spine
// payload (conversation + tasks + docs) in one view with the two dials in the
// header.
//
//	GET /collab/{kind}/{id}   one collaboration, opened (requireAuth)
//
// The URL is readable — {kind} is a full word (task/review/consultancy/project/
// discussion/question) and {id} is the raw uuid/slug. Internally the read side
// still keys off a short source prefix, so collabIDFromPath maps {kind} back to
// that prefix (via collab.go's kindToPrefix) and reassembles "<prefix>:<id>" for
// the existing dispatch. Additive: this is the destination every Collab row's
// readable Href ("/collab/<kind>/<id>") points at. It never 500s — an unknown
// kind renders a graceful header + note at HTTP 200, and any dead source
// degrades to a Note.
package main

import "net/http"

// CollabDetailPage backs templates/collab.html.
type CollabDetailPage struct {
	basePage
	Detail CollabDetail
	Notes  []string
	// People + Agents back the "Add task" assignee picker (ADR-0073) — loaded only
	// for kinds that can spawn a linked task (Detail.CanAddTask). Same name-select
	// pattern as Start something: option values are "partner:<id>" / "agent:<id>",
	// labels are NAMES (no UUID shown).
	People []NameOption
	Agents []NameOption
	// FlashErr is why the last action was refused (toast).
	FlashErr string
}

// collabIDFromPath maps a readable {kind}/{id} URL back to the internal
// source-prefixed id ("<prefix>:<rawid>") the read/write dispatch switches on.
// An unknown kind yields "" so the caller can render the graceful not-recognised
// path rather than synthesising a bogus prefix.
func collabIDFromPath(kind, rawID string) string {
	prefix := kindToPrefix[kind]
	if prefix == "" {
		return ""
	}
	return prefix + ":" + rawID
}

// handleCollabDetail renders Screen 3 for the collaboration named by the
// readable {kind}/{id} URL. The page model comes from collabDetail (best-effort,
// never errors). Always 200.
func (s *server) handleCollabDetail(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	kind := r.PathValue("kind")
	id := collabIDFromPath(kind, r.PathValue("id"))
	if id == "" {
		// Unknown kind word — render the graceful "not recognised" header.
		s.render(w, "collab.html", CollabDetailPage{
			basePage: basePage{Title: "Collaboration", Me: sess, Section: "home"},
			Detail:   CollabDetail{Kind: kind, Title: "Unknown collaboration"},
			Notes:    []string{"That collaboration kind isn't one we recognise."},
		})
		return
	}

	detail, notes := s.collabDetail(r.Context(), sess, id)
	s.markSubjectSeen(r.Context(), sess, r.PathValue("id"))

	title := detail.Title
	if title == "" {
		title = "Collaboration"
	}
	page := CollabDetailPage{
		basePage: basePage{Title: title, Me: sess, Section: "home"},
		Detail:   detail,
		Notes:    notes,
		FlashErr: s.pageMessage(w, r, "err"),
	}
	// Assignee name-picker for the "Add task" form — only for kinds that spawn
	// linked tasks (review/consultancy/discussion). People + my agents, like Start.
	if detail.CanAddTask() {
		page.People = s.peopleOptions(r.Context(), sess)
		page.Agents = s.myAgentOptions(r.Context(), sess)
	}
	s.render(w, "collab.html", page)
}
