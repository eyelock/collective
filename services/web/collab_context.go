// Screen 2 — a Context, opened (ADR-0073): a *person* you step into. Opening a
// person shows their public side (published agents) plus every collaboration
// between you two, each summarising its payload. This is the "engagement with
// Priya" object that does not exist today — assembled read-only from the same
// existing projections streamForMe reads, then filtered to the one counterparty.
//
// The read map has no server-side counterparty filter, so the filtering is done
// here in web: fetch the same sources as the home stream, keep only the rows
// where the *other* party is this handle. Every source is best-effort — a failing
// one appends a Note and contributes nothing, never erroring the page (mirroring
// streamForMe and the dashboard sections).
package main

import (
	"context"
	"net/url"
	"sort"
)

// ContextView backs Screen 2 — one person, opened. PublicAgents is their public
// side; Collabs is every collaboration between the caller and this person.
type ContextView struct {
	Handle       string
	PartnerID    string
	DisplayName  string
	Bio          string
	PublicAgents []map[string]any // their published agents (registry /v1/agents)
	Collabs      []Collab         // collaborations between me and this person
}

// Found reports whether the handle resolved to a real member. The handler uses
// it to choose between the populated page and the graceful "unknown person"
// state (still HTTP 200). Exported so the template can branch on it.
func (v ContextView) Found() bool { return v.PartnerID != "" }

// contextFor assembles Screen 2 for one person (handle). It resolves the handle
// to a partner, gathers their public agents, then composes every collaboration
// between the caller and this person from the existing reads — keeping only the
// rows whose counterparty is this handle. It never returns an error; a dead
// source contributes no rows and adds a best-effort note.
func (s *server) contextFor(ctx context.Context, sess *session, handle string) (ContextView, []string) {
	view := ContextView{Handle: handle}
	var notes []string

	myUser := ""
	if sess != nil {
		myUser = sess.Username
	}

	// 1) Resolve handle → partner via the visible-members list. We also keep the
	// full partner_id→handle map for resolving counterparties on rows that only
	// carry a partner id (tickets, projects) — every party shown is a NAME, never
	// a raw UUID (ADR-0073).
	handles := map[string]string{}
	if members, err := s.allMembers(ctx, sess); err == nil {
		for _, m := range members {
			id := str(m["partner_id"])
			uname := str(m["username"])
			if id != "" {
				handles[id] = firstNonEmpty(uname, str(m["display_name"]))
			}
			if uname == handle {
				view.PartnerID = id
				view.DisplayName = firstNonEmpty(str(m["display_name"]), uname)
				// /v1/members carries display_name but not the contractor bio; the
				// bio is best-effort below from the per-partner profile read.
			}
		}
	} else {
		notes = append(notes, "Member directory is unavailable right now.")
	}

	// Bio — best-effort from the per-partner contractor profile (FR8). A missing
	// profile or a failed read simply leaves Bio empty.
	if view.PartnerID != "" {
		if p, err := s.registryGetJSON(ctx, sess, "/v1/partners/"+url.PathEscape(handle)+"/profile"); err == nil {
			view.Bio = str(p["bio"])
		}
	}

	// 2) Public activity — their published agents. The collective-wide /v1/agents
	// listing already excludes withdrawn agents, so it is the published/visible
	// set; filter to this owner. (Simplification: the registry list exposes no
	// per-agent public/is_published flag — every listed agent is visible — so we
	// honour such a flag only if present, else include the owner's listed agents.)
	if rows, err := s.registryListAll(ctx, sess, "/v1/agents"); err == nil {
		for _, a := range rows {
			if str(a["owner_username"]) != handle {
				continue
			}
			if !agentIsPublic(a) {
				continue
			}
			view.PublicAgents = append(view.PublicAgents, a)
		}
	} else {
		notes = append(notes, "Their public agents are unavailable right now.")
	}

	// 3) Collaborations between us. Same sources as streamForMe, kept only where
	// the counterparty is this handle.
	view.Collabs, notes = s.collabsBetween(ctx, sess, handle, view.PartnerID, myUser, handles, notes)

	// Most-recently-updated first (RFC3339 sorts lexically; empties sink).
	sort.SliceStable(view.Collabs, func(i, j int) bool {
		return view.Collabs[i].Updated > view.Collabs[j].Updated
	})

	return view, notes
}

// collabsBetween fetches the home-stream sources and keeps only the rows whose
// counterparty is `handle`/`partnerID`. Each row is mapped exactly as
// streamForMe maps it (same id prefix, depth label, media, state, summary), with
// With pinned to the handle. Best-effort throughout.
func (s *server) collabsBetween(ctx context.Context, sess *session, handle, partnerID, myUser string, handles map[string]string, notes []string) ([]Collab, []string) {
	var out []Collab

	// is reports whether a (username, partner_id) pair refers to this counterparty.
	// Username match is primary (we always have the handle); partner_id is a
	// backstop for rows whose username field is empty.
	is := func(username, pid string) bool {
		if username != "" && username == handle {
			return true
		}
		if pid != "" && partnerID != "" && pid == partnerID {
			return true
		}
		return false
	}

	// 3a) Inbox: questions + reviews + consultancy. Keep only those involving the
	// counterparty (asker / target / provider / client).
	if resp, err := s.gatewayGetJSON(ctx, sess, "/v1/inbox"); err == nil {
		for _, q := range listFromMap(resp, "questions") {
			if !is(str(q["asker_username"]), str(q["asker_partner"])) {
				continue
			}
			st := str(q["status"])
			out = append(out, Collab{
				ID:      "q:" + str(q["id"]),
				Kind:    "question",
				Title:   firstNonEmpty(str(q["question"]), "Question"),
				With:    handle,
				FromMe:  false, // inbox questions are asked OF me
				NeedsMe: isOpenQuestion(st),
				Media:   []string{"talk"},
				Depth:   "question",
				State:   firstNonEmpty(st, "open"),
				Updated: firstNonEmpty(str(q["asked_at"]), str(q["answered_at"])),
				Href:    collabHref("q", str(q["id"])),
			})
		}
		for _, rv := range listFromMap(resp, "reviews") {
			// A review row carries both sides (asker + target); keep it if either
			// side is the counterparty.
			if !is(str(rv["asker_username"]), str(rv["asker_partner"])) &&
				!is(str(rv["target_username"]), str(rv["target_partner"])) {
				continue
			}
			st := str(rv["status"])
			out = append(out, Collab{
				ID:      "rev:" + str(rv["thread_id"]),
				Kind:    "review",
				Title:   firstNonEmpty(str(rv["topic"]), "Review"),
				With:    handle,
				FromMe:  false,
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
			isProvider := is(str(cn["provider_username"]), str(cn["provider_partner"]))
			isClient := is(str(cn["client_username"]), str(cn["client_partner"]))
			if !isProvider && !isClient {
				continue
			}
			st := str(cn["status"])
			// FromMe when I'm the provider (mirrors streamForMe).
			fromMe := str(cn["provider_username"]) == myUser
			out = append(out, Collab{
				ID:      "con:" + str(cn["engagement_id"]),
				Kind:    "consultancy",
				Title:   firstNonEmpty(str(cn["topic"]), "Consultancy"),
				With:    handle,
				FromMe:  fromMe,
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

	// 3b) Tickets where the counterparty is the creator OR the assignee. The read
	// map has no counterparty filter on tickets, so fetch a broad set (tickets
	// they created, plus tickets assigned to them) and keep the matches. Two
	// best-effort calls, deduped by ticket_id.
	tickets, tNote := s.ticketsWith(ctx, sess, handle, partnerID, myUser, handles)
	out = append(out, tickets...)
	if tNote != "" {
		notes = append(notes, tNote)
	}

	// 3c) Discussions where they authored a message. The list projection exposes
	// only the starter, so this is best-effort: keep discussions they started.
	// (Simplification: per-message authorship would need each discussion's detail
	// read; the home stream and this view deliberately avoid that fan-out.)
	if rows, err := s.gatewayListAll(ctx, sess, "/v1/me/discussions"); err == nil {
		for _, d := range rows {
			if !is(str(d["started_by_username"]), str(d["started_by"])) {
				continue
			}
			out = append(out, Collab{
				ID:      "disc:" + str(d["discussion_id"]),
				Kind:    "discussion",
				Title:   firstNonEmpty(str(d["topic"]), "Discussion"),
				With:    handle,
				FromMe:  str(d["started_by_username"]) == myUser,
				NeedsMe: false,
				Media:   []string{"talk"},
				Depth:   "discussion",
				State:   firstNonEmpty(str(d["status"]), "active"),
				Summary: messagesSummary(d["message_count"]),
				Updated: firstNonEmpty(str(d["last_activity_at"]), str(d["opened_at"])),
				Href:    collabHref("disc", str(d["discussion_id"])),
			})
		}
	} else {
		notes = append(notes, "Your discussions are unavailable right now.")
	}

	// 3d) Asks — agent-handled exchanges between us (ADR-0074): their asks my
	// agents answered, and my asks to their agents. Same projection as the home
	// stream (askCollab), with the counterparty pinned to the handle and the
	// agent named in the summary so it reads "via <agent>" / "answered by <agent>".
	if rows, err := s.gatewayListAll(ctx, sess, "/v1/me/interactions"); err == nil {
		myPartner := ""
		if sess != nil {
			myPartner = sess.PartnerID
		}
		// Keep only the asks between me and this person, then collapse each
		// conversation to one row (ADR-0078) — the same lens the home stream uses.
		var between []map[string]any
		for _, in := range rows {
			theyAsked := is(str(in["asker_username"]), str(in["asker_partner"]))
			theirAgent := is(str(in["owner_username"]), str(in["owner_partner"]))
			if !theyAsked && !theirAgent {
				continue
			}
			between = append(between, in)
		}
		for _, c := range askCollabs(between, myPartner, nil) {
			c.With = handle
			// A grouped conversation keeps its turn-count summary; a lone ask reads
			// "via <agent>" / "answered by <agent>" as before. A conversation row is
			// keyed "conv:"; a single ask is keyed "ask:<outbox_id>", whose row is
			// findable by id.
			if row := askRowByID(between, c.ID); row != nil {
				if agent := str(row["agent_name"]); agent != "" {
					if is(str(row["owner_username"]), str(row["owner_partner"])) {
						c.Summary = "via " + agent
					} else {
						c.Summary = "answered by " + agent
					}
				}
			}
			out = append(out, c)
		}
	} else {
		notes = append(notes, "Agent exchanges between you are unavailable right now.")
	}

	// 3e) Projects where they are the owner. (Simplification: membership match
	// would need the per-project detail read for partner_member rows; for the
	// prototype, owner match is enough — noted here, not surfaced as an error.)
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/projects"); err == nil {
		for _, p := range listFromMap(resp, "projects") {
			owner := str(p["created_by_partner"])
			if !is(handles[owner], owner) {
				continue
			}
			slug := str(p["slug"])
			out = append(out, Collab{
				ID:          "proj:" + slug,
				Kind:        "project",
				Title:       firstNonEmpty(str(p["display_name"]), slug),
				With:        handle,
				FromMe:      false, // owned by them, by construction of this branch
				NeedsMe:     false,
				Media:       []string{"tasks", "talk"},
				Depth:       "project",
				State:       firstNonEmpty(str(p["status"]), "active"),
				Updated:     str(p["created_at"]),
				Href:        collabHref("proj", slug),
				storeCtxIDs: []string{str(p["project_id"])},
			})
		}
	} else {
		notes = append(notes, "Projects are unavailable right now.")
	}

	// 3f) Bookings with this person, any status (ADR-0162) — found missing during
	// the S6 walkthrough: a booking never showed up on the person you booked with,
	// only in the dashboard's hold-only inbox. No server-side "between me and X"
	// filter exists, so fetch everything involving me (the gateway's default with
	// no explicit filter) and keep the rows where the other side is this handle.
	if sess != nil {
		if rows, err := s.gatewayListAll(ctx, sess, "/v1/bookings"); err == nil {
			for _, b := range rows {
				if !is(handles[str(b["booker_partner_id"])], str(b["booker_partner_id"])) &&
					!is(handles[str(b["bookee_partner_id"])], str(b["bookee_partner_id"])) {
					continue
				}
				out = append(out, bookingCollab(b, sess.PartnerID, handles))
			}
		} else {
			notes = append(notes, "Bookings with them are unavailable right now.")
		}
	}

	return out, notes
}

// ticketsWith collects tickets between the caller and this counterparty: tickets
// they created OR tickets assigned to them. The gateway ticket list filters by
// assignee/creator query params; we fetch what we can target and keep the rows
// where the counterparty is either side. Deduped by ticket_id; best-effort.
func (s *server) ticketsWith(ctx context.Context, sess *session, handle, partnerID, myUser string, handles map[string]string) ([]Collab, string) {
	seen := map[string]bool{}
	var out []Collab
	attempted := 0
	failed := 0

	is := func(username, pid string) bool {
		if username != "" && username == handle {
			return true
		}
		if pid != "" && partnerID != "" && pid == partnerID {
			return true
		}
		return false
	}

	keep := func(rows []map[string]any) {
		for _, t := range rows {
			id := str(t["ticket_id"])
			if id == "" || seen[id] {
				continue
			}
			creatorIsThem := is(str(t["created_by_username"]), str(t["created_by"]))
			assigneeIsThem := is(handles[str(t["assignee_partner"])], str(t["assignee_partner"]))
			if !creatorIsThem && !assigneeIsThem {
				continue
			}
			seen[id] = true

			status := firstNonEmpty(str(t["status"]), "todo")
			summary := ""
			if str(t["lifecycle"]) == "draft" {
				summary = "draft"
			}
			fromMe := str(t["created_by_username"]) == myUser // creator==me ⇒ I started it

			out = append(out, Collab{
				ID:      "tkt:" + id,
				Kind:    "task",
				Title:   firstNonEmpty(str(t["title"]), "Task"),
				With:    handle,
				FromMe:  fromMe,
				NeedsMe: !assigneeIsThem && status != "done", // ball is mine when it's assigned to me, not them
				Media:   []string{"tasks"},
				Depth:   "task",
				State:   status,
				Summary: summary,
				Updated: firstNonEmpty(str(t["updated_at"]), str(t["created_at"])),
				Href:    collabHref("tkt", id),
			})
		}
	}

	// Tickets the counterparty assigned-to / created. We can target by assignee
	// partner directly; the creator side is caught by filtering a broad fetch.
	if partnerID != "" {
		attempted++
		q := url.Values{"assignee_partner": []string{partnerID}}
		if rows, err := s.gatewayListAll(ctx, sess, "/v1/tickets?"+q.Encode()); err == nil {
			keep(rows)
		} else {
			failed++
		}
	}

	// Tickets assigned to me — the counterparty may be the *creator* of these.
	if sess != nil && sess.PartnerID != "" {
		attempted++
		q := url.Values{"assignee_partner": []string{sess.PartnerID}}
		if rows, err := s.gatewayListAll(ctx, sess, "/v1/tickets?"+q.Encode()); err == nil {
			keep(rows)
		} else {
			failed++
		}
	}

	note := ""
	if attempted > 0 && failed == attempted {
		note = "Your tasks are unavailable right now."
	}
	return out, note
}

// agentIsPublic honours an explicit public/is_published flag on an agent row if
// present; otherwise the agent is treated as public (the collective-wide
// /v1/agents listing already excludes withdrawn agents — it is the visible set).
func agentIsPublic(a map[string]any) bool {
	if b, ok := a["is_published"].(bool); ok {
		return b
	}
	if b, ok := a["public"].(bool); ok {
		return b
	}
	return true
}
