// contractor_fakes_test.go — fake stores and test scaffolding for contractor-network handler tests.
// Handler tests live in contractor_handlers_test.go.
package main

import (
	"context"
	"time"
)

// --- fakeNetworkStore -------------------------------------------------------

type fakeNetworkStore struct {
	owner      string
	ownerErr   error
	ownerWS    string
	ownerWSErr error
	list       []networkEntry
	listErr    error
	// #600 — X-Total-Count fake; 0 falls back to len(list) (see CountNetwork).
	total           int
	countErr        error
	edge            networkEdge
	edgeErr         error
	edgeByMember    networkEdge
	edgeByMemberErr error
	annotateErr     error
	revokedShares   int
	removeErr       error
	introducer      introducerView
	introducerErr   error
}

func (f *fakeNetworkStore) WorkspaceOwner(context.Context, string) (string, error) {
	return f.owner, f.ownerErr
}
func (f *fakeNetworkStore) OwnerWorkspace(context.Context, string) (string, error) {
	return f.ownerWS, f.ownerWSErr
}
func (f *fakeNetworkStore) ListNetwork(_ context.Context, _ string, limit, offset int) ([]networkEntry, error) {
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
func (f *fakeNetworkStore) CountNetwork(context.Context, string) (int, error) {
	if f.countErr != nil {
		return 0, f.countErr
	}
	if f.total != 0 {
		return f.total, nil
	}
	return len(f.list), nil
}
func (f *fakeNetworkStore) EdgeByID(context.Context, string, string) (networkEdge, error) {
	return f.edge, f.edgeErr
}
func (f *fakeNetworkStore) EdgeByMember(context.Context, string, string, string) (networkEdge, error) {
	return f.edgeByMember, f.edgeByMemberErr
}
func (f *fakeNetworkStore) AnnotateEdge(context.Context, string, string) (int64, error) {
	return 1, f.annotateErr
}
func (f *fakeNetworkStore) RemoveAssociate(context.Context, string, string, string) (int, error) {
	return f.revokedShares, f.removeErr
}
func (f *fakeNetworkStore) IntroducerOf(context.Context, string) (introducerView, error) {
	return f.introducer, f.introducerErr
}

// --- fakeCardStore ----------------------------------------------------------

type fakeCardStore struct {
	createID  string
	createErr error
	list      []cardView
	listErr   error
	// #600 — X-Total-Count fake; 0 falls back to len(list) (see CountCards).
	total     int
	countErr  error
	byID      card
	byIDErr   error
	updateErr error
	deleted   int64
	deleteErr error
}

func (f *fakeCardStore) CreateCard(context.Context, string, string, cardInput) (string, error) {
	return f.createID, f.createErr
}
func (f *fakeCardStore) ListCards(_ context.Context, _, _ string, limit, offset int) ([]cardView, error) {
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
func (f *fakeCardStore) CountCards(context.Context, string, string) (int, error) {
	if f.countErr != nil {
		return 0, f.countErr
	}
	if f.total != 0 {
		return f.total, nil
	}
	return len(f.list), nil
}
func (f *fakeCardStore) CardByID(context.Context, string, string) (card, error) {
	return f.byID, f.byIDErr
}
func (f *fakeCardStore) UpdateCard(context.Context, string, string, cardInput) error {
	return f.updateErr
}
func (f *fakeCardStore) DeleteCard(context.Context, string, string) (int64, error) {
	return f.deleted, f.deleteErr
}

// --- fakeProfileStore -------------------------------------------------------

type fakeProfileStore struct {
	get    profileView
	getErr error
	putErr error
}

func (f *fakeProfileStore) GetProfile(context.Context, string, string) (profileView, error) {
	return f.get, f.getErr
}
func (f *fakeProfileStore) UpsertProfile(context.Context, string, string, string, []string, string, string) error {
	return f.putErr
}

// --- fakeConciergeSettingsStore (ADR-0167) -----------------------------------

type fakeConciergeSettingsStore struct {
	get     conciergeSettingsView
	getErr  error
	putErr  error
	putCall struct {
		partnerID    string
		systemPrompt string
		ttl          int
	}
}

func (f *fakeConciergeSettingsStore) GetConciergeSettings(context.Context, string, string) (conciergeSettingsView, error) {
	return f.get, f.getErr
}
func (f *fakeConciergeSettingsStore) UpsertConciergeSettings(_ context.Context, _, partnerID, systemPrompt string, ttl int) error {
	f.putCall.partnerID = partnerID
	f.putCall.systemPrompt = systemPrompt
	f.putCall.ttl = ttl
	return f.putErr
}

// --- fakeMessageStore -------------------------------------------------------

type fakeMessageStore struct {
	postID  string
	postErr error
	list    []messageView
	listErr error
}

func (f *fakeMessageStore) PostMessage(context.Context, string, string, string, string, string) (string, error) {
	return f.postID, f.postErr
}
func (f *fakeMessageStore) ListMessages(_ context.Context, _ string, limit, offset int) ([]messageView, error) {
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

// --- fakeNominationStore ----------------------------------------------------

type fakeNominationStore struct {
	createID   string
	createErr  error
	list       []nominationView
	listErr    error
	byID       nomination
	byIDErr    error
	approveWS  string
	approveErr error
	declineErr error
}

func (f *fakeNominationStore) CreateNomination(context.Context, string, string, string, string, string) (string, error) {
	return f.createID, f.createErr
}
func (f *fakeNominationStore) ListNominations(_ context.Context, _, _ string, limit, offset int) ([]nominationView, error) {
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
func (f *fakeNominationStore) NominationByID(context.Context, string, string) (nomination, error) {
	return f.byID, f.byIDErr
}
func (f *fakeNominationStore) Approve(context.Context, string, string, string) (string, error) {
	return f.approveWS, f.approveErr
}
func (f *fakeNominationStore) Decline(context.Context, string, string, string) error {
	return f.declineErr
}

// --- fakeInvitationStore ----------------------------------------------------

type fakeInvitationStore struct {
	createID    string
	createErr   error
	list        []invitationView
	listErr     error
	revoked     int64
	revokeErr   error
	accept      acceptResult
	acceptErr   error
	describe    inviteDescriptor
	describeErr error
}

func (f *fakeInvitationStore) CreateInvitation(context.Context, string, string, string, string, string, string, string, time.Time) (string, error) {
	return f.createID, f.createErr
}
func (f *fakeInvitationStore) ListInvitations(_ context.Context, _, _ string, limit, offset int) ([]invitationView, error) {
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
func (f *fakeInvitationStore) RevokeInvitation(context.Context, string, string) (int64, error) {
	return f.revoked, f.revokeErr
}
func (f *fakeInvitationStore) CreateCollectiveInvitation(context.Context, string, string, string, string, time.Time) (string, error) {
	return f.createID, f.createErr
}
func (f *fakeInvitationStore) ListCollectiveInvitations(_ context.Context, _ string, limit, offset int) ([]invitationView, error) {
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
func (f *fakeInvitationStore) DescribeInvitation(context.Context, string, time.Time) (inviteDescriptor, error) {
	return f.describe, f.describeErr
}
func (f *fakeInvitationStore) AcceptInvitation(context.Context, string, string, string, string, time.Time) (acceptResult, error) {
	return f.accept, f.acceptErr
}

// --- server builder ---------------------------------------------------------

type cnFakes struct {
	net  *fakeNetworkStore
	card *fakeCardStore
	prof *fakeProfileStore
	cs   *fakeConciergeSettingsStore
	msg  *fakeMessageStore
	nom  *fakeNominationStore
	inv  *fakeInvitationStore
}

func happyFakes() *cnFakes {
	return &cnFakes{
		net: &fakeNetworkStore{
			owner:        "owner1",
			ownerWS:      "w1",
			edge:         networkEdge{ID: "e1", WorkspaceID: "w1", IntroducerID: vCaller, MemberID: "m1", Tier: tierAssociate, Status: edgeStatusActive},
			edgeByMember: networkEdge{ID: "e1", WorkspaceID: "w1", IntroducerID: "owner1", MemberID: "m1", Tier: tierAssociate, Status: edgeStatusActive},
		},
		card: &fakeCardStore{
			createID: "card1",
			byID:     card{ID: "card1", CollectiveID: "c-uuid", OwnerID: "owner1", Name: "Dev", Status: cardStatusActive, Contact: "dev@example.com"},
			deleted:  1,
		},
		prof: &fakeProfileStore{get: profileView{PartnerID: "p-target", Username: "dana"}},
		cs:   &fakeConciergeSettingsStore{get: conciergeSettingsView{PartnerID: vCaller, Bio: "hi"}},
		msg:  &fakeMessageStore{postID: "msg1"},
		nom: &fakeNominationStore{
			createID:  "nom1",
			approveWS: "w-new",
			byID:      nomination{ID: "nom1", CollectiveID: "c-uuid", AssociatePartnerID: "m1", WorkspaceID: "w1", Status: nominationPending},
		},
		inv: &fakeInvitationStore{createID: "inv1", revoked: 1, accept: acceptResult{PartnerID: "p-new", Username: "dana", Tier: tierAssociate}},
	}
}

func (f *cnFakes) server(allowed bool) *server {
	return &server{
		logger:            discardLogger(),
		collectives:       fakeResolver{id: "c-uuid"},
		rbac:              &fakeRBAC{hasAllowed: allowed},
		workspaces:        happyWsStore(),
		acl:               &fakeACLStore{wsID: "w1"},
		network:           f.net,
		cards:             f.card,
		profiles:          f.prof,
		conciergeSettings: f.cs,
		messages:          f.msg,
		nominations:       f.nom,
		invitations:       f.inv,
		partnerDB:         &fakePartnerDB{},
	}
}

func edgePaths(id string) map[string]string { return map[string]string{"edge_id": id} }
func cardPaths(id string) map[string]string { return map[string]string{"id": id} }
func nomPaths(id string) map[string]string  { return map[string]string{"id": id} }
