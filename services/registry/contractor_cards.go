// Contractor cards (ADR-0077) — a Partner's curated rolodex (FR6/FR8). A card
// is a contact reference, not a platform user: it carries no identity and no
// ACLs. Plain CRUD gated by network:manage @ workspace; a card grants nothing.
// Bringing a card on board (mint an Associate from it) lives in invitations.go.
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
)

// GET /v1/workspaces/{slug}/cards — the Partner's rolodex. Paginated
// (#600, ADR-0139) for consistency with #598/#599, even though a card
// rolodex is a small, hand-curated list in practice (live data tops out at a
// handful per owner) — see the issue for the "is this actually urgent"
// discussion.
func (s *server) handleListCards(w http.ResponseWriter, r *http.Request) {
	cid, _, owner, ok := s.requireCardManage(w, r)
	if !ok {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.cards.ListCards(r.Context(), cid, owner, limit+1, offset)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	if total, cerr := s.cards.CountCards(r.Context(), cid, owner); cerr != nil {
		s.logger.Error("count cards failed", "err", cerr, "collective", cid, "owner", owner)
	} else {
		httpx.SetTotalCount(w, total)
	}
	respondJSON(w, http.StatusOK, out)
}

type cardRequest struct {
	Name       string   `json:"name"`
	Skills     []string `json:"skills"`
	Contact    string   `json:"contact"`
	Annotation string   `json:"annotation"`
}

// POST /v1/workspaces/{slug}/cards — add a rolodex entry.
func (s *server) handleCreateCard(w http.ResponseWriter, r *http.Request) {
	cid, _, owner, ok := s.requireCardManage(w, r)
	if !ok {
		return
	}
	in, ok := decodeCard(w, r)
	if !ok {
		return
	}
	id, err := s.cards.CreateCard(r.Context(), cid, owner, in)
	if err != nil {
		s.logger.Error("create card failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("create failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "card_id": id})
}

// PATCH /v1/cards/{id} — edit a card. Owner-gated via the card's owner workspace.
func (s *server) handleUpdateCard(w http.ResponseWriter, r *http.Request) {
	cid, c, ok := s.requireCard(w, r)
	if !ok {
		return
	}
	in, ok := decodeCard(w, r)
	if !ok {
		return
	}
	if err := s.cards.UpdateCard(r.Context(), cid, c.ID, in); err != nil {
		s.logger.Error("update card failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("update failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /v1/cards/{id} — remove a card from the rolodex.
func (s *server) handleDeleteCard(w http.ResponseWriter, r *http.Request) {
	cid, c, ok := s.requireCard(w, r)
	if !ok {
		return
	}
	n, err := s.cards.DeleteCard(r.Context(), cid, c.ID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("delete failed"))
		return
	}
	if n == 0 {
		respondJSON(w, http.StatusNotFound, errBody("card not found"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// decodeCard decodes + validates a card body, writing a 400 on failure.
func decodeCard(w http.ResponseWriter, r *http.Request) (cardInput, bool) {
	var req cardRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return cardInput{}, false
	}
	in, err := validateCard(req.Name, req.Skills, req.Contact, req.Annotation)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return cardInput{}, false
	}
	return in, true
}

// requireCardManage resolves collective + caller + the caller's own workspace,
// requires network:manage on it, and returns the introducing Partner (the
// workspace owner — so a co_admin's card lands in the Partner's rolodex,
// matching the network-edge attribution rule).
func (s *server) requireCardManage(w http.ResponseWriter, r *http.Request) (cid, caller, owner string, ok bool) {
	cid = s.requireCollective(w, r)
	if cid == "" {
		return "", "", "", false
	}
	caller = s.requireCaller(w, r)
	if caller == "" {
		return "", "", "", false
	}
	wsID := s.resolveWorkspaceOrNotFound(w, r, cid, r.PathValue("slug"))
	if wsID == "" {
		return "", "", "", false
	}
	if !s.requirePermission(w, r, cid, caller, "network:manage", "workspace", wsID) {
		return "", "", "", false
	}
	owner, err := s.network.WorkspaceOwner(r.Context(), wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("owner lookup failed"))
		return "", "", "", false
	}
	return cid, caller, owner, true
}

// requireCard loads a card (scoped by collective) and requires network:manage on
// its owner's workspace — the same authority a card-addressed mutation needs.
func (s *server) requireCard(w http.ResponseWriter, r *http.Request) (cid string, c card, ok bool) {
	cid = s.requireCollective(w, r)
	if cid == "" {
		return "", card{}, false
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return "", card{}, false
	}
	c, err := s.cards.CardByID(r.Context(), cid, r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("card not found"))
		return "", card{}, false
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return "", card{}, false
	}
	wsID, err := s.network.OwnerWorkspace(r.Context(), c.OwnerID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("workspace lookup failed"))
		return "", card{}, false
	}
	if !s.requirePermission(w, r, cid, caller, "network:manage", "workspace", wsID) {
		return "", card{}, false
	}
	return cid, c, true
}
