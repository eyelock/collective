// Partner ↔ member messaging (FR78) — a thin thread scoped to the
// network_membership edge. Either party may read/post; nobody else can (the
// participant rule, ADR-0044). Not the agent-anchored review threads — this is
// person-to-person, delivered via the notifier off the message.posted event.
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
)

// GET /v1/network/{edge_id}/messages
func (s *server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	_, _, edge, ok := s.requireEdgeParticipant(w, r)
	if !ok {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.messages.ListMessages(r.Context(), edge.ID, limit+1, offset)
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
	respondJSON(w, http.StatusOK, out)
}

type postMessageRequest struct {
	Body string `json:"body"`
}

// POST /v1/network/{edge_id}/messages
func (s *server) handlePostMessage(w http.ResponseWriter, r *http.Request) {
	cid, caller, edge, ok := s.requireEdgeParticipant(w, r)
	if !ok {
		return
	}
	var req postMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	body, err := validateMessageBody(req.Body)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	// The recipient is whichever party the author is not.
	recipient := edge.MemberID
	if caller == edge.MemberID {
		recipient = edge.IntroducerID
	}
	id, err := s.messages.PostMessage(r.Context(), cid, edge.ID, caller, recipient, body)
	if err != nil {
		s.logger.Error("post message failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("post failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "message_id": id})
}

// requireEdgeParticipant resolves collective + caller, loads the edge (scoped by
// collective), and admits only the two parties on it (FR78) — no permission
// slug, just participation.
func (s *server) requireEdgeParticipant(w http.ResponseWriter, r *http.Request) (cid, caller string, edge networkEdge, ok bool) {
	cid = s.requireCollective(w, r)
	if cid == "" {
		return "", "", networkEdge{}, false
	}
	caller = s.requireCaller(w, r)
	if caller == "" {
		return "", "", networkEdge{}, false
	}
	edge, err := s.network.EdgeByID(r.Context(), cid, r.PathValue("edge_id"))
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("network membership not found"))
		return "", "", networkEdge{}, false
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return "", "", networkEdge{}, false
	}
	if !isEdgeParticipant(edge, caller) {
		respondJSON(w, http.StatusForbidden, errBody("only the parties on this relationship can message"))
		return "", "", networkEdge{}, false
	}
	return cid, caller, edge, true
}
