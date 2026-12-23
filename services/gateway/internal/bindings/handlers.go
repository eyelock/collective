// handlers.go — binding CRUD for discussion_bindings and task_bindings.
//
// Routes:
//
//	GET    /v1/forums/{id}/bindings          — forum-level bindings
//	POST   /v1/forums/{id}/bindings          — create forum binding
//	GET    /v1/discussions/{id}/bindings     — discussion-level bindings
//	POST   /v1/discussions/{id}/bindings     — create discussion binding
//	DELETE /v1/bindings/discussion/{id}      — remove a discussion binding
//	GET    /v1/tickets/{id}/bindings         — task bindings
//	POST   /v1/tickets/{id}/bindings         — create task binding
//	DELETE /v1/bindings/ticket/{id}          — remove a ticket binding
package bindings

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
)

type createBindingRequest struct {
	AdapterType          string  `json:"adapter_type"`
	ExternalRef          string  `json:"external_ref"`
	IsPrimary            bool    `json:"is_primary"`
	PartnerIntegrationID *string `json:"partner_integration_id,omitempty"`
	ContainerID          *string `json:"container_id,omitempty"`
	ContainerProvisioned bool    `json:"container_provisioned,omitempty"`
}

// bindingDeepLink builds the external URL for a binding from its adapter type
// and external_ref. slackWorkspaceURL (the collective's stored Slack workspace
// web base, e.g. "https://acme.slack.com") yields correct channel/message
// archive links; when it's unknown we fall back to Slack's workspace-agnostic
// app_redirect (channel only). Returns "" when no sensible link exists.
func bindingDeepLink(adapterType, externalRef, slackWorkspaceURL string) string {
	if externalRef == "" {
		return ""
	}
	switch adapterType {
	case "slack":
		channel, ts, hasTS := strings.Cut(externalRef, ":")
		if slackWorkspaceURL != "" {
			u := strings.TrimRight(slackWorkspaceURL, "/") + "/archives/" + channel
			if hasTS && ts != "" {
				// Slack message permalink: ts with the dot removed, prefixed "p".
				u += "/p" + strings.ReplaceAll(ts, ".", "")
			}
			return u
		}
		return "https://slack.com/app_redirect?channel=" + url.QueryEscape(channel)
	case "github-issues":
		// owner/repo/number → https://github.com/owner/repo/issues/number
		if parts := strings.Split(externalRef, "/"); len(parts) == 3 {
			return "https://github.com/" + parts[0] + "/" + parts[1] + "/issues/" + parts[2]
		}
		return ""
	case "email":
		return "mailto:" + externalRef
	default:
		return ""
	}
}

// slackWorkspaceURL returns the workspace web base captured (via auth.test at
// save time) on the binding's OWN integration instance — each instance can
// point at a different Slack workspace (ADR-0086). "" → app_redirect fallback.
func (d *Deps) slackWorkspaceURL(ctx context.Context, partnerIntegrationID *string) string {
	if d.Integrations == nil || partnerIntegrationID == nil || *partnerIntegrationID == "" {
		return ""
	}
	creds, err := d.Integrations.GetPartnerIntegrationCreds(ctx, *partnerIntegrationID)
	if err != nil {
		return ""
	}
	return creds["workspace_url"]
}

// enrichDiscussionDeepLinks sets DeepLink on each binding, resolving the Slack
// workspace from each binding's own instance.
func (d *Deps) enrichDiscussionDeepLinks(ctx context.Context, collectiveID string, bindings []DiscussionBinding) {
	_ = collectiveID
	for i := range bindings {
		ws := ""
		if bindings[i].AdapterType == "slack" {
			ws = d.slackWorkspaceURL(ctx, bindings[i].PartnerIntegrationID)
		}
		bindings[i].DeepLink = bindingDeepLink(bindings[i].AdapterType, bindings[i].ExternalRef, ws)
	}
}

// enrichTaskDeepLinks is enrichDiscussionDeepLinks for task bindings.
func (d *Deps) enrichTaskDeepLinks(ctx context.Context, collectiveID string, bindings []TaskBinding) {
	_ = collectiveID
	for i := range bindings {
		ws := ""
		if bindings[i].AdapterType == "slack" {
			ws = d.slackWorkspaceURL(ctx, bindings[i].PartnerIntegrationID)
		}
		bindings[i].DeepLink = bindingDeepLink(bindings[i].AdapterType, bindings[i].ExternalRef, ws)
	}
}

// requireMatchingKind refuses an integration of another kind than the
// binding's adapter.
func requireMatchingKind(w http.ResponseWriter, kind, adapterType string) bool {
	if kind == adapterKinds[adapterType] {
		return true
	}
	httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "the integration's kind does not match adapter_type"})
	return false
}

// isAlreadyBound reports a unique violation: the external_ref is bound elsewhere.
func isAlreadyBound(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// ---- Discussion bindings ----------------------------------------------------

// HandleListForumBindings returns external bindings for a forum.
//
//	@Summary      List forum bindings
//	@Tags         bindings
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Forum UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/forums/{id}/bindings [get]
func (d *Deps) HandleListForumBindings(w http.ResponseWriter, r *http.Request) {
	d.listDiscussionBindings(w, r, "forum", r.PathValue("id"))
}

// HandleListDiscussionBindings returns external bindings for a discussion.
//
//	@Summary      List discussion bindings
//	@Tags         bindings
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Discussion UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/discussions/{id}/bindings [get]
func (d *Deps) HandleListDiscussionBindings(w http.ResponseWriter, r *http.Request) {
	d.listDiscussionBindings(w, r, "discussion", r.PathValue("id"))
}

func (d *Deps) listDiscussionBindings(w http.ResponseWriter, r *http.Request, scopeType, scopeID string) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	if _, err := uuid.Parse(scopeID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid id"})
		return
	}
	binds, err := d.Store.ListDiscussionBindings(r.Context(), collectiveID, scopeType, scopeID)
	if err != nil {
		d.Logger.Error("list discussion bindings failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	d.enrichDiscussionDeepLinks(r.Context(), collectiveID, binds)
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"bindings": binds})
}

// HandleCreateForumBinding creates an external binding for a forum.
//
//	@Summary      Create forum binding
//	@Tags         bindings
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string                true  "Forum UUID"
//	@Param        body  body      createBindingRequest  true  "Binding payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      403   {object}  map[string]string
//	@Router       /v1/forums/{id}/bindings [post]
func (d *Deps) HandleCreateForumBinding(w http.ResponseWriter, r *http.Request) {
	d.createDiscussionBinding(w, r, "forum", r.PathValue("id"))
}

// HandleCreateDiscussionBinding creates an external binding for a discussion.
//
//	@Summary      Create discussion binding
//	@Tags         bindings
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string                true  "Discussion UUID"
//	@Param        body  body      createBindingRequest  true  "Binding payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      403   {object}  map[string]string
//	@Router       /v1/discussions/{id}/bindings [post]
func (d *Deps) HandleCreateDiscussionBinding(w http.ResponseWriter, r *http.Request) {
	d.createDiscussionBinding(w, r, "discussion", r.PathValue("id"))
}

// ForumBindingAuthz resolves the caller's authority over a forum/discussion
// scope, pure RBAC via the registry (ADR-0015/0037): owns = channel:manage at
// the forum's OWN scope (the channel.owner role minted with the forum);
// manage = owns OR channel:manage at collective scope (admins). Everyone can
// SEE bindings; changing them takes the permission (dogfood 2026-06-06: Noor
// could remove Kai's forum binding).
//
// Exported: forums (internal/forums' forumsBindingsAdapter, via package
// main's forumBindingAuthz thin forwarding wrapper) calls this directly for
// its own binding-scope authz.
func (d *Deps) ForumBindingAuthz(ctx context.Context, collectiveID, scopeType, scopeID, callerID string) (owns, manage bool, err error) {
	if callerID == "" || d.Perms == nil {
		return false, false, nil
	}
	forumID := scopeID
	if scopeType == "discussion" {
		disc, err := d.Forums.GetDiscussion(ctx, collectiveID, scopeID)
		if err != nil {
			return false, false, err
		}
		forumID = disc.ForumID
	}
	slug := authctx.CollectiveSlug(ctx)
	owns, err = d.Perms.HasPermission(ctx, slug, callerID, "channel:manage", "channel", forumID)
	if err != nil || owns {
		return owns, owns, err
	}
	manage, err = d.Perms.HasPermission(ctx, slug, callerID, "channel:manage", "collective", collectiveID)
	return false, manage, err
}

// canManageDiscussionScope is ForumBindingAuthz's manage flag (delete + hints).
func (d *Deps) canManageDiscussionScope(ctx context.Context, collectiveID, scopeType, scopeID, callerID string) (bool, error) {
	_, manage, err := d.ForumBindingAuthz(ctx, collectiveID, scopeType, scopeID, callerID)
	return manage, err
}

// requireManageDiscussionScope wraps canManageDiscussionScope with the 403.
func (d *Deps) requireManageDiscussionScope(w http.ResponseWriter, r *http.Request, collectiveID, scopeType, scopeID string) bool {
	ok, err := d.canManageDiscussionScope(r.Context(), collectiveID, scopeType, scopeID, authctx.PartnerID(r.Context()))
	if err != nil {
		d.Logger.Error("binding manage check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return false
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only the forum's owner or a collective admin can change these bindings"})
		return false
	}
	return true
}

func (d *Deps) createDiscussionBinding(w http.ResponseWriter, r *http.Request, scopeType, scopeID string) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	if _, err := uuid.Parse(scopeID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid id"})
		return
	}
	if !d.requireManageDiscussionScope(w, r, collectiveID, scopeType, scopeID) {
		return
	}
	var req createBindingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	req.AdapterType = strings.TrimSpace(req.AdapterType)
	req.ExternalRef = strings.TrimSpace(req.ExternalRef)
	if req.AdapterType == "" || req.ExternalRef == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "adapter_type and external_ref are required"})
		return
	}
	if adapterKinds[req.AdapterType] == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "unknown adapter_type"})
		return
	}
	if req.PartnerIntegrationID == nil || *req.PartnerIntegrationID == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "partner_integration_id is required"})
		return
	}
	// The lender rule (ADR-0086, tightened by ADR-0091): a binding must never
	// depend on credentials its resource-owner can't control. A partner-owned
	// instance binds only when the caller owns BOTH the instance and the
	// forum; a collective-owned instance is wielded only by a collective
	// admin (integration:manage) — members ask an admin to connect it.
	head, found, err := d.Integrations.IntegrationHead(r.Context(), collectiveID, *req.PartnerIntegrationID)
	if err != nil {
		d.Logger.Error("integration owner lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if !found {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "unknown integration"})
		return
	}
	if head.OwnerScope == integrations.OwnerScopeCollective {
		if !d.IntegrationAuthz.RequireIntegrationManage(w, r, collectiveID, authctx.PartnerID(r.Context()), "only a collective admin can bind a collective-owned integration") {
			return
		}
	} else {
		if head.PartnerID != authctx.PartnerID(r.Context()) {
			httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "you can only bind integrations you registered"})
			return
		}
		owns, _, err := d.ForumBindingAuthz(r.Context(), collectiveID, scopeType, scopeID, authctx.PartnerID(r.Context()))
		if err != nil {
			d.Logger.Error("binding authz failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
			return
		}
		if !owns {
			httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "on another member's forum, ask a collective admin to connect a collective-level integration"})
			return
		}
	}
	if !requireMatchingKind(w, head.Kind, req.AdapterType) {
		return
	}
	id, err := d.Store.CreateDiscussionBinding(r.Context(), collectiveID, scopeType, scopeID, req.AdapterType, req.ExternalRef, req.IsPrimary, req.PartnerIntegrationID, req.ContainerID, req.ContainerProvisioned)
	if isAlreadyBound(err) {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "this external_ref is already bound"})
		return
	}
	if err != nil {
		d.Logger.Error("create discussion binding failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "id": id})
}

// HandleDeleteDiscussionBinding removes a discussion binding.
//
//	@Summary      Delete discussion binding
//	@Tags         bindings
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Binding UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      403  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/bindings/discussion/{id} [delete]
func (d *Deps) HandleDeleteDiscussionBinding(w http.ResponseWriter, r *http.Request) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	bindingID := r.PathValue("id")
	if _, err := uuid.Parse(bindingID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid binding id"})
		return
	}
	scopeType, scopeID, found, err := d.Store.DiscussionBindingScope(r.Context(), collectiveID, bindingID)
	if err != nil {
		d.Logger.Error("binding scope lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if !found {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "binding not found"})
		return
	}
	if !d.requireManageDiscussionScope(w, r, collectiveID, scopeType, scopeID) {
		return
	}
	if err := d.Store.DeleteDiscussionBinding(r.Context(), collectiveID, bindingID); err != nil {
		d.Logger.Error("delete discussion binding failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- Task bindings ----------------------------------------------------------

// HandleListTaskBindings returns external bindings for a ticket.
//
//	@Summary      List ticket bindings
//	@Tags         bindings
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Ticket UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/tickets/{id}/bindings [get]
func (d *Deps) HandleListTaskBindings(w http.ResponseWriter, r *http.Request) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	ticketID := r.PathValue("id")
	if _, err := uuid.Parse(ticketID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid ticket id"})
		return
	}
	// Reading a ticket's bindings takes ticket visibility (ADR-0087 §5).
	authz := d.TicketAuthz.NewAuthz(r.Context(), collectiveID, authctx.PartnerID(r.Context()))
	if _, ok := d.TicketAuthz.RequireVisible(w, r, authz, ticketID); !ok {
		return
	}
	binds, err := d.Store.ListTaskBindings(r.Context(), collectiveID, ticketID)
	if err != nil {
		d.Logger.Error("list task bindings failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	d.enrichTaskDeepLinks(r.Context(), collectiveID, binds)
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"bindings": binds})
}

// HandleCreateTaskBinding creates an external binding for a ticket.
//
//	@Summary      Create ticket binding
//	@Tags         bindings
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string                true  "Ticket UUID"
//	@Param        body  body      createBindingRequest  true  "Binding payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      403   {object}  map[string]string
//	@Router       /v1/tickets/{id}/bindings [post]
func (d *Deps) HandleCreateTaskBinding(w http.ResponseWriter, r *http.Request) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	ticketID := r.PathValue("id")
	if _, err := uuid.Parse(ticketID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid ticket id"})
		return
	}
	var req createBindingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	req.AdapterType = strings.TrimSpace(req.AdapterType)
	req.ExternalRef = strings.TrimSpace(req.ExternalRef)
	if req.AdapterType == "" || req.ExternalRef == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "adapter_type and external_ref are required"})
		return
	}
	if adapterKinds[req.AdapterType] == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "unknown adapter_type"})
		return
	}
	if req.PartnerIntegrationID == nil || *req.PartnerIntegrationID == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "partner_integration_id is required"})
		return
	}
	// Binding changes how the ticket is mirrored — it IS a write to the ticket
	// (ADR-0087 §5), gated by the same anchor check as update.
	authz := d.TicketAuthz.NewAuthz(r.Context(), collectiveID, authctx.PartnerID(r.Context()))
	if _, ok := d.TicketAuthz.RequireWrite(w, r, authz, ticketID); !ok {
		return
	}
	// The lender rule (ADR-0086, tightened by ADR-0091): a binding must never
	// depend on credentials its resource-writer can't control. A partner-owned
	// instance binds only when the caller owns it; a collective-owned instance
	// is wielded only by a collective admin (integration:manage).
	head, found, err := d.Integrations.IntegrationHead(r.Context(), collectiveID, *req.PartnerIntegrationID)
	if err != nil {
		d.Logger.Error("integration owner lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if !found {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "unknown integration"})
		return
	}
	if head.OwnerScope == integrations.OwnerScopeCollective {
		if !d.IntegrationAuthz.RequireIntegrationManage(w, r, collectiveID, authctx.PartnerID(r.Context()), "only a collective admin can bind a collective-owned integration") {
			return
		}
	} else if head.PartnerID != authctx.PartnerID(r.Context()) {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "you can only bind integrations you registered"})
		return
	}
	if !requireMatchingKind(w, head.Kind, req.AdapterType) {
		return
	}
	// ADR-0072: binding requires lifecycle='ticket'. Auto-promote a draft before
	// the bind (binding is the commitment that turns a draft into a real ticket).
	if err := d.ensureTicketPromotedForBinding(r.Context(), collectiveID, ticketID); err != nil {
		d.Logger.Error("auto-promote before bind failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	id, err := d.Store.CreateTaskBinding(r.Context(), collectiveID, ticketID, req.AdapterType, req.ExternalRef, req.IsPrimary, req.PartnerIntegrationID, req.ContainerID, req.ContainerProvisioned)
	if isAlreadyBound(err) {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "this external_ref is already bound"})
		return
	}
	if err != nil {
		d.Logger.Error("create task binding failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "id": id})
}

// HandleDeleteTaskBinding removes a ticket binding.
//
//	@Summary      Delete ticket binding
//	@Tags         bindings
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Binding UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      403  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/bindings/ticket/{id} [delete]
func (d *Deps) HandleDeleteTaskBinding(w http.ResponseWriter, r *http.Request) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	bindingID := r.PathValue("id")
	if _, err := uuid.Parse(bindingID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid binding id"})
		return
	}
	// Unbinding is a write to the bound ticket (ADR-0087 §5).
	ticketID, found, err := d.Store.TaskBindingTicket(r.Context(), collectiveID, bindingID)
	if err != nil {
		d.Logger.Error("task binding lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if !found {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "binding not found"})
		return
	}
	authz := d.TicketAuthz.NewAuthz(r.Context(), collectiveID, authctx.PartnerID(r.Context()))
	if _, ok := d.TicketAuthz.RequireWrite(w, r, authz, ticketID); !ok {
		return
	}
	if err := d.Store.DeleteTaskBinding(r.Context(), collectiveID, bindingID); err != nil {
		d.Logger.Error("delete task binding failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
