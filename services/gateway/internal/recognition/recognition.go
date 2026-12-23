// Package recognition serves the caller's recognition signals — Phase 3 #5
// (FR52).
//
//	GET /v1/me/recognition  → the caller's recognition-relevant counts the
//	gateway owns: onboarding level, answered questions, reviews participated /
//	resolved. The web composes these (plus published agents from the registry
//	and interactions-served from the meter) into FR52 badges.
//
// Recognition is a byproduct of existing data — this endpoint adds no new
// tracking, only reads (ADR-0041). Signals with no data source yet (multi-
// domain skills, mentorship, Builder artifacts) are intentionally absent
// rather than faked.
//
// This domain has no store of its own — it aggregates across questions,
// reviews (Tier 2, not yet extracted), and onboarding. Reviews is a narrow,
// locally-defined interface (package main's reviewStore is unexported and
// unimportable); main.go's composition root adapts it.
package recognition

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/onboarding"
	"github.com/eyelock/collective/services/gateway/internal/questions"
)

// recognitionReviewsInternalLimit bounds the internal ListReviews read used
// to compute lifetime badge counts — a defensive cap (ADR-0139 exception for
// a domain-bounded internal read), not a real pagination page size.
const recognitionReviewsInternalLimit = 10000

// Review is the narrow review shape recognition needs — just enough to
// compute participation/resolution counts, not the full ReviewThreadSummary
// (package main, reviews.go) this mirrors.
type Review struct {
	Status string
}

// Reviews is the narrow seam onto the reviews domain's ListReviews.
type Reviews interface {
	ListReviews(ctx context.Context, collectiveID, partnerID, statusFilter string, limit, offset int) ([]Review, error)
}

// Deps holds exactly the dependencies the recognition handler needs.
type Deps struct {
	Questions   questions.Store
	Reviews     Reviews
	DB          *pgxpool.Pool
	Collectives collective.Resolver
	Logger      *slog.Logger
}

// reviewStats counts a partner's review participation from the threads
// they're a participant in. Pure — unit-tested without a DB.
func reviewStats(reviews []Review) (participated, resolved int) {
	participated = len(reviews)
	for _, r := range reviews {
		if r.Status == "resolved" {
			resolved++
		}
	}
	return participated, resolved
}

// HandleRecognition returns the caller's recognition signals for the badge
// engine (FR52, ADR-0041).
//
//	@Summary      Recognition signals
//	@Description  Returns onboarding level, answered questions, and review participation counts used to compute FR52 badges.
//	@Tags         recognition
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/me/recognition [get]
func (d *Deps) HandleRecognition(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}

	answered, err := d.Questions.CountAnsweredByPartner(r.Context(), collectiveID, callerID)
	if err != nil {
		d.Logger.Error("recognition answered-count failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}

	// Recognition needs the caller's FULL review history to compute lifetime
	// badge counts, not one page — recognitionReviewsInternalLimit is a
	// defensive cap (ADR-0139 exception for a domain-bounded internal read),
	// not a real pagination page size.
	reviews, err := d.Reviews.ListReviews(r.Context(), collectiveID, callerID, "", recognitionReviewsInternalLimit, 0)
	if err != nil {
		d.Logger.Error("recognition reviews query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	participated, resolved := reviewStats(reviews)

	httpx.RespondJSON(w, http.StatusOK, map[string]any{
		"onboarding_level":     onboarding.Progress(r.Context(), d.DB, collectiveID, callerID),
		"answered_questions":   answered,
		"reviews_participated": participated,
		"reviews_resolved":     resolved,
	})
}
