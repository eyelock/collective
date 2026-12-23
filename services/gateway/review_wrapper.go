// review_wrapper.go — composition-root glue for internal/review (ADR-0179
// Tier 2 slice 7). Kept as thin forwarding wrappers, built fresh per call
// from *server's own fields, so the /v1/interactions dispatch switch
// (handleInteract, main.go), the inbound-dispatch review-turn write
// (internal_dispatch.go), and the transitions/visibility cross-domain test
// files (which construct a raw *server and call these directly) needed no
// further changes. Mirrors consultancy_wrapper.go's identical shape.
package main

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/review"
)

// reviewSupersessionAdapter is the narrow seam onto the transitions domain's
// supersession check — kept out-of-package regardless of whether transitions
// itself has moved yet (another parallel slice of this same ADR-0179 sweep).
type reviewSupersessionAdapter struct{ srv *server }

func (a reviewSupersessionAdapter) RungSupersededError(ctx context.Context, collectiveID, kind, id string) (bool, string, error) {
	return a.srv.rungSupersededError(ctx, collectiveID, kind, id)
}

func (s *server) reviewDeps() *review.Deps {
	return &review.Deps{
		Store:        s.reviews,
		Interactions: s.interactions,
		Parties:      s.parties,
		Visibility:   s.visibility,
		Collectives:  s.collectives,
		Supersession: reviewSupersessionAdapter{srv: s},
		Logger:       s.logger,
	}
}

func (s *server) handleReviewInteraction(
	ctx context.Context,
	w http.ResponseWriter,
	collectiveID string,
	ar *registryAccessResponse,
	callerID string,
	req apitypes.InteractRequest,
) {
	agent := review.Agent{ID: ar.Agent.ID, Name: ar.Agent.Name, OwnerPartner: ar.Agent.OwnerPartner}
	s.reviewDeps().HandleReviewInteraction(ctx, w, collectiveID, agent, callerID, req)
}

// postTurnCore is called directly by internal_dispatch.go (ADR-0038 inbound
// dispatch) — built before review/consultancy were extracted, still the
// gateway side of the notifier's email/Slack reply round-trip.
func (s *server) postTurnCore(ctx context.Context, collectiveID, callerID, threadID, expectedAgentID, agentName, text string, requestPayload json.RawMessage) (string, string, int, string) {
	return s.reviewDeps().PostTurnCore(ctx, collectiveID, callerID, threadID, expectedAgentID, agentName, text, requestPayload)
}

func (s *server) handleResolveReview(w http.ResponseWriter, r *http.Request) {
	s.reviewDeps().HandleResolveReview(w, r)
}

func (s *server) handleListReviews(w http.ResponseWriter, r *http.Request) {
	s.reviewDeps().HandleListReviews(w, r)
}

func (s *server) handleGetReview(w http.ResponseWriter, r *http.Request) {
	s.reviewDeps().HandleGetReview(w, r)
}

func (s *server) handleConsultancyIntent(w http.ResponseWriter, r *http.Request) {
	s.reviewDeps().HandleConsultancyIntent(w, r)
}
