// Screen 3 — one collaboration, opened (ADR-0073). The proof that the spine
// payload (conversation + tasks + docs) lives in ONE view, with the two dials
// (depth, delivery-state) in the header. This is the READ side: a CollabDetail
// is assembled, read-only, from the existing gateway/registry detail projections
// — no new backend state, no schema/migration changes.
//
// collabDetail parses the source-prefixed id (q:/rev:/con:/tkt:/disc:/proj:,
// the same scheme collab.go mints on the home stream) and composes the opened
// collaboration best-effort: a failing fetch appends a Note and contributes
// nothing, never erroring the page. tkt and proj are the priority presets (the
// task and the all-three-media showcase); q/rev/con/disc are lighter — they
// show the header + conversation, deferring deep editing to their own screens.
package main

import (
	"context"
	"net/url"
	"strings"
)

// ConvLine is one turn/message/comment in the conversation payload.
type ConvLine struct {
	Author string
	Body   string
	When   string
	// Safeguards is set on an agent's reply in a discussion (FR35–37).
	Safeguards *conciergeSafeguards
}

// TaskLine is one task in the ☑ Tasks payload.
type TaskLine struct {
	Title    string
	Assignee string
	State    string // todo|in_progress|blocked|done|draft…
}

// CollabDetail backs Screen 3 — one collaboration, opened. The header carries
// the two dials (Depth, State) and the presentational Actions; the body is the
// spine payload (Conversation + Tasks + Store) plus the quiet external Sync foot.
type CollabDetail struct {
	ID    string
	Kind  string // task|project|question|review|consultancy|discussion
	Title string
	// Parties is the header relationship line, e.g. "kai ⇄ Priya" or "N members".
	Parties string
	Depth   string   // preset label (the depth dial's current setting)
	State   string   // status / delivery-state (the second dial)
	Actions []string // presentational labels, e.g. ["Promote","Mark done","+ doc"]

	Conversation []ConvLine
	Tasks        []TaskLine
	Sync         []string // external bindings, e.g. "GitHub #142", "Slack #renovation"
	// ---- external integrations (task kind) -----------------------------------
	// Bindings + the Track-adapter picker feed the shared external_integrations
	// panel (the same component forum pages use); TaskUUID builds its POST
	// targets (/tickets/{uuid}/bindings).
	Bindings     []map[string]any
	Integrations []map[string]any
	TaskUUID     string

	// ---- write-side affordances (Pass B) -------------------------------------
	// CanReply gates the working reply box: true for the conversational kinds
	// (task/review/consultancy/discussion); false for question (answered by the
	// target partner via CanAnswer, or — already-answered — shown as a label) and
	// project (no single thread).
	CanReply bool
	// CanAnswer gates the question answer box (D1): true only when the caller IS
	// the question's target partner AND the question is still open. The target
	// answers via POST /collab/question/{id}/answer → gateway /v1/questions/{id}/answers. A
	// non-target or an already-answered question keeps the labelled ReplyNote.
	CanAnswer bool
	// AnswerID is the raw question id the answer form posts to (the question's
	// uuid). Only set alongside CanAnswer.
	AnswerID string
	// ReplyNote labels the box when CanReply is false (e.g. questions).
	ReplyNote string
	// IsDraft drives the task "Promote" affordance.
	IsDraft bool
	// Status is the raw task status (without the "draft · " prefix) for the
	// status-dial's current selection.
	Status string
	// ConPending is true when a consultancy is awaiting accept/decline.
	ConPending bool
	// Safeguards carries the FR35–37 disclosures the consumer saw when an agent
	// answered (ADR-0074 ask detail). nil for every other kind — only the ask
	// view renders the "AI safeguards" envelope. Reuses the conciergeSafeguards
	// shape + .col-concierge-safeguards styling shipped in PR #125.
	Safeguards *conciergeSafeguards

	// ---- ADR-0074 slices 2–3: deepen-in-place affordances + lineage ----------
	// Handoff drives the asker-only "Continue this with <owner>" action on an ask
	// detail. nil when the action shouldn't show (not the asker, or a transition
	// already exists — the dial already turned). Owner is the human's NAME.
	Handoff *HandoffAction
	// Provenance is the back-link to the rung this one deepened out of — shown on
	// a review that started from an ask ("Started from an ask <agent> answered"),
	// or on an ask that's been continued ("↪ Continued with <owner> →"). nil
	// when this rung is the start of its chain.
	Provenance *LineageLink
	// Forward is the link to the rung this one deepened INTO — shown on a review
	// once it has graduated to a consultancy. nil otherwise.
	Forward *LineageLink
	// Graduate drives the review "Propose a consultancy from this thread" action
	// (either party). nil when the kind isn't a review, or it already graduated.
	Graduate *GraduateAction
	// Lineage is the full ordered chain rendered on a consultancy detail (from the
	// transitions read), e.g. ["asked noor's agent", "talked it through with noor",
	// "accepted as a consultancy"]. Empty when there's no recorded chain.
	Lineage []LineageStep
	// Superseded marks a rung the dial has turned out of (an outgoing transition
	// exists). Superseded rungs are read-only: no replies, no new tasks, no
	// graduate — the Forward link is where the collaboration lives now.
	Superseded bool

	// ---- ADR-0079 slice 2: the Store section ---------------------------------
	// Store is the party-visible store payload bound to this context (bound stores
	// + referenced items). nil → no Store section (also the silent-denial shape: a
	// non-party's context read 404s and lands here as nil).
	Store *StorePayload
	// StoreBind carries the owner-only bind/reference controls, set only for a
	// context the viewer owns AND the registry can bind in slice 1 (an ask via its
	// outbox_id, or a project). nil otherwise.
	StoreBind *StoreBindControls
}

// HasStore / HasStoreBind let the template branch on the Store section.
func (d CollabDetail) HasStore() bool     { return d.Store.HasStore() }
func (d CollabDetail) HasStoreBind() bool { return d.StoreBind != nil }

// HandoffAction backs the "continue this as a review" form on an ask detail
// (ADR-0074). Either party can turn the dial: the asker continues with the
// owner ("Not sure about this answer?"), or the owner steps in with the asker
// ("Want to follow up personally?"). With is the counterparty shown in the
// copy; the form posts to /collab/ask/{AskID}/handoff either way.
type HandoffAction struct {
	AskID string
	With  string
	Owner bool // true → the viewer owns the agent; step-in framing
}

// LineageLink is a labelled link to another rung in the chain (provenance back,
// or forward to a graduated consultancy). Href is a readable /collab/... URL.
type LineageLink struct {
	Label string
	Href  string
}

// GraduateAction backs the review "Propose a consultancy from this thread"
// action (ADR-0074 slice 3). It pre-fills the existing consultancy propose form
// via a /start?kind=consultancy link carrying the source linkage + prefilled
// agent/client/topic — Href is that pre-filled URL.
type GraduateAction struct {
	Href string
}

// LineageStep is one rendered line of a collaboration's recorded history, with
// an optional link to the rung it names.
type LineageStep struct {
	Text string
	Href string
}

// HasHandoff/HasProvenance/HasForward/HasGraduate/HasLineage let the template
// branch on the optional affordances. Exported for html/template.
func (d CollabDetail) HasHandoff() bool    { return d.Handoff != nil }
func (d CollabDetail) HasProvenance() bool { return d.Provenance != nil }
func (d CollabDetail) HasForward() bool    { return d.Forward != nil }
func (d CollabDetail) HasGraduate() bool   { return d.Graduate != nil }
func (d CollabDetail) HasLineage() bool    { return len(d.Lineage) > 0 }

// HasSafeguards reports whether the FR35–37 disclosure envelope is present, so
// the ask detail template can branch on it. Exported for html/template.
func (d CollabDetail) HasSafeguards() bool { return d.Safeguards != nil }

// HasAnswerBox reports whether the question answer box should render (D1): the
// caller is the question's target and it's still open. Exported for the template.
func (d CollabDetail) HasAnswerBox() bool { return d.CanAnswer && d.AnswerID != "" }

// Path is the readable "{kind}/{rawid}" portion the collab.html forms post to
// (POST /collab/{kind}/{id}/reply|action). It re-derives the readable kind word
// and raw id from the internal source-prefixed ID, so the template never sees
// the abbreviation. Exported for html/template.
func (d CollabDetail) Path() string {
	prefix, raw, ok := splitCollabID(d.ID)
	if !ok {
		return ""
	}
	kind := prefixToKind[prefix]
	if kind == "" {
		kind = prefix
	}
	return kind + "/" + url.PathEscape(raw)
}

// CanStatus / CanResolve / CanAccept report which header dials apply, so the
// template can branch without re-deriving the kind. Exported for html/template.
func (d CollabDetail) CanStatus() bool { return d.Kind == "task" }
func (d CollabDetail) CanResolve() bool {
	return !d.Superseded && ((d.Kind == "review" && d.State == "open") || (d.Kind == "consultancy" && d.State == "accepted"))
}
func (d CollabDetail) CanAccept() bool { return d.Kind == "consultancy" && d.ConPending }

// HasConversation/HasTasks/HasSync let the template branch on payload
// presence without a non-nil-vs-empty dance (html/template can't call len on a
// nil slice ergonomically inside {{if}} for every shape). Exported for the
// template (html/template cannot reach unexported methods).
func (d CollabDetail) HasConversation() bool { return len(d.Conversation) > 0 }
func (d CollabDetail) HasTasks() bool        { return len(d.Tasks) > 0 }
func (d CollabDetail) HasSync() bool         { return len(d.Sync) > 0 }

// collabDetail parses the source-prefixed id and assembles the opened
// collaboration best-effort. It never errors: an unknown/unparseable id returns
// a minimal header with a single note; a failed fetch appends a note and shows
// the graceful empty payload.
func (s *server) collabDetail(ctx context.Context, sess *session, id string) (CollabDetail, []string) {
	prefix, raw, ok := splitCollabID(id)
	if !ok {
		return CollabDetail{ID: id, Title: "Unknown collaboration"},
			[]string{"That collaboration id isn't one we recognise."}
	}

	// One id→name resolver per detail render, so every party/assignee/author is a
	// NAME, never a raw UUID (ADR-0073 global rule).
	res := s.newResolver(ctx, sess)

	switch prefix {
	case "tkt":
		return s.ticketDetail(ctx, sess, res, id, raw)
	case "proj":
		return s.projectDetail(ctx, sess, res, id, raw)
	case "disc":
		return s.discussionDetail(ctx, sess, res, id, raw)
	case "rev":
		return s.reviewDetail(ctx, sess, res, id, raw)
	case "con":
		return s.consultancyDetail(ctx, sess, res, id, raw)
	case "q":
		return s.questionDetail(ctx, sess, id, raw)
	case "ask":
		return s.askDetail(ctx, sess, res, id, raw)
	default:
		return CollabDetail{ID: id, Title: "Unknown collaboration"},
			[]string{"That collaboration kind isn't one we can open yet."}
	}
}

// splitCollabID splits a source-prefixed id ("tkt:<uuid>") into ("tkt","<uuid>").
// The remainder may itself contain colons (it won't today, but be liberal); only
// the first segment is the prefix. Returns ok=false when there's no prefix or no
// remainder.
func splitCollabID(id string) (prefix, rest string, ok bool) {
	i := strings.IndexByte(id, ':')
	if i <= 0 || i == len(id)-1 {
		return "", "", false
	}
	return id[:i], id[i+1:], true
}

// ---- tkt: a single task (do it well) ---------------------------------------

// ticketDetail opens a task (ADR-0072 gateway ticket). Conversation = its
// comments; Tasks = the ticket itself as one row; Sync = its external bindings;
// Parties = creator ⇄ assignee (handles resolved off /v1/members). Depth="task";
// State = status (+ "draft" prefix when lifecycle is draft).
func (s *server) ticketDetail(ctx context.Context, sess *session, res *nameResolver, id, uuid string) (CollabDetail, []string) {
	d := CollabDetail{ID: id, Kind: "task", Depth: "task", Title: "Task"}
	var notes []string

	t, err := s.gatewayGetJSON(ctx, sess, "/v1/tickets/"+url.PathEscape(uuid))
	if err != nil {
		d.Actions = []string{"Promote", "Mark done", "+ doc"}
		return d, []string{"This task is unavailable right now."}
	}

	d.Title = firstNonEmpty(str(t["title"]), "Task")

	status := firstNonEmpty(str(t["status"]), "todo")
	draft := str(t["lifecycle"]) == "draft"
	d.State = status
	if draft {
		d.State = "draft · " + status
	}
	d.Status = status
	d.IsDraft = draft
	d.CanReply = true // a task's comments thread is its conversation

	// Parties: creator ⇄ assignee, both as NAMES (ADR-0073: never a raw id). The
	// ticket row carries created_by_username; the assignee is a raw partner/agent
	// id resolved to a handle/name via the per-request resolver.
	creator := res.person(str(t["created_by"]), str(t["created_by_username"]))
	assignee := ticketAssignee(t, res)
	d.Parties = partiesLine(creator, assignee)

	// Actions per the wireframe (presentational).
	d.Actions = []string{"Promote", "Mark done", "+ doc"}

	// Conversation = the ticket's comments (same shape ticket_detail.html reads).
	for _, c := range listOf(t["comments"]) {
		author := str(c["author_username"])
		if a := str(c["author_agent_name"]); a != "" {
			author = a + " (agent)"
		}
		// Still-unmapped external author (ADR-0066) — show the handle with its
		// source label (ADR-0135). A resolved handle arrives as author_username.
		if author == "" {
			if ext := str(c["author_external"]); ext != "" {
				author = ext + " (" + firstNonEmpty(str(c["author_source"]), "external") + ")"
			}
		}
		d.Conversation = append(d.Conversation, ConvLine{
			Author: author,
			Body:   str(c["body"]),
			When:   str(c["created_at"]),
		})
	}

	// Tasks = the ticket itself, as a single row (the "one task" payload).
	d.Tasks = []TaskLine{{
		Title:    d.Title,
		Assignee: assignee,
		State:    status,
	}}

	// External bindings: the quiet synced foot AND the full panel (table +
	// binding picker — the same shared component forum pages use, ADR-0066).
	if bresp, err := s.gatewayGetJSON(ctx, sess, "/v1/tickets/"+url.PathEscape(uuid)+"/bindings"); err == nil {
		d.Bindings = listFromMap(bresp, "bindings")
		d.Sync = bindingsSync(d.Bindings)
	}
	d.TaskUUID = uuid
	// Tasks-enabled credentials only (ADR-0180) — gateway enforces the lender
	// rule + ticket-write gate on post (ADR-0087 §5); the panel is a hint.
	d.Integrations = s.integrationsForSpine(ctx, sess, "tasks")

	return d, notes
}

// ---- proj: the all-three-media showcase (do it well) -----------------------

// projectDetail opens a project (ADR-0045 registry project). Tasks = its gateway
// tickets; Conversation = best-effort project discussions (none discoverable on
// the projection today → empty with a note);
// deliverables note (ADR-0072 §5 / ADR-0073). Parties = "N members"; Depth=
// "project"; State="active".
func (s *server) projectDetail(ctx context.Context, sess *session, res *nameResolver, id, slug string) (CollabDetail, []string) {
	d := CollabDetail{ID: id, Kind: "project", Depth: "project", Title: slug, State: "active"}
	var notes []string

	d.Actions = []string{"Propose as consultancy", "Mark delivered", "+ task", "+ doc"}

	resp, err := s.registryGetJSON(ctx, sess, "/v1/projects/"+url.PathEscape(slug))
	if err != nil {
		return d, []string{"This project is unavailable right now."}
	}

	proj, _ := resp["project"].(map[string]any)
	if proj != nil {
		d.Title = firstNonEmpty(str(proj["display_name"]), slug)
		d.State = firstNonEmpty(str(proj["status"]), "active")
	}

	// Parties = "N members": partner members + agent members from the overview.
	members := len(listFromMap(resp, "partner_members")) + len(listFromMap(resp, "agent_members"))
	d.Parties = membersLine(members)

	// Tasks = the project's gateway tickets (ADR-0072). Best-effort; resolve
	// assignees to NAMES via the per-request resolver for a readable column.
	if proj != nil {
		if pid := str(proj["project_id"]); pid != "" {
			if rows, err := s.gatewayListAll(ctx, sess, "/v1/tickets?project_id="+url.QueryEscape(pid)); err == nil {
				for _, t := range rows {
					state := firstNonEmpty(str(t["status"]), "todo")
					if str(t["lifecycle"]) == "draft" {
						state = "draft"
					}
					d.Tasks = append(d.Tasks, TaskLine{
						Title:    firstNonEmpty(str(t["title"]), "Task"),
						Assignee: ticketAssignee(t, res),
						State:    state,
					})
				}
			} else {
				notes = append(notes, "This project's tasks are unavailable right now.")
			}
		}
	}

	// Conversation: project discussions aren't discoverable from the overview
	// projection today (ADR-0073 open thread: contexts over one stream). Leave it
	// empty with a note rather than guessing a join.
	notes = append(notes, "Project discussions live in the forums for now — they'll fold into this view later.")

	// Store section (ADR-0079). A project is a bindable context; its public id is
	// the project_id. The project owner gets the bind/reference controls.
	if proj != nil {
		if pid := str(proj["project_id"]); pid != "" {
			d.Store = s.contextStorePayload(ctx, sess, "project", pid)
			ownerPartner := str(proj["owner_partner"])
			if ownerPartner != "" && sess != nil && ownerPartner == sess.PartnerID {
				d.StoreBind = s.myStoreBindControls(ctx, sess, "project", pid)
			}
		}
	}

	return d, notes
}

// ---- disc: a discussion thread ---------------------------------------------

// discussionDetail opens a discussion (FR51). Conversation = its messages;
// Tasks empty. Depth="discussion".
func (s *server) discussionDetail(ctx context.Context, sess *session, res *nameResolver, id, did string) (CollabDetail, []string) {
	d := CollabDetail{ID: id, Kind: "discussion", Depth: "discussion", Title: "Discussion"}

	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/discussions/"+url.PathEscape(did))
	if err != nil {
		return d, []string{"This discussion is unavailable right now."}
	}

	d.Title = firstNonEmpty(str(resp["topic"]), "Discussion")
	d.State = firstNonEmpty(str(resp["status"]), "active")
	// started_by_username when the starter is (or resolves to) a member; else the
	// external handle for an unmapped inbound starter (ADR-0135).
	d.Parties = handleParty(firstNonEmpty(str(resp["started_by_username"]), str(resp["started_by_external"])))
	d.CanReply = true
	for _, m := range discussionMessages(resp) {
		sg, _ := m["safeguards"].(*conciergeSafeguards)
		d.Conversation = append(d.Conversation, ConvLine{
			Safeguards: sg,
			// Unmapped external authors fall back to their handle (ADR-0066).
			Author: firstNonEmpty(str(m["author_username"]), str(m["author_agent_name"]), str(m["author_external"])),
			Body:   str(m["body"]),
			When:   firstNonEmpty(str(m["posted_at"]), str(m["created_at"])),
		})
	}
	// Tasks spawned from this discussion (ADR-0073).
	d.Tasks = s.sourceTasks(ctx, sess, res, "discussion", did)
	return d, nil
}

// ---- rev: a review thread (best-effort) ------------------------------------

// reviewDetail opens a review thread. Conversation = its turns; Tasks/Docs
// empty (a review can spawn tasks, but they aren't linked on the projection).
func (s *server) reviewDetail(ctx context.Context, sess *session, res *nameResolver, id, tid string) (CollabDetail, []string) {
	d := CollabDetail{ID: id, Kind: "review", Depth: "review", Title: "Review"}

	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/reviews/"+url.PathEscape(tid))
	if err != nil {
		return d, []string{"Conversation lives in reviews — it's unavailable right now."}
	}

	d.Title = firstNonEmpty(str(resp["topic"]), "Review")
	d.State = firstNonEmpty(str(resp["status"]), "open")
	askerName := str(resp["asker_username"])
	targetName := str(resp["target_username"])
	d.Parties = partiesLine(askerName, targetName)
	d.Conversation = turnsConversation(resp["turns"])
	d.CanReply = true
	// Tasks spawned from this review (ADR-0073) — now linked via source_kind/id.
	d.Tasks = s.sourceTasks(ctx, sess, res, "review", tid)

	// ADR-0074 lineage stitching. Provenance: this review started from an ask the
	// agent answered (incoming handler-transition). Forward: it graduated to a
	// consultancy (outgoing depth-transition). Graduate action: offer the
	// free→paid step while it hasn't graduated yet.
	edges := s.collabTransitions(ctx, sess, "review", tid)
	if in := firstIncoming(edges, "review", tid); in != nil && in.FromKind == "ask" {
		d.Provenance = &LineageLink{
			Label: "Started from an ask " + firstNonEmpty(targetName, "the owner") + "'s agent answered",
			Href:  collabHref("ask", in.FromID),
		}
	}
	if out := firstOutgoing(edges, "review", tid); out != nil && out.ToKind == "consultancy" {
		d.Forward = &LineageLink{
			Label: "↪ Graduated to a consultancy →",
			Href:  collabHref("con", out.ToID),
		}
		// The dial turned — this rung is read-only so new replies and tasks
		// can't land where nobody is looking.
		d.Superseded = true
		d.CanReply = false
		d.ReplyNote = "This review graduated to a consultancy — the conversation and tasks continue there."
	} else {
		// Not yet graduated — offer the "Propose a consultancy from this thread"
		// action, pre-filling the existing propose flow with the chain's agent,
		// the asker as client, the topic, and the review source linkage.
		d.Graduate = &GraduateAction{Href: s.graduateHref(ctx, sess, resp, tid, askerName)}
	}

	// Store section (ADR-0084). A review is a bindable context; its public id is the
	// thread id. Both parties (asker + target) may bring their own crates, so EITHER
	// party gets the bind controls — each binds stores from their own workspace, and
	// the other reads them through the party-guarded context read.
	d.Store = s.contextStorePayload(ctx, sess, "review", tid)
	if reviewViewerIsParty(resp, sess) {
		d.StoreBind = s.myStoreBindControls(ctx, sess, "review", tid)
	}
	return d, nil
}

// reviewViewerIsParty reports whether the session partner is the review's asker or
// target — either may bind their own stores (ADR-0084 §4: both sides bring crates).
func reviewViewerIsParty(resp map[string]any, sess *session) bool {
	if sess == nil || sess.PartnerID == "" {
		return false
	}
	return str(resp["asker_partner"]) == sess.PartnerID || str(resp["target_partner"]) == sess.PartnerID
}

// graduateHref builds the pre-filled /start?kind=consultancy URL for graduating
// a review into a consultancy (ADR-0074 slice 3). It threads the chain's agent
// (the review's agent), the client (the asker), the topic, and the review source
// linkage so the existing propose flow opens ready to submit.
func (s *server) graduateHref(_ context.Context, _ *session, review map[string]any, tid, askerName string) string {
	q := url.Values{}
	q.Set("kind", "consultancy")
	if a := str(review["agent_id"]); a != "" {
		q.Set("agent", a)
	}
	if asker := str(review["asker_partner"]); asker != "" {
		q.Set("client", asker)
	}
	if topic := str(review["topic"]); topic != "" {
		q.Set("topic", topic)
	}
	q.Set("source_kind", "review")
	q.Set("source_id", tid)
	if askerName != "" {
		q.Set("with", askerName)
	}
	return "/start?" + q.Encode()
}

// ---- con: a consultancy engagement (best-effort) ---------------------------

// consultancyDetail opens a consultancy engagement. Conversation = its turns;
// it carries talk+tasks+docs depth conceptually, but the turns are the only
// linkable payload on the engagement read, so Tasks/Docs stay empty here.
func (s *server) consultancyDetail(ctx context.Context, sess *session, res *nameResolver, id, eid string) (CollabDetail, []string) {
	d := CollabDetail{ID: id, Kind: "consultancy", Depth: "consultancy", Title: "Consultancy"}

	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/consultancies/"+url.PathEscape(eid))
	if err != nil {
		return d, []string{"Conversation lives in consultancy — it's unavailable right now."}
	}

	d.Title = firstNonEmpty(str(resp["topic"]), "Consultancy")
	d.State = firstNonEmpty(str(resp["status"]), "proposed")
	providerName := str(resp["provider_username"])
	clientName := str(resp["client_username"])
	d.Parties = partiesLine(providerName, clientName)
	d.Conversation = turnsConversation(resp["turns"])
	d.CanReply = true
	// "proposed" is the only state where accept/decline applies; resolve applies
	// whenever the engagement is still open.
	d.ConPending = d.State == "proposed"
	// Tasks spawned from this consultancy (ADR-0073).
	d.Tasks = s.sourceTasks(ctx, sess, res, "consultancy", eid)

	// ADR-0074 slice 3 — render the full recorded lineage (the deepen-in-place
	// chain) from the transitions read: "asked an agent → talked it through →
	// accepted as a consultancy". Each step links back to the rung it names.
	d.Lineage = s.consultancyLineage(ctx, sess, eid, providerName)

	// Store section (ADR-0084). A consultancy is a bindable context; its public id is
	// the engagement id. Both parties (provider + client) may bring their own crates,
	// so EITHER party gets the bind controls.
	d.Store = s.contextStorePayload(ctx, sess, "consultancy", eid)
	if consultancyViewerIsParty(resp, sess) {
		d.StoreBind = s.myStoreBindControls(ctx, sess, "consultancy", eid)
	}
	return d, nil
}

// consultancyViewerIsParty reports whether the session partner is the engagement's
// provider or client — either may bind their own stores (ADR-0084 §4).
func consultancyViewerIsParty(resp map[string]any, sess *session) bool {
	if sess == nil || sess.PartnerID == "" {
		return false
	}
	return str(resp["provider_partner"]) == sess.PartnerID || str(resp["client_partner"]) == sess.PartnerID
}

// consultancyLineage walks the transitions touching this consultancy and renders
// the chain that produced it as readable steps (ADR-0074 slice 3). The depth
// edge (review→consultancy) names the review it graduated from; following that
// review's own edges back, the handler edge (ask→review) names the original
// ask. Best-effort: a missing/denied read yields no lineage.
func (s *server) consultancyLineage(ctx context.Context, sess *session, eid, providerName string) []LineageStep {
	edges := s.collabTransitions(ctx, sess, "consultancy", eid)
	depth := firstIncoming(edges, "consultancy", eid)
	if depth == nil || depth.FromKind != "review" {
		return nil
	}
	reviewID := depth.FromID
	var steps []LineageStep

	// Walk back from the review to find the originating ask (the handler edge).
	revEdges := s.collabTransitions(ctx, sess, "review", reviewID)
	if handoff := firstIncoming(revEdges, "review", reviewID); handoff != nil && handoff.FromKind == "ask" {
		steps = append(steps, LineageStep{
			Text: "Started as an ask the agent answered",
			Href: collabHref("ask", handoff.FromID),
		})
	}
	steps = append(steps, LineageStep{
		Text: "Continued with " + firstNonEmpty(providerName, "the owner") + " as a review",
		Href: collabHref("rev", reviewID),
	})
	steps = append(steps, LineageStep{
		Text: "Accepted as a consultancy — billing from here",
	})
	return steps
}

// sourceTasks loads the tasks (gateway tickets) spawned from a collaboration —
// the ones linked via source_kind/source_id (ADR-0073). Mirrors projectDetail's
// project-ticket loop: assignees resolve to NAMES, drafts read as "draft".
// Best-effort; a failed read yields no tasks (the section shows its empty state).
func (s *server) sourceTasks(ctx context.Context, sess *session, res *nameResolver, kind, sourceID string) []TaskLine {
	q := url.Values{"source_kind": {kind}, "source_id": {sourceID}}
	rows, err := s.gatewayListAll(ctx, sess, "/v1/tickets?"+q.Encode())
	if err != nil {
		return nil
	}
	var out []TaskLine
	for _, t := range rows {
		state := firstNonEmpty(str(t["status"]), "todo")
		if str(t["lifecycle"]) == "draft" {
			state = "draft"
		}
		out = append(out, TaskLine{
			Title:    firstNonEmpty(str(t["title"]), "Task"),
			Assignee: ticketAssignee(t, res),
			State:    state,
		})
	}
	return out
}

// CanAddTask reports whether this collaboration kind supports spawning a linked
// task from its Tasks section (ADR-0073). Projects already manage tasks via their
// own page; questions are agent-answered. A superseded rung never takes new
// work — it would land where nobody is looking. Exported for html/template.
func (d CollabDetail) CanAddTask() bool {
	if d.Superseded {
		return false
	}
	return d.Kind == "review" || d.Kind == "consultancy" || d.Kind == "discussion"
}

// ---- q: a question (best-effort, lightest) ---------------------------------

// questionDetail opens a question (D1). It reads the authoritative per-question
// projection GET /v1/questions/{id} (the gateway guards it: only the asker or
// target gets a body, a non-party 404s). The question is asked OF a Partner's
// agent at the `question` engagement level but ANSWERED BY the target Partner —
// so when the caller IS the target and the question is still open, this renders
// a real rich-text answer box (CanAnswer) posting to /collab/question/{id}/answer
// → gateway /v1/questions/{id}/answers. A non-target, or an already-answered question, keeps the
// labelled state: the asker's question and (when present) the answer show as the
// conversation; the box is the disabled note.
func (s *server) questionDetail(ctx context.Context, sess *session, id, qid string) (CollabDetail, []string) {
	d := CollabDetail{ID: id, Kind: "question", Depth: "question", Title: "Question",
		ReplyNote: "Questions are answered by the Partner this was asked of — the answer appears here and in the asker's inbox."}

	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/questions/"+url.PathEscape(qid))
	if err != nil {
		return d, []string{"This question is unavailable right now — it may live in your inbox."}
	}

	d.Title = firstNonEmpty(str(resp["question"]), "Question")
	status := firstNonEmpty(str(resp["status"]), "open")
	d.State = status
	askerName := firstNonEmpty(str(resp["asker_username"]), "the asker")
	targetName := str(resp["target_username"])
	d.Parties = partiesLine(askerName, targetName)

	// The conversation: the asker's question, then the target's answer when one
	// exists. Both bodies are markdown by construction (rich-text inputs).
	if q := str(resp["question"]); q != "" {
		d.Conversation = append(d.Conversation, ConvLine{
			Author: askerName,
			Body:   q,
			When:   str(resp["asked_at"]),
		})
	}
	if a := str(resp["answer"]); a != "" {
		d.Conversation = append(d.Conversation, ConvLine{
			Author: firstNonEmpty(targetName, "the Partner") + " (answer)",
			Body:   a,
			When:   str(resp["answered_at"]),
		})
	}

	// The answer box renders only for the target, only while the question is open.
	iAmTarget := sess != nil && sess.PartnerID != "" && str(resp["target_partner"]) == sess.PartnerID
	if iAmTarget && status == "open" {
		d.CanAnswer = true
		d.AnswerID = qid
	} else if status == "open" {
		// Non-target, still open — make the disabled note say who answers it.
		d.ReplyNote = "Waiting on " + firstNonEmpty(targetName, "the Partner") + " to answer — the reply will appear here."
	}
	return d, nil
}

// ---- ask: an agent-handled exchange (ADR-0074, the identity moment) --------

// askDetail opens a front-door agent-handled ask — the "your agent answered
// while you were away" screen. It fetches GET /v1/interactions/{id} (guarded:
// the gateway 404s a non-party) and renders the Q → A as a readable two-line
// thread, both parties + the agent BY NAME (never a UUID), plus the FR35–37
// safeguards the consumer saw (fetched from the existing
// GET /v1/agents/{id}/safeguards, reusing PR #125's disclosure envelope).
//
// Read-only: an ask has no reply box (it was answered by the agent), so CanReply
// is false with a note. A disabled "Talk to <owner>" affordance is the seam for
// the slice-2 handoff — no deepen action is wired in this slice (ADR-0074 §1c).
func (s *server) askDetail(ctx context.Context, sess *session, res *nameResolver, id, raw string) (CollabDetail, []string) {
	d := CollabDetail{ID: id, Kind: "ask", Depth: "ask", Title: "Ask"}

	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/interactions/"+url.PathEscape(raw))
	if err != nil {
		return d, []string{"This exchange is unavailable right now."}
	}

	question := str(resp["question"])
	answer := str(resp["answer"])
	agentName := firstNonEmpty(str(resp["agent_name"]), res.agent(str(resp["agent_id"]), ""))
	asker := firstNonEmpty(str(resp["asker_username"]), res.person(str(resp["asker_partner"]), ""))
	owner := firstNonEmpty(str(resp["owner_username"]), res.person(str(resp["owner_partner"]), ""))
	askerPartner := str(resp["asker_partner"])
	ownerPartner := str(resp["owner_partner"])
	iAmAsker := askerPartner != "" && sess != nil && askerPartner == sess.PartnerID
	iAmOwner := ownerPartner != "" && sess != nil && ownerPartner == sess.PartnerID

	d.Title = firstNonEmpty(truncateTitle(question, 80), "Ask")
	d.State = firstNonEmpty(str(resp["status"]), "answered")
	// Parties: the asker and whoever actually answered — the AGENT, by name, not
	// the human owner (the owner never personally took part in an ask; showing
	// their name here reads as if they did). The owner only surfaces as a
	// "(your agent)" suffix, and only to the owner themselves.
	counterparty := firstNonEmpty(agentName, owner)
	if agentName != "" && iAmOwner {
		counterparty += " (your agent)"
	}
	d.Parties = partiesLine(asker, counterparty)

	// ADR-0074 — the agent→human handoff, from either side: the asker continues
	// with the owner, or the owner steps in with the asker. Shown only while the
	// dial hasn't turned yet: once a handler-transition out of this ask exists,
	// the action is replaced by a forward "↪ Continued with <name> →" link.
	// The counterparty from the viewer's side: the owner for the asker, the
	// asker for the owner.
	counterpart := firstNonEmpty(owner, "the owner")
	if iAmOwner {
		counterpart = firstNonEmpty(asker, "the asker")
	}
	edges := s.collabTransitions(ctx, sess, "ask", raw)
	if out := firstOutgoing(edges, "ask", raw); out != nil {
		// Already continued — link forward to the review that now carries it.
		d.Superseded = true
		d.Provenance = &LineageLink{
			Label: "↪ Continued with " + counterpart + " →",
			Href:  collabHref("rev", out.ToID),
		}
	} else if id := str(resp["agent_id"]); id != "" && id == s.collectiveAgentID(ctx, sess, agentName) {
		// No owner to continue with: the gateway refuses the review.
		d.ReplyNote = "The collective runs this agent, so there is no owner to continue this with."
	} else if iAmAsker {
		d.Handoff = &HandoffAction{AskID: raw, With: counterpart}
	} else if iAmOwner {
		d.Handoff = &HandoffAction{AskID: raw, With: counterpart, Owner: true}
	}
	if iAmOwner && d.Handoff == nil {
		// Owner view, dial already turned: nothing to post from here.
		d.ReplyNote = "Your agent answered this from its configured skills — there's no reply to post here."
	}

	// The exchange as a readable thread: the asker's question, then the agent's
	// answer attributed to the agent by name (not the owner — the disclosure is
	// that an AI answered).
	when := str(resp["occurred_at"])
	if question != "" {
		d.Conversation = append(d.Conversation, ConvLine{Author: firstNonEmpty(asker, "you"), Body: question, When: when})
	}
	if answer != "" {
		d.Conversation = append(d.Conversation, ConvLine{Author: firstNonEmpty(agentName, "an agent") + " (agent)", Body: answer, When: when})
	}

	// FR35–37 safeguards the consumer saw — fetched from the authoritative gateway
	// preview for this agent (the same envelope, not a re-derivation). Best-effort:
	// a failed/denied fetch just omits the notice.
	if agentID := str(resp["agent_id"]); agentID != "" {
		if sgResp, err := s.gatewayGetJSON(ctx, sess, "/v1/agents/"+url.PathEscape(agentID)+"/safeguards"); err == nil {
			d.Safeguards = parseAgentSafeguards(sgResp)
		}
	}

	// Store section (ADR-0079). An ask IS a collaboration; its public context id is
	// the interaction's outbox_id (== raw here — the gateway echoes it as the
	// interaction id). The owner of the agent that answered owns this context, so
	// they get the bind/reference controls over their own stores.
	d.Store = s.contextStorePayload(ctx, sess, "collaboration", raw)
	if iAmOwner {
		d.StoreBind = s.myStoreBindControls(ctx, sess, "collaboration", raw)
	}

	return d, nil
}

// parseAgentSafeguards maps the gateway's GET /v1/agents/{id}/safeguards body
// (applySafeguards in services/gateway/handlers_safeguards.go) into the shared
// conciergeSafeguards shape the .col-concierge-safeguards block renders. Returns
// nil when the three disclosures are all empty.
func parseAgentSafeguards(resp map[string]any) *conciergeSafeguards {
	sg := &conciergeSafeguards{
		AIDeclaration:      str(resp["ai_declaration"]),
		GuidanceDisclaimer: str(resp["guidance_disclaimer"]),
	}
	if esc, ok := resp["escalation_path"].(map[string]any); ok {
		sg.Escalation = str(esc["description"])
	}
	if sg.AIDeclaration == "" && sg.GuidanceDisclaimer == "" && sg.Escalation == "" {
		return nil
	}
	return sg
}

// ---- small pure helpers ----------------------------------------------------

// listOf coerces a decoded JSON array of objects to []map[string]any. Mirrors
// listFromMap but for a value already plucked from a parent map (e.g. the
// ticket detail's embedded "comments" array).
func listOf(v any) []map[string]any {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(arr))
	for _, e := range arr {
		if m, ok := e.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// turnsConversation maps a review/consultancy "turns" array into ConvLines (the
// shape review_detail.html / consultancy_detail.html read: author_username,
// body, posted_at).
func turnsConversation(v any) []ConvLine {
	var out []ConvLine
	for _, t := range listOf(v) {
		out = append(out, ConvLine{
			Author: str(t["author_username"]),
			Body:   str(t["body"]),
			When:   firstNonEmpty(str(t["posted_at"]), str(t["created_at"])),
		})
	}
	return out
}

// ticketAssignee resolves a ticket's single assignee (tickets_one_assignee CHECK:
// at most one of partner/agent) to a NAME — never a raw/short UUID (ADR-0073).
// Partner ids resolve to a handle and agent ids to an agent name via the
// per-request resolver; the row's own assignee_agent_name (when present) wins for
// the agent so it stays correct even for agents the resolver didn't see.
func ticketAssignee(t map[string]any, res *nameResolver) string {
	if p := str(t["assignee_partner"]); p != "" {
		return res.person(p, str(t["assignee_partner_username"]))
	}
	if a := str(t["assignee_agent"]); a != "" {
		return res.agent(a, str(t["assignee_agent_name"]))
	}
	return ""
}

// bindingsSync maps external adapter bindings to the quiet ⤴ synced foot labels,
// e.g. "GitHub #142" / "Slack #renovation". Falls back to adapter + external_ref.
func bindingsSync(bindings []map[string]any) []string {
	var out []string
	for _, b := range bindings {
		adapter := adapterShort(str(b["adapter_type"]))
		ref := str(b["external_ref"])
		switch {
		case adapter != "" && ref != "":
			out = append(out, adapter+" "+ref)
		case adapter != "":
			out = append(out, adapter)
		case ref != "":
			out = append(out, ref)
		}
	}
	return out
}

// adapterShort is the compact label for the synced foot (distinct from
// adapterLabel in main.go, which is deep-link copy). github-issues → "GitHub".
func adapterShort(a string) string {
	switch a {
	case "slack":
		return "Slack"
	case "github-issues", "github-discussions":
		return "GitHub"
	case "jira":
		return "JIRA"
	case "email":
		return "email"
	default:
		return a
	}
}

// partiesLine renders the header relationship "a ⇄ b". When one side is empty it
// shows the side we have; when both are empty it's "you" (a self-task).
func partiesLine(a, b string) string {
	switch {
	case a != "" && b != "" && a == b:
		return a + " (self)"
	case a != "" && b != "":
		return a + " ⇄ " + b
	case a != "":
		return a
	case b != "":
		return b
	default:
		return "you"
	}
}

// handleParty renders a single counterparty for presets with one named side
// (question asker, discussion starter).
func handleParty(h string) string {
	if h == "" {
		return "you"
	}
	return h
}

// membersLine renders the N-party header, "N members".
func membersLine(n int) string {
	if n == 1 {
		return "1 member"
	}
	return itoa(n) + " members"
}
