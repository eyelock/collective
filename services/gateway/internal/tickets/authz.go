// authz.go — authorization for the Tickets domain (ADR-0087).
//
// The anchor decides the gate. A task is project-anchored (project_id),
// source-anchored (source_kind/source_id), or standalone (neither):
//
//	project    → project:read to see, project:contribute to write — decided by
//	             the registry (ADR-0015/0037), never local role SQL.
//	source     → party to the source collaboration, via the central party
//	             resolver's internal read (ADR-0084).
//	standalone → identity, not permission: the author or the assignee (an agent
//	             assignee admits its owner — the ADR-0074 step-in idiom).
//
// Visibility = identity ∪ anchor; mutation = anchor (a standalone task's
// anchor IS the identity pair). Checks are memoised per request so a list
// costs one registry decision per DISTINCT project and one parties read per
// DISTINCT source, not one per row.
//
// Authz and its Require*/NewAuthz entry points are exported: bindings
// (handlers_bindings.go, not moved in this slice) calls into ticket
// visibility/write gates directly, via the thin *server wrappers kept in
// package main's tickets_wrapper.go (exact original signatures — no change
// needed at handlers_bindings.go's call sites).
package tickets

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// Permission slugs checked at project scope (ADR-0045 catalog).
const (
	permProjectRead       = "project:read"
	permProjectContribute = "project:contribute"
)

// Authz memoises one request's anchor checks. Not safe for concurrent
// use — build one per request with NewAuthz.
type Authz struct {
	d            *Deps
	collectiveID string // UUID (tenant scope, ADR-0014)
	slug         string // collective slug (registry decision endpoint key)
	callerID     string
	perms        map[string]bool   // permission|scopeID → allowed
	parties      map[string]bool   // kind|id → caller is party
	agentOwners  map[string]string // agentID → owner partner
}

// NewAuthz builds a request-scoped Authz.
func (d *Deps) NewAuthz(ctx context.Context, collectiveID, callerID string) *Authz {
	return &Authz{
		d:            d,
		collectiveID: collectiveID,
		slug:         authctx.CollectiveSlug(ctx),
		callerID:     callerID,
		perms:        map[string]bool{},
		parties:      map[string]bool{},
		agentOwners:  map[string]string{},
	}
}

// hasProjectPerm asks the registry (memoised) for a project-scoped permission.
func (a *Authz) hasProjectPerm(ctx context.Context, permission, projectID string) (bool, error) {
	key := permission + "|" + projectID
	if got, ok := a.perms[key]; ok {
		return got, nil
	}
	if a.d.Perms == nil || a.callerID == "" {
		return false, nil
	}
	got, err := a.d.Perms.HasPermission(ctx, a.slug, a.callerID, permission, "project", projectID)
	if err != nil {
		return false, err
	}
	a.perms[key] = got
	return got, nil
}

// isSourceParty asks the central resolver (memoised) for party membership.
func (a *Authz) isSourceParty(ctx context.Context, kind, id string) (bool, error) {
	key := kind + "|" + id
	if got, ok := a.parties[key]; ok {
		return got, nil
	}
	if a.d.Parties == nil || a.callerID == "" {
		return false, nil
	}
	got, err := a.d.Parties.IsParty(ctx, a.collectiveID, kind, id, a.callerID)
	if err != nil {
		return false, err
	}
	a.parties[key] = got
	return got, nil
}

// isAssignee reports whether the caller is the task's assignee: the partner
// directly, or the OWNER of an assigned agent (ADR-0074 owner step-in).
func (a *Authz) isAssignee(ctx context.Context, t TicketSummary) (bool, error) {
	if t.AssigneePartner != "" && t.AssigneePartner == a.callerID {
		return true, nil
	}
	if t.AssigneeAgent == "" {
		return false, nil
	}
	owner, ok := a.agentOwners[t.AssigneeAgent]
	if !ok {
		var found bool
		var err error
		owner, found, err = a.d.Store.AgentOwner(ctx, a.collectiveID, t.AssigneeAgent)
		if err != nil {
			return false, err
		}
		if !found {
			owner = ""
		}
		a.agentOwners[t.AssigneeAgent] = owner
	}
	return owner != "" && owner == a.callerID, nil
}

// isIdentity reports author-or-assignee — the identity half of visibility, and
// the whole gate for standalone tasks.
func (a *Authz) isIdentity(ctx context.Context, t TicketSummary) (bool, error) {
	if a.callerID != "" && t.CreatedBy == a.callerID {
		return true, nil
	}
	return a.isAssignee(ctx, t)
}

// canSee = identity ∪ anchor-grant (ADR-0087 §3). For a project task the read
// right grants visibility, and so does the contribute right — the write gate
// must imply the see gate (project.member holds both; a custom contribute-only
// grant would otherwise be able to change a task it cannot GET).
func (a *Authz) canSee(ctx context.Context, t TicketSummary) (bool, error) {
	if ok, err := a.isIdentity(ctx, t); err != nil || ok {
		return ok, err
	}
	switch {
	case t.ProjectID != "":
		if ok, err := a.hasProjectPerm(ctx, permProjectRead, t.ProjectID); err != nil || ok {
			return ok, err
		}
		return a.hasProjectPerm(ctx, permProjectContribute, t.ProjectID)
	case t.SourceKind != "" && t.SourceID != "":
		return a.isSourceParty(ctx, t.SourceKind, t.SourceID)
	default:
		return false, nil
	}
}

// canWrite = the anchor's gate alone (ADR-0087 §3): the project's contribute
// right, the source's party set, or — standalone — the identity pair.
func (a *Authz) canWrite(ctx context.Context, t TicketSummary) (bool, error) {
	switch {
	case t.ProjectID != "":
		return a.hasProjectPerm(ctx, permProjectContribute, t.ProjectID)
	case t.SourceKind != "" && t.SourceID != "":
		return a.isSourceParty(ctx, t.SourceKind, t.SourceID)
	default:
		return a.isIdentity(ctx, t)
	}
}

// FilterVisible returns the subset of tickets the caller may see, preserving
// order. The memo maps make this one registry decision per distinct project
// and one parties read per distinct source across the whole list.
func (a *Authz) FilterVisible(ctx context.Context, in []TicketSummary) ([]TicketSummary, error) {
	out := make([]TicketSummary, 0, len(in))
	for _, t := range in {
		ok, err := a.canSee(ctx, t)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, t)
		}
	}
	return out, nil
}

// ticketWriteDenialReason is the per-anchor human copy for a 403 (visible but
// not writable). Permission slugs never appear in user-facing copy.
func ticketWriteDenialReason(t TicketSummary) string {
	switch {
	case t.ProjectID != "":
		return "only members of this task's project can change it"
	case t.SourceKind != "" && t.SourceID != "":
		return "only parties to this task's source collaboration can change it"
	default:
		return "only this task's author or assignee can change it"
	}
}

// RequireVisible loads a ticket and enforces visibility. An absent OR
// invisible ticket is a 404 (silent denial — never confirm existence,
// ADR-0087 §3). Returns ok=false with the response already written on denial.
func (d *Deps) RequireVisible(w http.ResponseWriter, r *http.Request, a *Authz, ticketID string) (TicketSummary, bool) {
	t, err := d.Store.GetTicket(r.Context(), a.collectiveID, ticketID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "ticket not found"})
		return TicketSummary{}, false
	}
	if err != nil {
		d.Logger.Error("ticket authz lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return TicketSummary{}, false
	}
	ok, err := a.canSee(r.Context(), t)
	if err != nil {
		d.Logger.Error("ticket visibility check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return TicketSummary{}, false
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "ticket not found"})
		return TicketSummary{}, false
	}
	return t, true
}

// RequireWrite is RequireVisible plus the anchor's write gate — a
// visible-but-unwritable ticket is a 403 with a human reason (ADR-0087 §3).
func (d *Deps) RequireWrite(w http.ResponseWriter, r *http.Request, a *Authz, ticketID string) (TicketSummary, bool) {
	t, ok := d.RequireVisible(w, r, a, ticketID)
	if !ok {
		return TicketSummary{}, false
	}
	allowed, err := a.canWrite(r.Context(), t)
	if err != nil {
		d.Logger.Error("ticket write check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return TicketSummary{}, false
	}
	if !allowed {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": ticketWriteDenialReason(t)})
		return TicketSummary{}, false
	}
	return t, true
}

// RequireCreate gates POST /v1/tickets by the anchor the new task will
// carry (ADR-0087 §1): a project anchor needs the contribute right at the
// TARGET project; a source anchor needs party membership; standalone is the
// caller's own reflexive task and needs nothing beyond authentication.
func (d *Deps) RequireCreate(w http.ResponseWriter, r *http.Request, a *Authz, projectID, sourceKind, sourceID string) bool {
	switch {
	case projectID != "":
		allowed, err := a.hasProjectPerm(r.Context(), permProjectContribute, projectID)
		if err != nil {
			d.Logger.Error("ticket create permission check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
			return false
		}
		if !allowed {
			httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only members of this project can add tasks to it"})
			return false
		}
	case sourceKind != "" && sourceID != "":
		allowed, err := a.isSourceParty(r.Context(), sourceKind, sourceID)
		if err != nil {
			d.Logger.Error("ticket create party check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
			return false
		}
		if !allowed {
			httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only parties to that collaboration can spawn tasks from it"})
			return false
		}
	}
	return true
}
