// Interaction-history deletion requests (FR76, ADR-0057).
//
//	POST /v1/partners/{username}/deletion-requests — submit a deletion request (self only)
//	GET  /v1/partners/{username}/deletion-requests — list your own requests
//
// Processing runs in a background goroutine (see runDeletionWorker). The
// worker polls ClaimPending, performs the hard deletes inside a transaction,
// then marks completed or failed.
package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

// POST /v1/partners/{username}/deletion-requests
func (s *server) handleCreateDeletionRequest(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	partnerID, err := s.resolvePartnerByUsername(r.Context(), cid, r.PathValue("username"))
	if err != nil {
		respondJSON(w, http.StatusNotFound, errBody("partner not found in this collective"))
		return
	}
	if partnerID != caller {
		respondJSON(w, http.StatusForbidden, errBody("you can only request deletion of your own data"))
		return
	}
	var req struct {
		Scope string `json:"scope"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Scope == "" {
		req.Scope = "interaction_history"
	}
	if req.Scope != "interaction_history" {
		respondJSON(w, http.StatusBadRequest, errBody("scope must be interaction_history"))
		return
	}
	id, err := s.deletions.Create(r.Context(), cid, caller, req.Scope)
	if err != nil {
		s.logger.Error("create deletion request failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("create failed"))
		return
	}
	respondJSON(w, http.StatusAccepted, map[string]string{"id": id, "status": "pending"})
}

// GET /v1/partners/{username}/deletion-requests
func (s *server) handleListDeletionRequests(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	partnerID, err := s.resolvePartnerByUsername(r.Context(), cid, r.PathValue("username"))
	if err != nil {
		respondJSON(w, http.StatusNotFound, errBody("partner not found in this collective"))
		return
	}
	if partnerID != caller {
		respondJSON(w, http.StatusForbidden, errBody("you can only view your own deletion requests"))
		return
	}
	reqs, err := s.deletions.List(r.Context(), cid, caller)
	if err != nil {
		s.logger.Error("list deletion requests failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"requests": reqs})
}

// runDeletionWorker polls for pending deletion requests and processes them.
// Runs as a background goroutine; terminates when ctx is cancelled.
func runDeletionWorker(ctx context.Context, store deletionStore, logger *slog.Logger) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			processPendingDeletion(ctx, store, logger)
		}
	}
}

// processPendingDeletion claims one pending request and runs the erasure
// transaction (store.Purge — the FR76 cascade lives there), then records the
// receipt or the failure.
func processPendingDeletion(ctx context.Context, store deletionStore, logger *slog.Logger) {
	id, cid, partnerID, err := store.ClaimPending(ctx)
	if err != nil {
		if err != pgx.ErrNoRows {
			logger.Error("claim pending deletion failed", "err", err)
		}
		return
	}

	interactionCount, err := store.Purge(ctx, cid, partnerID)
	if err != nil {
		_ = store.MarkFailed(ctx, id, err.Error())
		return
	}

	if err := store.MarkCompleted(ctx, id, interactionCount); err != nil {
		logger.Error("mark completed failed", "err", err, "request_id", id)
	}
	logger.Info("deletion request processed", "request_id", id, "deleted_interactions", interactionCount)
}
