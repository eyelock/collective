package interactions

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
)

// PartyChecker mirrors partyclient.Checker's IsParty method — declared
// locally per ADR-0176's duck-typing rule so this package doesn't have to
// import internal/partyclient just for one method. Satisfied structurally by
// *partyclient.Client with no change on its side.
type PartyChecker interface {
	IsParty(ctx context.Context, collectiveID, contextKind, contextID, partnerID string) (bool, error)
}

// Deps holds exactly the dependencies the interactions handlers need.
type Deps struct {
	Store       Store
	Parties     PartyChecker
	Collectives collective.Resolver
	Logger      *slog.Logger
}

// HandleMyInteractions returns the caller's recent agent-handled asks — the
// ones their agent answered (as owner) and the ones they asked (as asker).
//
//	@Summary      My interactions
//	@Description  Returns recent assistant-level interactions where the caller was either the asker or the agent owner (ADR-0074).
//	@Tags         interactions
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/me/interactions [get]
func (d *Deps) HandleMyInteractions(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	// Fetch one row past the requested page so hasMore below reflects the
	// real total instead of a query-time cap (ADR-0139) — this endpoint
	// previously hardcoded LIMIT 20 in the store and silently dropped rows
	// past it with no Link header signaling more existed.
	list, err := d.Store.ListAssistantForPartner(r.Context(), collectiveID, callerID, offset+limit+1)
	if err != nil {
		d.Logger.Error("me-interactions query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	if offset > 0 {
		if offset >= len(list) {
			list = list[:0]
		} else {
			list = list[offset:]
		}
	}
	hasMore := len(list) > limit
	if hasMore {
		list = list[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	httpx.RespondJSON(w, http.StatusOK, list)
}

// HandleGetInteraction returns one agent-handled ask if the caller is the
// owner or the asker. A non-party gets 404 — denial is indistinguishable
// from non-existence (NFR10), so the read can't be used to probe who asked
// whom.
//
//	@Summary      Get interaction
//	@Tags         interactions
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Interaction UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/interactions/{id} [get]
func (d *Deps) HandleGetInteraction(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid interaction id"})
		return
	}
	results, err := d.Store.GetAssistantInteraction(r.Context(), collectiveID, id)
	if err != nil {
		d.Logger.Error("get-interaction query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	if len(results) == 0 {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "interaction not found"})
		return
	}
	v := results[0]
	// Party guard via the central resolver (ADR-0084/0089) — an ask is a
	// `collaboration` keyed by its outbox id. NFR10: a non-party sees the same
	// 404 as a non-existent interaction.
	isParty, err := d.Parties.IsParty(r.Context(), collectiveID, "collaboration", id, callerID)
	if err != nil {
		d.Logger.Error("get-interaction party check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return
	}
	if !isParty {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "interaction not found"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, v)
}

// HandleGetConversation returns the turns of one ask conversation (ADR-0078).
//
//	@Summary      Get conversation
//	@Description  Returns all turns of a multi-turn ask conversation, oldest first. The caller must be a party to any turn.
//	@Tags         interactions
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Conversation UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/conversations/{id} [get]
func (d *Deps) HandleGetConversation(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid conversation id"})
		return
	}
	turns, err := d.Store.ListAssistantForConversation(r.Context(), collectiveID, id)
	if err != nil {
		d.Logger.Error("get-conversation query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	// Party guard via the central resolver (ADR-0084/0089): a conversation is
	// always one (asker, owner) pair across its turns, so membership of the
	// FIRST turn's collaboration is whole-conversation membership (the resolver
	// has no conversation kind — each turn is a collaboration keyed by its
	// outbox id). No turns at all → the same 404 as a non-party (NFR10).
	party := false
	if len(turns) > 0 {
		var err error
		party, err = d.Parties.IsParty(r.Context(), collectiveID, "collaboration", turns[0].ID, callerID)
		if err != nil {
			d.Logger.Error("get-conversation party check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
			return
		}
	}
	if !party {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "conversation not found"})
		return
	}
	title := ""
	if len(turns) > 0 {
		title = turns[0].Question
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{
		"conversation_id": id,
		"title":           title,
		"turns":           turns,
	})
}
