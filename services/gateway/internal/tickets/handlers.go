// handlers.go — HTTP handlers for the Tickets domain (ADR-0066 slice 4).
package tickets

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

// ---- GET /v1/tickets --------------------------------------------------------

// ticketListRawBatchMin is the smallest raw-fetch size HandleListTickets asks
// the store for per round when growing the visibility-filtered window — keeps
// the batch loop from making many tiny round-trips near the end of a small
// result set.
const ticketListRawBatchMin = 50

// HandleListTickets returns tickets visible to the caller, with optional filters.
//
//	@Summary      List tickets
//	@Tags         tickets
//	@Produce      json
//	@Security     BearerAuth
//	@Param        project_id        query     string  false  "Filter by project UUID (use 'none' for standalone)"
//	@Param        status            query     string  false  "Filter by status (todo, in_progress, blocked, done)"
//	@Param        lifecycle         query     string  false  "Filter by lifecycle (draft, ticket)"
//	@Param        assignee_partner  query     string  false  "Filter by assigned partner UUID"
//	@Param        assignee_agent    query     string  false  "Filter by assigned agent UUID (repeatable)"
//	@Param        source_kind       query     string  false  "Filter by source collaboration kind"
//	@Param        source_id         query     string  false  "Filter by source collaboration UUID"
//	@Success      200               {object}  map[string]interface{}
//	@Router       /v1/tickets [get]
func (d *Deps) HandleListTickets(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	// Filters (all optional). project_id="none" selects standalone tasks
	// (project_id IS NULL); assignee_agent may repeat for "me + my agents".
	f := TicketFilter{
		ProjectID:       r.URL.Query().Get("project_id"),
		Status:          r.URL.Query().Get("status"),
		Lifecycle:       r.URL.Query().Get("lifecycle"),
		AssigneePartner: r.URL.Query().Get("assignee_partner"),
		AssigneeAgents:  r.URL.Query()["assignee_agent"],
		SourceKind:      r.URL.Query().Get("source_kind"),
		SourceID:        r.URL.Query().Get("source_id"),
	}

	limit, offset := httpx.ParseLimitOffset(r)
	// Visibility filtering (ADR-0087 §4) happens AFTER the store fetch, so a
	// single offset+limit+1 fetch (as used elsewhere for ADR-0139) isn't
	// enough — an authz-hidden run of rows could make a raw batch that's full
	// pre-filter come back short post-filter, understating hasMore. Fetch in
	// raw batches, growing the raw window until either enough VISIBLE rows
	// are collected or the store itself runs out.
	authz := d.NewAuthz(r.Context(), collectiveID, callerID)
	want := offset + limit + 1
	visible := make([]TicketSummary, 0, want)
	rawOffset := 0
	for {
		rawLimit := want - len(visible)
		if rawLimit < ticketListRawBatchMin {
			rawLimit = ticketListRawBatchMin
		}
		batch, err := d.Store.ListTickets(r.Context(), collectiveID, f, rawLimit, rawOffset)
		if err != nil {
			d.Logger.Error("ticket list failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
			return
		}
		filtered, err := authz.FilterVisible(r.Context(), batch)
		if err != nil {
			d.Logger.Error("ticket list filtering failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
			return
		}
		visible = append(visible, filtered...)
		rawOffset += len(batch)
		if len(batch) < rawLimit || len(visible) >= want {
			break // store exhausted, or we have enough visible rows for this page
		}
	}
	if offset > 0 {
		if offset >= len(visible) {
			visible = visible[:0]
		} else {
			visible = visible[offset:]
		}
	}
	hasMore := len(visible) > limit
	if hasMore {
		visible = visible[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	httpx.RespondJSON(w, http.StatusOK, visible)
}

// ---- POST /v1/tickets -------------------------------------------------------

type createTicketRequest struct {
	ProjectID       string `json:"project_id"`
	Title           string `json:"title"`
	Body            string `json:"body"`
	AssigneePartner string `json:"assignee_partner"`
	AssigneeAgent   string `json:"assignee_agent"`
	// Source collaboration this task is spawned from (ADR-0073): kind is one of
	// review/consultancy/discussion and id is that thread's UUID. Both empty for a
	// standalone or project-scoped task.
	SourceKind string `json:"source_kind"`
	SourceID   string `json:"source_id"`
}

// validTaskSourceKinds are the collaboration kinds a task may be spawned from
// (ADR-0073). Projects use project_id, not the source pair; questions are
// agent-answered and don't spawn tasks here.
var validTaskSourceKinds = map[string]bool{"review": true, "consultancy": true, "discussion": true}

// HandleCreateTicket creates a new ticket (draft lifecycle, ADR-0072).
//
//	@Summary      Create ticket
//	@Tags         tickets
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      createTicketRequest  true  "Ticket payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      403   {object}  map[string]string
//	@Router       /v1/tickets [post]
func (d *Deps) HandleCreateTicket(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}

	var req createTicketRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	req.ProjectID = strings.TrimSpace(req.ProjectID)
	req.Title = strings.TrimSpace(req.Title)
	req.Body = strings.TrimSpace(req.Body)
	req.AssigneePartner = strings.TrimSpace(req.AssigneePartner)
	req.AssigneeAgent = strings.TrimSpace(req.AssigneeAgent)
	req.SourceKind = strings.TrimSpace(req.SourceKind)
	req.SourceID = strings.TrimSpace(req.SourceID)
	// project_id is OPTIONAL now (ADR-0072 §2): an empty value creates a
	// standalone task. Validate format only when provided.
	if req.Title == "" || req.Body == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "title and body are required"})
		return
	}
	if req.ProjectID != "" {
		if _, err := uuid.Parse(req.ProjectID); err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid project_id"})
			return
		}
	}
	// Source collaboration (ADR-0073): kind + id come as a pair. Validate the kind
	// vocab and the id format; the DB CHECK (tickets_source_pair) is the source of
	// truth, but reject obviously-bad input with a clean 400.
	if (req.SourceKind == "") != (req.SourceID == "") {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "source_kind and source_id must be set together"})
		return
	}
	if req.SourceKind != "" {
		if !validTaskSourceKinds[req.SourceKind] {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "source_kind must be review, consultancy, or discussion"})
			return
		}
		if _, err := uuid.Parse(req.SourceID); err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid source_id"})
			return
		}
		// Freeze gate (ADR-0074): no new task may be spawned from a source rung the
		// dial turned out of — it would land on a collaboration nobody is watching.
		// The API tier enforces what the web tier already hides (PR #130).
		if superseded, reason, err := d.Supersession.RungSupersededError(r.Context(), collectiveID, req.SourceKind, req.SourceID); err != nil {
			d.Logger.Error("task source supersession check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "supersession check failed"})
			return
		} else if superseded {
			httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": reason})
			return
		}
	}
	// XOR on assignees: the DB CHECK (tickets_one_assignee) is the source of
	// truth, but reject the obviously-bad both-set case with a clean 400 here.
	if req.AssigneePartner != "" && req.AssigneeAgent != "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "set at most one of assignee_partner, assignee_agent"})
		return
	}

	// The anchor decides the create gate (ADR-0087 §1): project → contribute at
	// the target project; source → party to the collaboration; standalone → the
	// caller's own reflexive task.
	if !d.RequireCreate(w, r, d.NewAuthz(r.Context(), collectiveID, callerID), req.ProjectID, req.SourceKind, req.SourceID) {
		return
	}

	// New tickets are drafts (ADR-0072 §1). Drafts are spine-only — no adapter
	// fan-out at create time (there's no binding yet).
	extRef, err := d.Task.OpenTask(r.Context(), task.OpenTaskRequest{
		CollectiveID:    collectiveID,
		Author:          contract.PartnerRef{PartnerID: callerID},
		ContainerRef:    contract.Container{Adapter: "tickets", Ref: req.ProjectID},
		Title:           req.Title,
		Body:            req.Body,
		AssigneePartner: req.AssigneePartner,
		AssigneeAgent:   req.AssigneeAgent,
		SourceKind:      req.SourceKind,
		SourceID:        req.SourceID,
	})
	if err != nil {
		d.Logger.Error("ticket create failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "ticket_id": extRef.ThreadRef})
}

// ---- GET /v1/tickets/{id} ---------------------------------------------------

// HandleGetTicket returns one ticket with its comments.
//
//	@Summary      Get ticket
//	@Tags         tickets
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Ticket UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/tickets/{id} [get]
func (d *Deps) HandleGetTicket(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	ticketID := r.PathValue("id")
	if _, err := uuid.Parse(ticketID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid ticket id"})
		return
	}

	// Visibility gate (ADR-0087 §3): absent and invisible are the same 404.
	summary, ok := d.RequireVisible(w, r, d.NewAuthz(r.Context(), collectiveID, callerID), ticketID)
	if !ok {
		return
	}

	comments, err := d.Store.ListComments(r.Context(), ticketID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "comments query failed"})
		return
	}
	// Read-time external-author resolution (ADR-0135): inbound GitHub-issue
	// comments from a member who proves their handle later resolve here.
	if d.Bindings != nil {
		_, badge := d.Bindings.TaskScopeAdapters(r.Context(), collectiveID, ticketID)
		refs := make([]inbound.ExternalAuthorRef, 0, len(comments))
		for _, c := range comments {
			if c.AuthorExternal != "" && c.AuthorUsername == "" && c.AuthorAgentName == "" {
				refs = append(refs, c.ExternalOrigin.Ref(c.AuthorExternal))
			}
		}
		resolved := d.ExternalAuthors.ResolveRowAuthors(r.Context(), collectiveID, refs)
		for i := range comments {
			c := &comments[i]
			if c.AuthorExternal == "" || c.AuthorUsername != "" || c.AuthorAgentName != "" {
				continue
			}
			if ra, ok := resolved[c.ExternalOrigin.Ref(c.AuthorExternal)]; ok && c.ExternalOrigin.MayMap(ra.PartnerID) {
				c.AuthorPartner = ra.PartnerID
				c.AuthorUsername = ra.Username
				c.AuthorExternal = ""
			} else {
				c.AuthorSource = humanizeAdapter(badge)
			}
		}
	}
	httpx.RespondJSON(w, http.StatusOK, TicketDetail{TicketSummary: summary, Comments: comments})
}

// humanizeAdapter maps an adapter slug to the label shown on the "external"
// source badge — duplicated from external_authors' HumanizeAdapter (a tiny,
// self-contained switch) rather than importing internal/externalauthors just
// for this one call, mirroring the rowScanner duplication precedent.
func humanizeAdapter(adapter string) string {
	switch adapter {
	case "slack":
		return "Slack"
	case "github", "github-issues":
		return "GitHub"
	case "email":
		return "Email"
	case "":
		return "external"
	default:
		return adapter
	}
}

// ---- PATCH /v1/tickets/{id} -------------------------------------------------

// updateTicketRequest uses optional-field semantics. A nil pointer = no change.
// For the clearable spine fields (ProjectID, AssigneePartner, AssigneeAgent) a
// non-nil pointer to "" clears the field (moves the task out of a project /
// unassigns). Lifecycle is gateway-only and not patchable here — promotion goes
// through POST /v1/tickets/{id}/promote.
type updateTicketRequest struct {
	Title           *string `json:"title"`
	Body            *string `json:"body"`
	Status          *string `json:"status"`
	ProjectID       *string `json:"project_id"`
	AssigneePartner *string `json:"assignee_partner"`
	AssigneeAgent   *string `json:"assignee_agent"`
}

// HandleUpdateTicket patches a ticket's title, body, status, project, or assignee.
//
//	@Summary      Update ticket
//	@Description  Partial update — omit any field to leave it unchanged. A null project_id clears the project (moves to standalone).
//	@Tags         tickets
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string               true  "Ticket UUID"
//	@Param        body  body      updateTicketRequest  true  "Fields to update"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      403   {object}  map[string]string
//	@Failure      404   {object}  map[string]string
//	@Router       /v1/tickets/{id} [patch]
func (d *Deps) HandleUpdateTicket(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	ticketID := r.PathValue("id")
	if _, err := uuid.Parse(ticketID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid ticket id"})
		return
	}

	var req updateTicketRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	// New spine status vocab (ADR-0072 §3), replacing open/in_progress/closed.
	if req.Status != nil {
		switch *req.Status {
		case "todo", "in_progress", "blocked", "done":
		default:
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "status must be todo, in_progress, blocked, or done"})
			return
		}
	}
	// project_id, when supplied, must be either empty (move out → standalone) or
	// a valid UUID (move into a project).
	if req.ProjectID != nil && *req.ProjectID != "" {
		if _, err := uuid.Parse(*req.ProjectID); err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid project_id"})
			return
		}
	}
	// XOR on assignees when both are being set non-empty in the same patch. The
	// DB CHECK (tickets_one_assignee) is the source of truth; this is a clean 400.
	if req.AssigneePartner != nil && *req.AssigneePartner != "" &&
		req.AssigneeAgent != nil && *req.AssigneeAgent != "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "set at most one of assignee_partner, assignee_agent"})
		return
	}

	// Write gate (ADR-0087 §3): the current anchor decides. Moving the task
	// INTO a project additionally needs the contribute right at the TARGET.
	authz := d.NewAuthz(r.Context(), collectiveID, callerID)
	current, ok := d.RequireWrite(w, r, authz, ticketID)
	if !ok {
		return
	}
	if req.ProjectID != nil && *req.ProjectID != "" && *req.ProjectID != current.ProjectID {
		allowed, err := authz.hasProjectPerm(r.Context(), permProjectContribute, *req.ProjectID)
		if err != nil {
			d.Logger.Error("ticket move permission check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
			return
		}
		if !allowed {
			httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only members of the target project can move tasks into it"})
			return
		}
	}

	// Contract fields (title/body/status/assignees) flow through the Task adapter
	// so a bound external ticket still syncs. Spine status is mapped to the
	// adapter-normalised vocab (todo→open, done→closed, blocked→in_progress) for
	// the spine write; the spine itself stores the new vocab unchanged (the
	// "tickets" adapter is the spine and persists req.Status verbatim).
	//
	// Ring-0 simplification: we do not validate assignee membership/visibility
	// here — the composite FK enforces same-collective and tickets_one_assignee
	// enforces the XOR. Heavier membership checks are deferred.
	_, err := d.Task.UpdateTask(r.Context(), task.UpdateTaskRequest{
		CollectiveID:    collectiveID,
		UpdatedBy:       contract.PartnerRef{PartnerID: callerID},
		ExternalRef:     contract.ExternalRef{Adapter: "tickets", ThreadRef: ticketID},
		Title:           req.Title,
		Body:            req.Body,
		Status:          req.Status,
		AssigneePartner: req.AssigneePartner,
		AssigneeAgent:   req.AssigneeAgent,
	})
	if err != nil {
		d.Logger.Error("ticket update failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}

	// project_id is a spine-only move (not part of the adapter contract — external
	// systems have no notion of our Project grouping). Apply it directly to the
	// spine when present.
	if req.ProjectID != nil {
		if err := d.Store.UpdateTicket(r.Context(), collectiveID, ticketID,
			TicketUpdate{ProjectID: req.ProjectID}, uuid.NewString(),
			BuildTicketEventPayload(uuid.NewString(), collectiveID, ticketID)); err != nil {
			d.Logger.Error("ticket project move failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
			return
		}
	}

	// Sync the new status to any bound external adapters (todo→open, done→closed,
	// blocked→in_progress). Spine-only drafts have no bindings, so this no-ops.
	if req.Status != nil {
		d.Bindings.MirrorTaskStatus(r.Context(), collectiveID, ticketID, *req.Status)
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- POST /v1/tickets/{id}/promote ------------------------------------------

// HandlePromoteTicket sets lifecycle='ticket' on a draft (ADR-0072 §1, Model B). Idempotent.
//
//	@Summary      Promote ticket from draft
//	@Description  Sets lifecycle=ticket on a draft. Idempotent — promoting an already-promoted ticket succeeds.
//	@Tags         tickets
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Ticket UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      403  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/tickets/{id}/promote [post]
func (d *Deps) HandlePromoteTicket(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	ticketID := r.PathValue("id")
	if _, err := uuid.Parse(ticketID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid ticket id"})
		return
	}
	if _, ok := d.RequireWrite(w, r, d.NewAuthz(r.Context(), collectiveID, callerID), ticketID); !ok {
		return
	}

	outboxID := uuid.NewString()
	payload := BuildTicketEventPayload(outboxID, collectiveID, ticketID)
	if err := d.Store.PromoteTicket(r.Context(), collectiveID, ticketID, outboxID, payload); err != nil {
		d.Logger.Error("ticket promote failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "promote failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "lifecycle": "ticket"})
}

// ---- POST /v1/tickets/{id}/comments -----------------------------------------

type addCommentRequest struct {
	Text string `json:"text"`
}

// HandleAddComment adds a comment to a ticket thread.
//
//	@Summary      Add ticket comment
//	@Tags         tickets
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string             true  "Ticket UUID"
//	@Param        body  body      addCommentRequest  true  "Comment payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      403   {object}  map[string]string
//	@Router       /v1/tickets/{id}/comments [post]
func (d *Deps) HandleAddComment(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	ticketID := r.PathValue("id")
	if _, err := uuid.Parse(ticketID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid ticket id"})
		return
	}

	var req addCommentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "text is required"})
		return
	}
	// Commenting is a write on the task (ADR-0087 §1).
	if _, ok := d.RequireWrite(w, r, d.NewAuthz(r.Context(), collectiveID, callerID), ticketID); !ok {
		return
	}

	extRef, err := d.Task.CommentOnTask(r.Context(), task.CommentRequest{
		CollectiveID: collectiveID,
		Author:       contract.PartnerRef{PartnerID: callerID},
		ExternalRef:  contract.ExternalRef{Adapter: "tickets", ThreadRef: ticketID},
		Body:         req.Text,
	})
	if err != nil {
		d.Logger.Error("ticket comment failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "comment failed"})
		return
	}
	d.Bindings.MirrorTaskComment(r.Context(), collectiveID, ticketID, extRef.MessageRef, req.Text)
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "comment_id": extRef.MessageRef})
}

// ---- POST /v1/tickets/{id}/close --------------------------------------------

type closeTicketRequest struct {
	Resolution string `json:"resolution"`
}

// HandleCloseTicket closes a ticket with an optional resolution note.
//
//	@Summary      Close ticket
//	@Tags         tickets
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string              true  "Ticket UUID"
//	@Param        body  body      closeTicketRequest  true  "Close payload"
//	@Success      200   {object}  map[string]string
//	@Failure      403   {object}  map[string]string
//	@Failure      404   {object}  map[string]string
//	@Router       /v1/tickets/{id}/close [post]
func (d *Deps) HandleCloseTicket(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	ticketID := r.PathValue("id")
	if _, err := uuid.Parse(ticketID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid ticket id"})
		return
	}

	var req closeTicketRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	// Closing is a write on the task (ADR-0087 §1): contribute covers it — an
	// owner-only gate would block the members doing the work.
	if _, ok := d.RequireWrite(w, r, d.NewAuthz(r.Context(), collectiveID, callerID), ticketID); !ok {
		return
	}

	_, err := d.Task.CloseTask(r.Context(), task.CloseTaskRequest{
		CollectiveID: collectiveID,
		ClosedBy:     contract.PartnerRef{PartnerID: callerID},
		ExternalRef:  contract.ExternalRef{Adapter: "tickets", ThreadRef: ticketID},
		Resolution:   req.Resolution,
	})
	if err != nil {
		d.Logger.Error("ticket close failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "close failed"})
		return
	}
	d.Bindings.MirrorTaskClose(r.Context(), collectiveID, ticketID)
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
