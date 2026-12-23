// review_fakes_test.go — the review.Store fake + party-resolver fake kept in
// package main because transitions_test.go and visibility_guard_test.go
// (neither a review file — they exercise the transitions/visibility
// cross-domain guards against a raw *server) still construct review thread
// scenarios directly. The full review behavioural test suite itself moved to
// internal/review (ADR-0179 Tier 2 slice 7) alongside the domain. Mirrors
// consultancy_fakes_test.go's identical shape.
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/review"
)

type fakeReviewStore struct {
	openErr error
	opened  *review.ThreadInsert

	loadTurnAsker, loadTurnTarget, loadTurnAgent, loadTurnStatus string
	loadTurnErr                                                  error
	postErr                                                      error
	postCalled                                                   bool

	loadResAsker, loadResTarget, loadResAgent, loadResName, loadResStatus string
	loadResErr                                                            error
	resolveAffected                                                       int64
	resolveErr                                                            error

	list     []review.ReviewThreadSummary
	listErr  error
	get      review.ReviewThreadSummary
	getErr   error
	turns    []review.TurnView
	turnsErr error
	inbox    []review.ReviewThreadSummary
	inboxErr error

	intentID  string
	intentErr error
}

func (f *fakeReviewStore) OpenThread(_ context.Context, t review.ThreadInsert, _ []byte) error {
	f.opened = &t
	return f.openErr
}
func (f *fakeReviewStore) LoadThreadForTurn(_ context.Context, _, _ string) (asker, target, agentID, status string, err error) {
	return f.loadTurnAsker, f.loadTurnTarget, f.loadTurnAgent, f.loadTurnStatus, f.loadTurnErr
}
func (f *fakeReviewStore) PostTurn(_ context.Context, _, _, _, _, _, _ string, _ []byte) error {
	f.postCalled = true
	return f.postErr
}
func (f *fakeReviewStore) LoadThreadForResolve(_ context.Context, _, _ string) (asker, target, agentID, agentName, status string, err error) {
	return f.loadResAsker, f.loadResTarget, f.loadResAgent, f.loadResName, f.loadResStatus, f.loadResErr
}
func (f *fakeReviewStore) ResolveThread(_ context.Context, _, _, _, _ string, _ []byte) (int64, error) {
	return f.resolveAffected, f.resolveErr
}
func (f *fakeReviewStore) ListReviews(_ context.Context, _, _, _ string, limit, offset int) ([]review.ReviewThreadSummary, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if offset >= len(f.list) {
		return nil, nil
	}
	end := offset + limit
	if end > len(f.list) || limit <= 0 {
		end = len(f.list)
	}
	return f.list[offset:end], nil
}
func (f *fakeReviewStore) GetReview(_ context.Context, _, _ string) (review.ReviewThreadSummary, error) {
	return f.get, f.getErr
}
func (f *fakeReviewStore) ListTurns(_ context.Context, _ string) ([]review.TurnView, error) {
	return f.turns, f.turnsErr
}
func (f *fakeReviewStore) ListInboxReviews(_ context.Context, _, _ string, _ bool) ([]review.ReviewThreadSummary, error) {
	return f.inbox, f.inboxErr
}
func (f *fakeReviewStore) InsertConsultancyIntent(_ context.Context, _, _ string, _, _ *string, _ string) (string, error) {
	return f.intentID, f.intentErr
}

// reviewStoreParties answers the resolver seam (ADR-0089) from the asker/target
// pairs the fake store was configured with, so handler tests keep declaring
// parties once — on the store fake — as they did before the consolidation.
type reviewStoreParties struct{ rs *fakeReviewStore }

func (p reviewStoreParties) IsParty(_ context.Context, _, kind, _, partnerID string) (bool, error) {
	if kind != "review" || partnerID == "" {
		return false, nil
	}
	for _, member := range []string{
		p.rs.loadTurnAsker, p.rs.loadTurnTarget,
		p.rs.loadResAsker, p.rs.loadResTarget,
		p.rs.get.AskerPartner, p.rs.get.TargetPartner,
	} {
		if member != "" && member == partnerID {
			return true, nil
		}
	}
	return false, nil
}

// wireReviewParties attaches the fake-derived party resolver when rs is a fake.
func wireReviewParties(srv *server, rs review.Store) *server {
	if f, ok := rs.(*fakeReviewStore); ok {
		srv.parties = reviewStoreParties{rs: f}
	}
	return srv
}

func reviewServer(rs review.Store, res collective.Resolver) *server {
	// No rung is superseded by default, so the freeze gate on postReviewTurn is a
	// pass-through — the superseded-rung rejection itself is exercised in
	// internal/review's own test suite now (TestReviewInteraction_PostTurn).
	return wireReviewParties(&server{logger: discardLogger(), collectives: res, reviews: rs, transitions: &fakeTransitionsStore{}, visibility: &fakeVisibility{}}, rs)
}
