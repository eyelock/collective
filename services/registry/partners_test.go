package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakePartnerDB ---------------------------------------------------------------

type fakePartnerDB struct {
	members    []partnerMemberRow
	membersErr error
	skillArg   string // last skill filter the fake received (#572)
	tierArg    string // last tier filter the fake received (#599)
	limitArg   int    // last limit the fake received (#599)
	offsetArg  int    // last offset the fake received (#599)
	// #599 — X-Total-Count / chip-breakdown fakes. Independent of f.members'
	// slicing above: a real store's COUNT(*) is over the unsliced filtered set.
	totalCount         int
	totalCountErr      error
	tierPartnerCount   int
	tierAssociateCount int
	tierCountErr       error
	partnerID          string
	display            string
	vis                string
	partnerErr         error
	patchErr           error
	metaName           string
	metaTag            string
	metaErr            error
	agents             []publicAgentRow
	agentsErr          error
	setErr             error
	livePoll           int
	livePollErr        error
	livePollSet        int
	setLivePollErr     error
	inviteTTLHours     int
	inviteTTLErr       error
	inviteTTLSet       int
	setInviteTTLErr    error
}

// ListMembersFiltered mimics the real store's skill filter (case-insensitive
// substring against any of a row's Skills) applied AFTER whatever
// visibility/relationship rows f.members already represents — the same
// ordering the real SQL uses (#572), so a test asserting "filter respects
// visibility" is exercising the same AND-composition the store does.
func (f *fakePartnerDB) ListMembersFiltered(_ context.Context, _, _ string, _ bool, skill, tier string, limit, offset int) ([]partnerMemberRow, error) {
	f.skillArg = skill
	f.tierArg = tier
	f.limitArg = limit
	f.offsetArg = offset
	if f.membersErr != nil {
		return nil, f.membersErr
	}
	out := f.members
	if skill != "" {
		needle := strings.ToLower(skill)
		var matched []partnerMemberRow
		for _, m := range out {
			for _, sk := range m.Skills {
				if strings.Contains(strings.ToLower(sk), needle) {
					matched = append(matched, m)
					break
				}
			}
		}
		out = matched
	}
	if tier != "" {
		var matched []partnerMemberRow
		for _, m := range out {
			if m.Tier == tier {
				matched = append(matched, m)
			}
		}
		out = matched
	}
	if offset >= len(out) {
		return nil, nil
	}
	end := offset + limit
	if end > len(out) || limit <= 0 {
		end = len(out)
	}
	return out[offset:end], nil
}
func (f *fakePartnerDB) CountMembersFiltered(_ context.Context, _, _ string, _ bool, _, _ string) (int, error) {
	return f.totalCount, f.totalCountErr
}
func (f *fakePartnerDB) CountMembersByTier(_ context.Context, _, _ string, _ bool) (int, int, error) {
	return f.tierPartnerCount, f.tierAssociateCount, f.tierCountErr
}
func (f *fakePartnerDB) PartnerByUsername(_ context.Context, _, _ string) (string, string, string, error) {
	return f.partnerID, f.display, f.vis, f.partnerErr
}
func (f *fakePartnerDB) PatchPartner(_ context.Context, _, _, _, _ string) error { return f.patchErr }
func (f *fakePartnerDB) CollectiveMeta(_ context.Context, _ string) (string, string, error) {
	return f.metaName, f.metaTag, f.metaErr
}
func (f *fakePartnerDB) ListPublicAgents(_ context.Context, _ string) ([]publicAgentRow, error) {
	return f.agents, f.agentsErr
}
func (f *fakePartnerDB) SetPublicProfile(_ context.Context, _ string, _ bool, _ string) error {
	return f.setErr
}
func (f *fakePartnerDB) DeactivateMember(_ context.Context, _, _, _ string) error { return nil }
func (f *fakePartnerDB) ReactivateMember(_ context.Context, _, _ string) error    { return nil }
func (f *fakePartnerDB) PurgeMember(_ context.Context, _, _ string) error         { return nil }
func (f *fakePartnerDB) GetLivePollSeconds(_ context.Context, _ string) (int, error) {
	if f.livePoll == 0 {
		return 5, f.livePollErr
	}
	return f.livePoll, f.livePollErr
}
func (f *fakePartnerDB) SetLivePollSeconds(_ context.Context, _ string, seconds int) error {
	f.livePollSet = seconds
	return f.setLivePollErr
}
func (f *fakePartnerDB) GetPartnerInviteTTLHours(_ context.Context, _ string) (int, error) {
	if f.inviteTTLHours == 0 {
		return 168, f.inviteTTLErr
	}
	return f.inviteTTLHours, f.inviteTTLErr
}
func (f *fakePartnerDB) SetPartnerInviteTTLHours(_ context.Context, _ string, hours int) error {
	f.inviteTTLSet = hours
	return f.setInviteTTLErr
}

func TestHandleAdminPatchLiveUpdates(t *testing.T) {
	q := "/v1/admin/collective/live-updates?collective_id=c0"

	t.Run("non-admin → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{}, false).handleAdminPatchLiveUpdates(rec,
			req(http.MethodPatch, q, `{"live_poll_seconds":10}`, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("out of range → 400, not written", func(t *testing.T) {
		pdb := &fakePartnerDB{}
		rec := httptest.NewRecorder()
		partnerServer(pdb, true).handleAdminPatchLiveUpdates(rec,
			req(http.MethodPatch, q, `{"live_poll_seconds":120}`, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if pdb.livePollSet != 0 {
			t.Errorf("out-of-range value must not be written, got %d", pdb.livePollSet)
		}
	})

	t.Run("happy path → 200, value written", func(t *testing.T) {
		pdb := &fakePartnerDB{}
		rec := httptest.NewRecorder()
		partnerServer(pdb, true).handleAdminPatchLiveUpdates(rec,
			req(http.MethodPatch, q, `{"live_poll_seconds":12}`, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}
		if pdb.livePollSet != 12 {
			t.Errorf("written cadence = %d, want 12", pdb.livePollSet)
		}
	})

	t.Run("get → 200 with current value, admin-gated", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{livePoll: 9}, true).handleAdminGetLiveUpdates(rec,
			req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"live_poll_seconds":9`) {
			t.Fatalf("code=%d body=%s, want 200 with cadence 9", rec.Code, rec.Body.String())
		}
	})
}

func TestHandleAdminPatchInviteTTL(t *testing.T) {
	q := "/v1/admin/collective/invite-ttl?collective_id=c0"

	t.Run("non-admin → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{}, false).handleAdminPatchInviteTTL(rec,
			req(http.MethodPatch, q, `{"partner_invite_ttl_hours":72}`, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("out of range → 400, not written", func(t *testing.T) {
		pdb := &fakePartnerDB{}
		rec := httptest.NewRecorder()
		partnerServer(pdb, true).handleAdminPatchInviteTTL(rec,
			req(http.MethodPatch, q, `{"partner_invite_ttl_hours":0}`, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if pdb.inviteTTLSet != 0 {
			t.Errorf("out-of-range value must not be written, got %d", pdb.inviteTTLSet)
		}
	})

	t.Run("happy path → 200, value written", func(t *testing.T) {
		pdb := &fakePartnerDB{}
		rec := httptest.NewRecorder()
		partnerServer(pdb, true).handleAdminPatchInviteTTL(rec,
			req(http.MethodPatch, q, `{"partner_invite_ttl_hours":72}`, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}
		if pdb.inviteTTLSet != 72 {
			t.Errorf("written ttl = %d, want 72", pdb.inviteTTLSet)
		}
	})

	t.Run("get → 200 with current value, admin-gated", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{inviteTTLHours: 240}, true).handleAdminGetInviteTTL(rec,
			req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"partner_invite_ttl_hours":240`) {
			t.Fatalf("code=%d body=%s, want 200 with ttl 240", rec.Code, rec.Body.String())
		}
	})

	t.Run("get as non-admin → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{}, false).handleAdminGetInviteTTL(rec,
			req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("get store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{inviteTTLErr: errors.New("db down")}, true).handleAdminGetInviteTTL(rec,
			req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("malformed body → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{}, true).handleAdminPatchInviteTTL(rec,
			req(http.MethodPatch, q, `{bad`, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("set store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{setInviteTTLErr: errors.New("db down")}, true).handleAdminPatchInviteTTL(rec,
			req(http.MethodPatch, q, `{"partner_invite_ttl_hours":72}`, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

// partnerServer builds a minimal server for FR69/FR71 handler tests.
func partnerServer(pdb *fakePartnerDB, isAdmin bool) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{hasAllowed: isAdmin},
		partnerDB:   pdb,
	}
}

// TestHandleListMembersVisibility ---------------------------------------------

func TestHandleListMembersVisibility(t *testing.T) {
	q := "/v1/members?collective_id=c0"

	t.Run("unknown collective → 400", func(t *testing.T) {
		s := &server{
			logger:      discardLogger(),
			collectives: fakeResolver{err: errors.New("unknown")},
			rbac:        &fakeRBAC{},
			partnerDB:   &fakePartnerDB{},
		}
		rec := httptest.NewRecorder()
		s.handleListMembersVisibility(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("store error → 500", func(t *testing.T) {
		s := partnerServer(&fakePartnerDB{membersErr: errors.New("db down")}, false)
		rec := httptest.NewRecorder()
		s.handleListMembersVisibility(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("happy path → 200 with members", func(t *testing.T) {
		pdb := &fakePartnerDB{members: []partnerMemberRow{
			{PartnerID: "p1", Username: "kai", DisplayName: "Kai", Visibility: "public", Tier: "partner"},
			{PartnerID: "p2", Username: "noor", DisplayName: "Noor", Visibility: "collective", Tier: "associate"},
		}}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleListMembersVisibility(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var got []partnerMemberRow
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("members = %d, want 2", len(got))
		}
		// ADR-0096: the tier field rides on the member projection.
		if got[0].Tier != "partner" || got[1].Tier != "associate" {
			t.Errorf("tiers = %q/%q, want partner/associate", got[0].Tier, got[1].Tier)
		}
	})

	t.Run("nil slice returns empty array", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{}, false).handleListMembersVisibility(rec, req(http.MethodGet, q, "", nil))
		if strings.TrimSpace(rec.Body.String()) != "[]" {
			t.Errorf("body = %s, want bare empty array", rec.Body.String())
		}
	})

	// #572 — partner/expertise search as a ?skill= filter on /v1/members.
	t.Run("skill filter matches", func(t *testing.T) {
		pdb := &fakePartnerDB{members: []partnerMemberRow{
			{PartnerID: "p1", Username: "kai", Tier: "partner", Skills: []string{"Go", "Postgres"}},
			{PartnerID: "p2", Username: "noor", Tier: "partner", Skills: []string{"Design"}},
		}}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleListMembersVisibility(rec, req(http.MethodGet, q+"&skill=go", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if pdb.skillArg != "go" {
			t.Errorf("skill arg passed to store = %q, want %q", pdb.skillArg, "go")
		}
		var got []partnerMemberRow
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 1 || got[0].Username != "kai" {
			t.Fatalf("members = %+v, want only kai (case-insensitive substring match on skills)", got)
		}
	})

	t.Run("skill filter no matches returns empty array, not error", func(t *testing.T) {
		pdb := &fakePartnerDB{members: []partnerMemberRow{
			{PartnerID: "p1", Username: "kai", Tier: "partner", Skills: []string{"Go"}},
		}}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleListMembersVisibility(rec, req(http.MethodGet, q+"&skill=rust", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if strings.TrimSpace(rec.Body.String()) != "[]" {
			t.Errorf("body = %s, want bare empty array", rec.Body.String())
		}
	})

	t.Run("skill filter still respects visibility — filter only narrows what's already visible", func(t *testing.T) {
		// The fake's f.members stands in for whatever the store already
		// resolved as visible to this caller (per FR69/ADR-0099); a partner
		// with a matching skill but NOT in that already-visibility-filtered
		// set must never appear, because the real store applies the skill
		// filter as an additional AND clause on top of the visibility
		// WHERE, never as a bypass or a separate unscoped lookup.
		pdb := &fakePartnerDB{members: []partnerMemberRow{
			// Only "kai" made it past visibility filtering for this caller.
			{PartnerID: "p1", Username: "kai", Tier: "partner", Skills: []string{"Go"}},
		}}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleListMembersVisibility(rec, req(http.MethodGet, q+"&skill=go", "", nil))
		var got []partnerMemberRow
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		for _, m := range got {
			if m.Username != "kai" {
				t.Fatalf("skill filter surfaced a member outside the visibility-filtered set: %+v", m)
			}
		}
	})
}

// TestHandleListMembersVisibility_Pagination — #599: ADR-0139 paging on
// /v1/members (Link: rel="next", X-Total-Count) plus the ?tier= filter that
// lets a paginated Directory chip page over one tier instead of the mixed set.
func TestHandleListMembersVisibility_Pagination(t *testing.T) {
	q := "/v1/members?collective_id=c0"
	members := func(n int) []partnerMemberRow {
		out := make([]partnerMemberRow, n)
		for i := range out {
			out[i] = partnerMemberRow{PartnerID: fmt.Sprintf("p%d", i), Username: fmt.Sprintf("u%d", i), Tier: "partner"}
		}
		return out
	}

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		pdb := &fakePartnerDB{members: members(3), totalCount: 3}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleListMembersVisibility(rec, req(http.MethodGet, q+"&limit=2", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []partnerMemberRow
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if len(got) != 2 {
			t.Fatalf("members = %d, want page trimmed to limit=2", len(got))
		}
		// The store must be asked for limit+1 so the handler can detect the extra row.
		if pdb.limitArg != 3 {
			t.Errorf("store limit arg = %d, want limit+1=3", pdb.limitArg)
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		pdb := &fakePartnerDB{members: members(2), totalCount: 2}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleListMembersVisibility(rec, req(http.MethodGet, q+"&limit=5", "", nil))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})

	t.Run("X-Total-Count rides the response, independent of page size", func(t *testing.T) {
		pdb := &fakePartnerDB{members: members(2), totalCount: 47}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleListMembersVisibility(rec, req(http.MethodGet, q+"&limit=2", "", nil))
		if got := rec.Header().Get("X-Total-Count"); got != "47" {
			t.Errorf("X-Total-Count = %q, want 47", got)
		}
	})

	t.Run("count failure degrades — 200 with no X-Total-Count", func(t *testing.T) {
		pdb := &fakePartnerDB{members: members(1), totalCountErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleListMembersVisibility(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (count failure is soft)", rec.Code)
		}
		if got := rec.Header().Get("X-Total-Count"); got != "" {
			t.Errorf("X-Total-Count = %q, want absent when the count fails", got)
		}
	})

	t.Run("?tier=partner is forwarded to the store", func(t *testing.T) {
		pdb := &fakePartnerDB{}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleListMembersVisibility(rec, req(http.MethodGet, q+"&tier=partner", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if pdb.tierArg != "partner" {
			t.Errorf("tier arg = %q, want %q", pdb.tierArg, "partner")
		}
	})

	t.Run("unrecognized ?tier= value disables the filter rather than erroring", func(t *testing.T) {
		pdb := &fakePartnerDB{}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleListMembersVisibility(rec, req(http.MethodGet, q+"&tier=bogus", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if pdb.tierArg != "" {
			t.Errorf("tier arg = %q, want empty (disabled) for an unrecognized value", pdb.tierArg)
		}
	})
}

// TestHandleMemberCounts — #599: the Directory filter chips' breakdown endpoint.
func TestHandleMemberCounts(t *testing.T) {
	q := "/v1/members/counts?collective_id=c0"

	t.Run("happy path → 200 with the tier breakdown", func(t *testing.T) {
		pdb := &fakePartnerDB{tierPartnerCount: 12, tierAssociateCount: 4}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleMemberCounts(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var got struct {
			Partner   int `json:"partner"`
			Associate int `json:"associate"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if got.Partner != 12 || got.Associate != 4 {
			t.Errorf("got %+v, want partner=12 associate=4", got)
		}
	})

	t.Run("store error → 500", func(t *testing.T) {
		pdb := &fakePartnerDB{tierCountErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handleMemberCounts(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("unknown collective → 400", func(t *testing.T) {
		s := &server{
			logger:      discardLogger(),
			collectives: fakeResolver{err: errors.New("unknown")},
			rbac:        &fakeRBAC{},
			partnerDB:   &fakePartnerDB{},
		}
		rec := httptest.NewRecorder()
		s.handleMemberCounts(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
}

// TestHandlePatchPartner ------------------------------------------------------

func TestHandlePatchPartner(t *testing.T) {
	qp := "/v1/partners/kai?collective_id=c0"
	paths := map[string]string{"username": "kai"}

	t.Run("partner not found → 404", func(t *testing.T) {
		s := partnerServer(&fakePartnerDB{partnerErr: errors.New("not found")}, false)
		rec := httptest.NewRecorder()
		s.handlePatchPartner(rec, req(http.MethodPatch, qp, `{"profile_visibility":"public"}`, paths))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("non-self non-admin → 403", func(t *testing.T) {
		pdb := &fakePartnerDB{partnerID: "other-id", display: "Other", vis: "collective"}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handlePatchPartner(rec, req(http.MethodPatch, qp, `{"profile_visibility":"public"}`, paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("invalid visibility → 400", func(t *testing.T) {
		pdb := &fakePartnerDB{partnerID: vCaller, display: "Kai", vis: "collective"}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handlePatchPartner(rec, req(http.MethodPatch, qp, `{"profile_visibility":"invisible"}`, paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("self-patch to public → 200", func(t *testing.T) {
		pdb := &fakePartnerDB{partnerID: vCaller, display: "Kai", vis: "collective"}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handlePatchPartner(rec, req(http.MethodPatch, qp, `{"profile_visibility":"public"}`, paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("admin patching another partner → 200", func(t *testing.T) {
		pdb := &fakePartnerDB{partnerID: "other-id", display: "Other", vis: "collective"}
		rec := httptest.NewRecorder()
		partnerServer(pdb, true).handlePatchPartner(rec, req(http.MethodPatch, qp, `{"profile_visibility":"private"}`, paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("db patch error → 500", func(t *testing.T) {
		pdb := &fakePartnerDB{partnerID: vCaller, display: "Kai", vis: "collective", patchErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handlePatchPartner(rec, req(http.MethodPatch, qp, `{"profile_visibility":"public"}`, paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

// TestHandlePublicCollective ---------------------------------------------------

func TestHandlePublicCollective(t *testing.T) {
	q := "/v1/public/collective?collective_id=c0"

	t.Run("unknown collective → 404", func(t *testing.T) {
		s := &server{
			logger:      discardLogger(),
			collectives: fakeResolver{err: errors.New("not found")},
			partnerDB:   &fakePartnerDB{},
		}
		rec := httptest.NewRecorder()
		s.handlePublicCollective(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("collective meta error → 404", func(t *testing.T) {
		s := partnerServer(&fakePartnerDB{metaErr: errors.New("not found")}, false)
		rec := httptest.NewRecorder()
		s.handlePublicCollective(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("agent query error → 500", func(t *testing.T) {
		pdb := &fakePartnerDB{metaName: "Acme", agentsErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handlePublicCollective(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("happy path → 200 with name tagline and agents", func(t *testing.T) {
		pdb := &fakePartnerDB{
			metaName: "Acme Collective",
			metaTag:  "We build things",
			agents:   []publicAgentRow{{Name: "Helper", Description: "Answers questions", Classification: "open"}},
		}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handlePublicCollective(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{"Acme Collective", "We build things", "Helper"} {
			if !strings.Contains(body, want) {
				t.Errorf("response missing %q", want)
			}
		}
	})

	t.Run("no agents returns empty array", func(t *testing.T) {
		pdb := &fakePartnerDB{metaName: "Acme"}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handlePublicCollective(rec, req(http.MethodGet, q, "", nil))
		if !strings.Contains(rec.Body.String(), `"agents":[]`) {
			t.Errorf("body = %s", rec.Body.String())
		}
	})

	t.Run("default slug used when collective_id absent", func(t *testing.T) {
		pdb := &fakePartnerDB{metaName: "Default"}
		rec := httptest.NewRecorder()
		partnerServer(pdb, false).handlePublicCollective(rec, req(http.MethodGet, "/v1/public/collective", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// TestHandleAdminPatchPublicProfile -------------------------------------------

func TestHandleAdminPatchPublicProfile(t *testing.T) {
	q := "/v1/admin/collective/public-profile?collective_id=c0"

	t.Run("non-admin → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{}, false).handleAdminPatchPublicProfile(rec,
			req(http.MethodPatch, q, `{"public_profile_enabled":true}`, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("invalid JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{}, true).handleAdminPatchPublicProfile(rec,
			req(http.MethodPatch, q, `not-json`, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("happy path → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{}, true).handleAdminPatchPublicProfile(rec,
			req(http.MethodPatch, q, `{"public_profile_enabled":true,"public_tagline":"We build things"}`, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		partnerServer(&fakePartnerDB{setErr: errors.New("db down")}, true).handleAdminPatchPublicProfile(rec,
			req(http.MethodPatch, q, `{"public_profile_enabled":true}`, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}
