// handlers_questions.go — the /v1/inbox aggregator only. The rest of the
// question surface (submission, get, answer, agent-activity) moved to
// internal/questions (ADR-0176 Tier 1); handleInbox stays here since it
// aggregates questions + reviews + consultancy in one response, and reviews /
// consultancy haven't moved yet.
package main

import (
	"net/http"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// handleInbox returns things-that-need-the-caller's-attention: open questions
// (caller as target), open review threads, and consultancy proposals/engagements.
//
//	@Summary      Caller inbox
//	@Description  Returns open questions (caller as target), open review threads, and consultancy proposals awaiting action.
//	@Tags         inbox
//	@Produce      json
//	@Security     BearerAuth
//	@Param        include  query     string  false  "Pass 'all' to add open items the caller opened"
//	@Success      200      {object}  map[string]interface{}
//	@Router       /v1/inbox [get]
func (s *server) handleInbox(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}

	includeAll := r.URL.Query().Get("include") == "all"
	questions, err := s.questions.ListInboxQuestions(r.Context(), collectiveID, callerID, includeAll)
	if err != nil {
		s.logger.Error("inbox question query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}

	reviews, err := s.reviews.ListInboxReviews(r.Context(), collectiveID, callerID, includeAll)
	if err != nil {
		s.logger.Error("inbox review query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}

	consultancy, err := s.consultancy.ListInboxConsultancy(r.Context(), collectiveID, callerID, includeAll)
	if err != nil {
		s.logger.Error("inbox consultancy query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}

	httpx.RespondJSON(w, http.StatusOK, map[string]any{
		"caller":      callerID,
		"questions":   questions,
		"reviews":     reviews,
		"consultancy": consultancy,
	})
}
