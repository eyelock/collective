// Collaboration view-model (ADR-0073) — the READ side of the "one primitive"
// composition. There is one underlying primitive, a *collaboration*; questions,
// reviews, consultancy, tasks, discussions and projects are PRESETS of it. The
// web tier owns no new state for this: a Collab row is assembled, read-only,
// from the existing gateway/registry projections. No backend, schema or
// migration changes — this file only re-composes reads that already exist.
//
// streamForMe is the home stream: everything directed at the caller, flattened
// into one filterable pile (the dashboard's "Waiting for you" + "My tasks" +
// "Forums" cards dissolved into rows). Each source read is best-effort: a
// failing source appends a Note and contributes nothing, never erroring the page.
package main

import (
	"context"
	"net/url"
	"sort"
	"strings"
)

// Collab is one row in the unified stream — a single collaboration, projected
// from whichever existing source it lives in today. The UI never says
// "collaboration": Depth carries the contextual label the user actually sees
// (question / review / task / project …), per ADR-0073 §5.
type Collab struct {
	ID      string   // source-prefixed: "q:<id>" | "rev:<id>" | "con:<id>" | "tkt:<id>" | "disc:<id>" | "proj:<slug>"
	Kind    string   // "question"|"review"|"consultancy"|"task"|"discussion"|"project"|"ask"
	Title   string   // human title/topic
	With    string   // the counterparty's handle, "" for self/standalone, or "N members" for projects
	Asker   string   // table display: who actually asked/initiated, "you" when it's the caller — same as With except on "ask"/conversation rows, where With may carry the agent instead (see askCollab)
	Agents  []string // table display: the agent(s) that handled this row, each linkable to /people/<name>; empty when human-answered or not agent-mediated
	FromMe  bool     // I/my agent originated it
	NeedsMe bool     // the ball is in my court (drives the "needs you" filter)
	Replied bool     // I posted last on someone else's review: now their move
	Media   []string // subset of {"talk","tasks","store"}
	Depth   string   // the preset label shown to the user
	State   string   // human status: "open","resolved","todo","in_progress","done","draft","active"…
	Summary string   // e.g. "2 tasks, 1 draft" / "3 turns" / ""
	Updated string   // ISO timestamp for sorting (raw string is fine — RFC3339 sorts lexically)
	Href    string   // readable "/collab/{kind}/{rawid}" (see collabHref)

	// storeCtxIDs are the binding context ids this row maps to (ADR-0079): an ask's
	// outbox_id, a conversation's turn ids, or a project's project_id. The home
	// handler marks the row with the "store" medium when any matches the viewer's
	// store-touched contexts — set at assembly so the chip needs no per-row fetch.
	storeCtxIDs []string
}

// ---- readable collab URLs (one central mapping) ----------------------------
//
// The READABLE URL is "/collab/{kind}/{id}" with full kind words — task, review,
// consultancy, project, discussion, question — so no cryptic abbreviation ever
// shows in a link or the address bar. Internally a collaboration is still keyed
// by a short source prefix (q/rev/con/tkt/disc/proj) because that's what the
// read/write dispatch (collab_detail.go, handlers_collab_*.go) switches on.
//
// The two maps below are the SINGLE place that knows both vocabularies; every
// link and every route conversion goes through kindToPrefix / prefixToKind so
// the mapping never drifts or scatters.

// prefixToKind maps an internal source prefix → the readable kind word used in
// the URL and shown to the user.
var prefixToKind = map[string]string{
	"q":    "question",
	"rev":  "review",
	"con":  "consultancy",
	"tkt":  "task",
	"disc": "discussion",
	"proj": "project",
	"ask":  "ask", // ADR-0074: an agent-handled ask (front-door assistant exchange)
}

// kindToPrefix is the inverse of prefixToKind: a readable kind word from the URL
// → the internal source prefix the dispatch switches on.
var kindToPrefix = map[string]string{
	"question":    "q",
	"review":      "rev",
	"consultancy": "con",
	"task":        "tkt",
	"discussion":  "disc",
	"project":     "proj",
	"ask":         "ask", // ADR-0074: prefix == kind (no abbreviation for asks)
}

// collabHref builds the readable link for a collaboration from its internal
// source prefix and raw id/slug: "/collab/{kind}/{rawid}". An unknown prefix
// falls back to the prefix itself so a link is still produced (never a panic).
func collabHref(prefix, rawID string) string {
	kind := prefixToKind[prefix]
	if kind == "" {
		kind = prefix
	}
	return "/collab/" + kind + "/" + url.PathEscape(rawID)
}

// HasMedium reports whether the row carries the given medium (talk/tasks/store).
// Exported so the template can call it (html/template cannot reach unexported
// methods).
func (c Collab) HasMedium(m string) bool {
	for _, x := range c.Media {
		if x == m {
			return true
		}
	}
	return false
}

// streamForMe assembles the home stream — every collaboration directed at the
// caller — from the existing reads, plus a best-effort note per failed source.
// It never returns an error: a dead source just contributes no rows and a note.
//
// Heuristics / simplifications (read-only composition, no new backend signal):
//   - NeedsMe: questions asked of me are "open"/"unanswered"; reviews are open
//     and the other side posted last; consultancy
//     is anything not yet resolved; tasks are mine-and-not-done. Discussions and
//     projects have no per-caller "ball in your court" signal in their list
//     projections, so NeedsMe=false for them.
//   - With (counterparty): resolved to a handle from the source's *_username
//     fields where present, else from the partner_id→handle map built off
//     /v1/members. Discussions expose only started_by on the list projection, so
//     With is best-effort (the starter, when it isn't me).
//   - Projects: the list projection carries no member count, so With shows the
//     owner's handle rather than "N members" (the count would need the per-
//     project detail read, which the home stream deliberately avoids).
func (s *server) streamForMe(ctx context.Context, sess *session) ([]Collab, []string) {
	var out []Collab
	var notes []string

	myPartner := ""
	myUser := ""
	if sess != nil {
		myPartner = sess.PartnerID
		myUser = sess.Username
	}

	// One id→name resolver per request: partner_id → handle and agent_id → name,
	// so every counterparty/assignee is a NAME, never a raw UUID (ADR-0073). The
	// handle map backs counterparty resolution on rows that carry only a partner
	// id (tickets, projects).
	res := s.newResolver(ctx, sess)
	handles := res.handleMap()

	// 1) Inbox: questions + reviews + consultancy, all directed at me.
	if resp, err := s.gatewayGetJSON(ctx, sess, "/v1/inbox"); err == nil {
		for _, q := range listFromMap(resp, "questions") {
			out = append(out, questionCollab(q, myPartner))
		}
		for _, rv := range listFromMap(resp, "reviews") {
			out = append(out, reviewCollab(rv, myPartner))
		}
		for _, cn := range listFromMap(resp, "consultancy") {
			st, _ := cn["status"].(string)
			// The counterparty is whichever side I'm NOT. provider→client is the
			// direction; pick the other handle relative to me.
			with := str(cn["client_username"])
			fromMe := str(cn["provider_username"]) == myUser
			if !fromMe {
				with = str(cn["provider_username"])
			}
			out = append(out, Collab{
				ID:      "con:" + str(cn["engagement_id"]),
				Kind:    "consultancy",
				Title:   firstNonEmpty(str(cn["topic"]), "Consultancy"),
				With:    with,
				Asker:   str(cn["client_username"]),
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

	// 1b) The open questions and reviews I started. The default inbox holds only
	// what is asked of me.
	if resp, err := s.gatewayGetJSON(ctx, sess, "/v1/inbox?include=all"); err == nil {
		out = append(out, askedByMe(resp, myPartner, out)...)
	} else {
		notes = append(notes, "What you have asked is unavailable right now.")
	}

	// 2) Tasks — assigned to me OR any of my agents (ADR-0072). Two gateway calls,
	// merged + deduped by ticket_id, mirroring fetchMyTasks in handlers_dashboard.
	tasks, taskNote := s.fetchMyTasksCtx(ctx, sess, handles, myPartner)
	out = append(out, tasks...)
	if taskNote != "" {
		notes = append(notes, taskNote)
	}

	// 3) Discussions I'm in (best-effort; no per-caller "ball" signal).
	if rows, err := s.gatewayListAll(ctx, sess, "/v1/me/discussions"); err == nil {
		for _, d := range rows {
			// The list projection only exposes the starter; show them as the
			// counterparty unless it's me (then it's a self/started thread).
			with := str(d["started_by_username"])
			fromMe := with == myUser
			asker := firstNonEmpty(with, "you")
			if fromMe {
				with = ""
				asker = "you"
			}
			out = append(out, Collab{
				ID:      "disc:" + str(d["discussion_id"]),
				Kind:    "discussion",
				Title:   firstNonEmpty(str(d["topic"]), "Discussion"),
				With:    with,
				Asker:   asker,
				FromMe:  fromMe,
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

	// 4) Projects (registry) — the N-party deliverable bundle.
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/projects"); err == nil {
		for _, p := range listFromMap(resp, "projects") {
			slug := str(p["slug"])
			// No member count on the list projection; show the owner's handle
			// (resolved from created_by_partner) as the contextual counterparty.
			with := handles[str(p["created_by_partner"])]
			out = append(out, Collab{
				ID:          "proj:" + slug,
				Kind:        "project",
				Title:       firstNonEmpty(str(p["display_name"]), slug),
				With:        with,
				Asker:       with,
				FromMe:      str(p["created_by_partner"]) == myPartner,
				NeedsMe:     false,
				Media:       []string{"tasks", "talk"},
				Depth:       "project",
				State:       firstNonEmpty(str(p["status"]), "active"),
				Updated:     str(p["created_at"]),
				Href:        collabHref("proj", slug),
				storeCtxIDs: []string{str(p["project_id"])}, // project bindings key on project_id
			})
		}
	} else {
		notes = append(notes, "Projects are unavailable right now.")
	}

	// 5) Asks — front-door agent-handled exchanges (ADR-0074, the identity
	// moment). Both perspectives: an ask my agent answered (I'm the owner) and an
	// ask I made (I'm the asker). The gateway scopes the read to me; the web tier
	// only projects each row into a Collab and names the counterparty.
	if rows, err := s.gatewayListAll(ctx, sess, "/v1/me/interactions"); err == nil {
		// ADR-0078: collapse the turns of one conversation into a single row;
		// unstamped asks pass through one-per-row exactly as before.
		out = append(out, askCollabs(rows, myPartner, res)...)
	} else {
		notes = append(notes, "Your agent's answers are unavailable right now.")
	}

	// 6) Booking holds (ADR-0162) — the schedule spine's inbox item. Only holds
	// (awaiting a decision) surface in the stream; confirmed/declined/cancelled
	// bookings are visible from the booking's own detail page, not the stream.
	if rows, err := s.gatewayListAll(ctx, sess, "/v1/bookings?status=hold"); err == nil {
		for _, b := range rows {
			out = append(out, bookingCollab(b, myPartner, handles))
		}
	} else {
		notes = append(notes, "Your bookings are unavailable right now.")
	}

	// Most-recently-updated first. RFC3339 timestamps sort correctly as strings;
	// empties sink to the bottom.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })

	return out, notes
}

// questionCollab projects one inbox question. Its asker waits; the Partner it
// was asked of has the next move while it is open.
func questionCollab(q map[string]any, myPartner string) Collab {
	st, _ := q["status"].(string)
	c := Collab{
		ID:      "q:" + str(q["id"]),
		Kind:    "question",
		Title:   firstNonEmpty(str(q["question"]), "Question"),
		With:    str(q["asker_username"]),
		Asker:   str(q["asker_username"]),
		NeedsMe: isOpenQuestion(st),
		Media:   []string{"talk"},
		Depth:   "question",
		State:   firstNonEmpty(st, "open"),
		Updated: firstNonEmpty(str(q["asked_at"]), str(q["answered_at"])),
		Href:    collabHref("q", str(q["id"])),
	}
	if myPartner != "" && str(q["asker_partner"]) == myPartner && str(q["target_partner"]) != myPartner {
		c.With, c.Asker, c.FromMe, c.NeedsMe = str(q["target_username"]), "you", true, false
	}
	return c
}

// reviewCollab projects one inbox review. While it is open, the next move is
// with whoever did not post the newest turn.
func reviewCollab(rv map[string]any, myPartner string) Collab {
	st, _ := rv["status"].(string)
	open := st == "open"
	fromMe := myPartner != "" && str(rv["asker_partner"]) == myPartner
	mine := myPartner != "" && str(rv["last_turn_author"]) == myPartner
	c := Collab{
		ID:      "rev:" + str(rv["thread_id"]),
		Kind:    "review",
		Title:   firstNonEmpty(str(rv["topic"]), "Review"),
		With:    str(rv["asker_username"]),
		Asker:   str(rv["asker_username"]),
		FromMe:  fromMe,
		NeedsMe: open && !mine,
		Replied: open && mine && !fromMe,
		Media:   reviewMedia(rv),
		Depth:   "review",
		State:   firstNonEmpty(st, "open"),
		Summary: turnsSummary(rv["turn_count"]),
		Updated: firstNonEmpty(str(rv["last_activity_at"]), str(rv["opened_at"])),
		Href:    collabHref("rev", str(rv["thread_id"])),
	}
	if fromMe {
		c.With, c.Asker = str(rv["target_username"]), "you"
	}
	return c
}

// askedByMe picks the questions and reviews I started out of an include=all
// inbox read, skipping any row already listed.
func askedByMe(resp map[string]any, myPartner string, listed []Collab) []Collab {
	if myPartner == "" {
		return nil
	}
	seen := map[string]bool{}
	for _, c := range listed {
		seen[c.ID] = true
	}
	var out []Collab
	add := func(c Collab) {
		if !seen[c.ID] {
			out = append(out, c)
		}
	}
	for _, q := range listFromMap(resp, "questions") {
		if str(q["asker_partner"]) == myPartner {
			add(questionCollab(q, myPartner))
		}
	}
	for _, rv := range listFromMap(resp, "reviews") {
		if str(rv["asker_partner"]) == myPartner {
			add(reviewCollab(rv, myPartner))
		}
	}
	return out
}

// bookingCollab projects one /v1/bookings hold row into a stream row. The
// counterparty is whichever side I'm not; the bookee's move is confirm/decline
// (NeedsMe), the booker is just waiting.
func bookingCollab(b map[string]any, myPartner string, handles map[string]string) Collab {
	bookerID := str(b["booker_partner_id"])
	bookeeID := str(b["bookee_partner_id"])
	iAmBookee := bookeeID == myPartner
	with := handles[bookeeID]
	if iAmBookee {
		with = handles[bookerID]
	}
	asker := firstNonEmpty(handles[bookerID], "a member")
	if bookerID == myPartner {
		asker = "you"
	}
	return Collab{
		Asker:   asker,
		ID:      "booking:" + str(b["booking_id"]),
		Kind:    "booking",
		Title:   truncateTitle(firstNonEmpty(str(b["purpose"]), "Booking hold"), 80),
		With:    with,
		FromMe:  bookerID == myPartner,
		NeedsMe: iAmBookee,
		Media:   []string{"schedule"},
		Depth:   "booking",
		State:   firstNonEmpty(str(b["status"]), "hold"),
		Updated: firstNonEmpty(str(b["updated_at"]), str(b["created_at"])),
		Href:    "/bookings/" + str(b["booking_id"]),
	}
}

// askCollabs projects the caller's /v1/me/interactions rows into stream Collabs,
// collapsing the turns of one conversation into a single row (ADR-0078). Rows are
// grouped by the stamped conversation_id; a group becomes one conversationCollab
// (first turn's title, turn count, latest activity/status, → /collab/conversation/
// {id}). Rows with no conversation_id are ungrouped and project one-per-row via
// askCollab, exactly as before (CLI/channel/pre-lens asks). Input order is the
// gateway's newest-first; the conversation row's first turn is therefore the
// oldest row in its group.
func askCollabs(interactions []map[string]any, myPartner string, res *nameResolver) []Collab {
	var out []Collab
	// Preserve first-seen order of conversations while bucketing their turns.
	order := []string{}
	groups := map[string][]map[string]any{}
	for _, in := range interactions {
		cid := str(in["conversation_id"])
		if cid == "" {
			out = append(out, askCollab(in, myPartner, res))
			continue
		}
		if _, seen := groups[cid]; !seen {
			order = append(order, cid)
		}
		groups[cid] = append(groups[cid], in)
	}
	for _, cid := range order {
		out = append(out, conversationCollab(cid, groups[cid], myPartner, res))
	}
	return out
}

// conversationCollab collapses the turns sharing one conversation_id into a single
// stream row (ADR-0078). The turns arrive newest-first (the gateway's order), so
// the FIRST turn of the conversation is the LAST element. The row reads as the
// conversation: the first turn's title, the turn count as the summary, the latest
// turn's status + activity date (the C5 "when" column), and a link to the stitched
// conversation page. Counterparty/FromMe are taken from any turn — a conversation
// is one (asker, owner) pair throughout. Never shows the conversation UUID.
func conversationCollab(conversationID string, turns []map[string]any, myPartner string, res *nameResolver) Collab {
	// Base the row on the first turn (oldest) for the title + relationship, then
	// overlay the latest turn's status/activity.
	first := turns[len(turns)-1]
	latest := turns[0]
	base := askCollab(first, myPartner, res)
	base.ID = "conv:" + conversationID
	base.State = firstNonEmpty(str(latest["status"]), base.State)
	base.Updated = firstNonEmpty(str(latest["occurred_at"]), base.Updated)
	base.Summary = turnsSummary(float64(len(turns)))
	base.Href = "/collab/conversation/" + url.PathEscape(conversationID)
	// A conversation's bindable contexts are its turns' outbox_ids — a store bound
	// to ANY turn lights the row's store chip.
	base.storeCtxIDs = nil
	// Agent(s): distinct agent names across ALL turns, not just the first — a
	// handed-off conversation can involve more than one agent, and the table's
	// Agent(s) column should never hide that behind a single name.
	seenAgent := map[string]bool{}
	var agents []string
	for _, t := range turns {
		if tid := str(t["id"]); tid != "" {
			base.storeCtxIDs = append(base.storeCtxIDs, tid)
		}
		if a := str(t["agent_name"]); a != "" && !seenAgent[a] {
			seenAgent[a] = true
			agents = append(agents, a)
		}
	}
	base.Agents = agents
	return base
}

// askRowByID returns the interaction row a single-ask Collab id ("ask:<outbox_id>")
// points at, or nil when the id is a grouped conversation ("conv:<id>") or no row
// matches. Lets the context page re-attach the per-ask "via <agent>" summary to
// the ungrouped rows without re-projecting.
func askRowByID(interactions []map[string]any, collabID string) map[string]any {
	raw, ok := strings.CutPrefix(collabID, "ask:")
	if !ok {
		return nil
	}
	for _, in := range interactions {
		if str(in["id"]) == raw {
			return in
		}
	}
	return nil
}

// askCollab projects one /v1/me/interactions row into a Collab (ADR-0074). The
// counterparty is named relative to me: when my agent answered (I'm the owner)
// it's the asker; when I asked, it's the agent that answered me — both BY NAME,
// never a UUID (the gateway already carries the asker/owner handles; the agent
// name is on the row). The title is the question, truncated, with a readable
// fallback when the payload carried no recognisable question key.
func askCollab(in map[string]any, myPartner string, res *nameResolver) Collab {
	id := str(in["id"])
	asker := firstNonEmpty(str(in["asker_username"]), res.person(str(in["asker_partner"]), ""))
	owner := firstNonEmpty(str(in["owner_username"]), res.person(str(in["owner_partner"]), ""))
	agentName := str(in["agent_name"])
	fromMe := str(in["asker_partner"]) == myPartner

	// Counterparty: the side I'm NOT. As owner → the asker; as asker → the agent
	// that answered (falling back to the owner's handle when the agent is unnamed).
	with := asker
	if fromMe {
		with = firstNonEmpty(agentName, owner)
	}

	question := str(in["question"])
	title := truncateTitle(question, 80)
	if title == "" {
		// No question text on the payload — synthesise a readable line by NAME.
		title = firstNonEmpty(asker, "Someone") + " asked " + firstNonEmpty(agentName, "an agent")
	}

	// Asker/Agent: the table's dedicated columns, distinct from With above.
	// Asker is always the literal human who asked ("you" when it's the caller),
	// never the agent — an ask is never something the human owner personally
	// took part in, so their name never belongs in the Asker slot either.
	askerDisplay := asker
	if fromMe {
		askerDisplay = "you"
	}
	var agents []string
	if agentName != "" {
		agents = []string{agentName}
	}

	return Collab{
		ID:          "ask:" + id,
		Kind:        "ask",
		Title:       title,
		With:        with,
		Asker:       askerDisplay,
		Agents:      agents,
		FromMe:      fromMe,
		NeedsMe:     false, // answered/informational for v1 — nothing waits on a move
		Media:       []string{"talk"},
		Depth:       "ask",
		State:       firstNonEmpty(str(in["status"]), "ok"),
		Updated:     str(in["occurred_at"]),
		Href:        collabHref("ask", id),
		storeCtxIDs: []string{id}, // the ask's outbox_id = its collaboration context
	}
}

// truncateTitle collapses a (possibly multi-line) question to a single-line
// title of at most max runes, appending "…" when it had to cut. Pure.
func truncateTitle(s string, max int) string {
	flat := strings.Join(strings.Fields(s), " ")
	r := []rune(flat)
	if len(r) <= max {
		return flat
	}
	return strings.TrimSpace(string(r[:max])) + "…"
}

// fetchMyTasksCtx is the context-only twin of fetchMyTasks (handlers_dashboard.go):
// the same two-call merge (assignee_partner + repeatable assignee_agent), deduped
// by ticket_id, but projected straight into Collab rows. It takes the ctx rather
// than the *http.Request so streamForMe can stay request-free and unit-testable.
func (s *server) fetchMyTasksCtx(ctx context.Context, sess *session, handles map[string]string, myPartner string) ([]Collab, string) {
	seen := map[string]bool{}
	var out []Collab
	failed := 0
	attempted := 0

	add := func(rows []map[string]any) {
		for _, t := range rows {
			id := str(t["ticket_id"])
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true

			status := firstNonEmpty(str(t["status"]), "todo")
			lifecycle := str(t["lifecycle"])
			createdBy := str(t["created_by"])
			fromMe := createdBy == myPartner

			// With: the other party. A self-task (I created it, assigned to me/my
			// agent) has no counterparty. Otherwise show the creator's handle.
			with := ""
			if !fromMe {
				with = firstNonEmpty(str(t["created_by_username"]), handles[createdBy])
			}

			summary := ""
			if lifecycle == "draft" {
				summary = "draft"
			}

			out = append(out, Collab{
				ID:      "tkt:" + id,
				Kind:    "task",
				Title:   firstNonEmpty(str(t["title"]), "Task"),
				With:    with,
				Asker:   firstNonEmpty(with, "you"),
				FromMe:  fromMe,
				NeedsMe: status != "done", // assigned to me/my agent (the filter) and not finished
				Media:   []string{"tasks"},
				Depth:   "task",
				State:   status,
				Summary: summary,
				Updated: firstNonEmpty(str(t["updated_at"]), str(t["created_at"])),
				Href:    collabHref("tkt", id),
			})
		}
	}

	// 1) Tasks assigned directly to me.
	if myPartner != "" {
		attempted++
		q := url.Values{"assignee_partner": []string{myPartner}}
		if rows, err := s.gatewayListAll(ctx, sess, "/v1/tickets?"+q.Encode()); err == nil {
			add(rows)
		} else {
			failed++
		}
	}

	// 2) Tasks assigned to any of my agents — assignee_agent is repeatable and the
	// gateway ORs the values, so one call covers all my agents.
	if ids := s.myAgentIDsCtx(ctx, sess); len(ids) > 0 {
		attempted++
		q := url.Values{"assignee_agent": ids}
		if rows, err := s.gatewayListAll(ctx, sess, "/v1/tickets?"+q.Encode()); err == nil {
			add(rows)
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

// myAgentIDsCtx is the context-only twin of myAgentIDs (handlers_dashboard.go).
func (s *server) myAgentIDsCtx(ctx context.Context, sess *session) []string {
	if sess == nil || sess.Username == "" {
		return nil
	}
	resp, err := s.registryGetJSON(ctx, sess, "/v1/workspaces/"+url.PathEscape(sess.Username)+"/agents")
	if err != nil {
		return nil
	}
	var ids []string
	for _, a := range listFromMap(resp, "agents") {
		if id := str(a["agent_id"]); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// ---- small pure helpers ----------------------------------------------------

// str coerces a JSON scalar to a string ("" for nil/non-string), the read shape
// the gateway/registry projections deliver via listFromMap.
func str(v any) string {
	s, _ := v.(string)
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// isOpenQuestion: a question still needs me when it has no answer yet. The
// projection's status is "open"/"unanswered" while pending; anything else
// (answered/resolved) is off my plate.
func isOpenQuestion(status string) bool {
	switch status {
	case "open", "unanswered", "pending", "":
		return true
	default:
		return false
	}
}

// isOpenConsultancy: anything not yet resolved/declined still wants my attention
// (proposed, accepted, active …). Read-only heuristic over the status enum.
func isOpenConsultancy(status string) bool {
	switch status {
	case "resolved", "declined", "cancelled", "completed":
		return false
	default:
		return true
	}
}

// reviewMedia: a review is a conversation that can spawn tasks. We can only see
// the conversation on the list projection, so advertise "talk"; the detail view
// (built separately) is where tasks/docs would surface.
func reviewMedia(_ map[string]any) []string { return []string{"talk"} }

func turnsSummary(v any) string {
	n := toInt(v)
	switch {
	case n <= 0:
		return ""
	case n == 1:
		return "1 turn"
	default:
		return itoa(n) + " turns"
	}
}

func messagesSummary(v any) string {
	n := toInt(v)
	switch {
	case n <= 0:
		return ""
	case n == 1:
		return "1 message"
	default:
		return itoa(n) + " messages"
	}
}

func consultancySummary(cn map[string]any) string {
	amt := str(cn["compensation_amount"])
	cur := str(cn["compensation_currency"])
	if amt == "" {
		return ""
	}
	if cur != "" {
		return amt + " " + cur
	}
	return amt
}

// toInt coerces a JSON number (float64 after decode) or string to an int.
func toInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		x := 0
		for _, r := range n {
			if r < '0' || r > '9' {
				return 0
			}
			x = x*10 + int(r-'0')
		}
		return x
	default:
		return 0
	}
}

// itoa is a tiny non-negative int→string (avoids importing strconv for one use).
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
