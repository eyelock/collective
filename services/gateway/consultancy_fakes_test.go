// consultancy_fakes_test.go — the consultancy.Store fake + party-resolver fake
// kept in package main because transitions_test.go and visibility_guard_test.go
// (neither a consultancy file — they exercise the transitions/visibility
// cross-domain guards against a raw *server) still construct consultancy
// engagement scenarios directly. The full consultancy behavioural test suite
// itself moved to internal/consultancy (ADR-0176 Tier 1) alongside the domain.
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/consultancy"
)

// provider == allowedAccess("...").Agent.OwnerPartner; client is a distinct UUID.
const (
	provCaller   = "00000000-0000-0000-0000-000000000009"
	clientCaller = "22222222-2222-2222-2222-222222222222"
)

type fakeConsultancyStore struct {
	proposeErr error
	proposed   *consultancy.EngagementInsert

	loadTurnProvider, loadTurnClient, loadTurnAgent, loadTurnStatus string
	loadTurnErr                                                     error
	postErr                                                         error

	loadActProvider, loadActClient, loadActAgent, loadActName, loadActStatus string
	loadActErr                                                               error
	loadSrcKind, loadSrcID                                                   string
	loadSrcErr                                                               error
	setAffected                                                              int64
	setErr                                                                   error
	setFrom, setTo, setResolvedBy                                            string // capture last SetStatus args

	list     []consultancy.ConsultancySummary
	listErr  error
	get      consultancy.ConsultancySummary
	getErr   error
	inboxErr error
}

func (f *fakeConsultancyStore) ProposeEngagement(_ context.Context, e consultancy.EngagementInsert, _ []byte) error {
	f.proposed = &e
	return f.proposeErr
}
func (f *fakeConsultancyStore) LoadEngagementForTurn(_ context.Context, _, _ string) (provider, client, agentID, status string, err error) {
	return f.loadTurnProvider, f.loadTurnClient, f.loadTurnAgent, f.loadTurnStatus, f.loadTurnErr
}
func (f *fakeConsultancyStore) PostTurn(_ context.Context, _, _, _, _, _, _ string, _ []byte) error {
	return f.postErr
}
func (f *fakeConsultancyStore) LoadEngagementForAction(_ context.Context, _, _ string) (provider, client, agentID, agentName, status string, err error) {
	return f.loadActProvider, f.loadActClient, f.loadActAgent, f.loadActName, f.loadActStatus, f.loadActErr
}
func (f *fakeConsultancyStore) LoadEngagementSource(_ context.Context, _, _ string) (sourceKind, sourceID string, err error) {
	return f.loadSrcKind, f.loadSrcID, f.loadSrcErr
}
func (f *fakeConsultancyStore) SetStatus(_ context.Context, _, _, fromStatus, toStatus, resolvedBy, _ string, _ []byte) (int64, error) {
	f.setFrom, f.setTo, f.setResolvedBy = fromStatus, toStatus, resolvedBy
	return f.setAffected, f.setErr
}
func (f *fakeConsultancyStore) ListEngagements(_ context.Context, _, _, _ string, limit, offset int) ([]consultancy.ConsultancySummary, error) {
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
func (f *fakeConsultancyStore) GetEngagement(_ context.Context, _, _ string) (consultancy.ConsultancySummary, error) {
	return f.get, f.getErr
}
func (f *fakeConsultancyStore) ListTurns(_ context.Context, _ string) ([]consultancy.TurnView, error) {
	return nil, nil
}
func (f *fakeConsultancyStore) ListBreaches(_ context.Context, _ string) ([]consultancy.SLABreach, error) {
	return nil, nil
}
func (f *fakeConsultancyStore) ListInboxConsultancy(_ context.Context, _, _ string, _ bool) ([]consultancy.ConsultancySummary, error) {
	return nil, f.inboxErr
}

// consultancyStoreParties answers the resolver seam (ADR-0089) from whatever
// pairs the fake store was configured with, so handler tests keep declaring
// parties once — on the store fake — as they did before the consolidation.
type consultancyStoreParties struct{ cs *fakeConsultancyStore }

func (p consultancyStoreParties) IsParty(_ context.Context, _, kind, _, partnerID string) (bool, error) {
	if kind != "consultancy" || partnerID == "" {
		return false, nil
	}
	for _, member := range []string{
		p.cs.loadTurnProvider, p.cs.loadTurnClient,
		p.cs.loadActProvider, p.cs.loadActClient,
		p.cs.get.ProviderPartner, p.cs.get.ClientPartner,
	} {
		if member != "" && member == partnerID {
			return true, nil
		}
	}
	return false, nil
}

func consultancyServer(cs *fakeConsultancyStore, res collective.Resolver) *server {
	srv := &server{logger: discardLogger(), collectives: res, consultancy: cs, visibility: &fakeVisibility{}}
	srv.parties = consultancyStoreParties{cs: cs}
	return srv
}
