// consultancy_wrapper.go — composition-root glue for internal/consultancy
// (ADR-0176 Tier 1). Kept as thin forwarding wrappers, built fresh per call
// from *server's own fields, so the /v1/interactions dispatch switch
// (handleInteract, main.go) and the transitions/visibility cross-domain test
// files (which construct a raw *server and call these directly) needed no
// further changes.
package main

import (
	"context"
	"net/http"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/consultancy"
)

// consultancySupersessionAdapter is the narrow seam onto the transitions
// domain's supersession check and free→paid graduation recording — kept
// out-of-package regardless of whether transitions itself has moved yet
// (another parallel slice of this same ADR-0176 sweep).
type consultancySupersessionAdapter struct{ srv *server }

func (a consultancySupersessionAdapter) RungSupersededError(ctx context.Context, collectiveID, kind, id string) (bool, string, error) {
	return a.srv.rungSupersededError(ctx, collectiveID, kind, id)
}

func (a consultancySupersessionAdapter) CountEdge(ctx context.Context, collectiveID, fromKind, fromID, toKind, toID, dial string) (int, error) {
	return a.srv.transitions.CountEdge(ctx, collectiveID, fromKind, fromID, toKind, toID, dial)
}

func (a consultancySupersessionAdapter) InsertTransition(ctx context.Context, t consultancy.GraduationEdge) error {
	return a.srv.transitions.Insert(ctx, transitionInsert{
		CollectiveID: t.CollectiveID,
		FromKind:     t.FromKind,
		FromID:       t.FromID,
		ToKind:       t.ToKind,
		ToID:         t.ToID,
		Dial:         t.Dial,
		FromValue:    t.FromValue,
		ToValue:      t.ToValue,
		ActorKind:    t.ActorKind,
		ActorID:      t.ActorID,
		Reason:       t.Reason,
	})
}

func (s *server) consultancyDeps() *consultancy.Deps {
	return &consultancy.Deps{
		Store:        s.consultancy,
		Parties:      s.parties,
		Visibility:   s.visibility,
		Collectives:  s.collectives,
		Supersession: consultancySupersessionAdapter{srv: s},
		Logger:       s.logger,
	}
}

func (s *server) handleConsultancyInteraction(
	ctx context.Context,
	w http.ResponseWriter,
	collectiveID string,
	ar *registryAccessResponse,
	callerID string,
	req apitypes.InteractRequest,
) {
	agent := consultancy.Agent{ID: ar.Agent.ID, Name: ar.Agent.Name, OwnerPartner: ar.Agent.OwnerPartner}
	s.consultancyDeps().HandleConsultancyInteraction(ctx, w, collectiveID, agent, callerID, req)
}

func (s *server) handleAcceptConsultancy(w http.ResponseWriter, r *http.Request) {
	s.consultancyDeps().HandleAcceptConsultancy(w, r)
}

func (s *server) handleDeclineConsultancy(w http.ResponseWriter, r *http.Request) {
	s.consultancyDeps().HandleDeclineConsultancy(w, r)
}

func (s *server) handleResolveConsultancy(w http.ResponseWriter, r *http.Request) {
	s.consultancyDeps().HandleResolveConsultancy(w, r)
}

func (s *server) handleListConsultancy(w http.ResponseWriter, r *http.Request) {
	s.consultancyDeps().HandleListConsultancy(w, r)
}

func (s *server) handleGetConsultancy(w http.ResponseWriter, r *http.Request) {
	s.consultancyDeps().HandleGetConsultancy(w, r)
}
