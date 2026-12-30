// ADR-0099 handler-seam tests: member names, internal visibility reads, the
// partner-only container gates, and the ACL standing filter. The SQL behind
// pgxVisibilityDB is E2E-owned (registry coverage strategy).
package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeVisibilityDB — default: everyone is a full Partner, everyone visible.
type fakeVisibilityDB struct {
	standing    map[string]string // partnerID → standing; absent → "partner"
	hidden      map[string]bool   // "viewer|target" → NOT visible
	introducers map[string]bool   // "introducer|member" → holds the live edge
	introErr    error             // error for IsIntroducer only
	names       []memberNameRow
	err         error
	deactivated map[string]bool // partnerID → deactivated
	deactErr    error           // error for Deactivated only
}

func (f *fakeVisibilityDB) Deactivated(_ context.Context, _, partnerID string) (bool, error) {
	if f.deactErr != nil {
		return false, f.deactErr
	}
	return f.deactivated[partnerID], f.err
}

func (f *fakeVisibilityDB) Standing(_ context.Context, _, partnerID string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	if st, ok := f.standing[partnerID]; ok {
		return st, nil
	}
	return "partner", nil
}

func (f *fakeVisibilityDB) VisibleTo(_ context.Context, _, viewerID, targetID string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	if viewerID == targetID {
		return true, nil
	}
	return !f.hidden[viewerID+"|"+targetID], nil
}

func (f *fakeVisibilityDB) IsIntroducer(_ context.Context, _, introducerID, memberID string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	if f.introErr != nil {
		return false, f.introErr
	}
	return f.introducers[introducerID+"|"+memberID], nil
}

func (f *fakeVisibilityDB) MemberNames(_ context.Context, _, _ string, _ bool) ([]memberNameRow, error) {
	return f.names, f.err
}

// --- GET /v1/members/names ----------------------------------------------------

func TestHandleMemberNames(t *testing.T) {
	t.Run("store error → 500", func(t *testing.T) {
		s := partnerServer(&fakePartnerDB{}, false)
		s.visibility = &fakeVisibilityDB{err: errors.New("boom")}
		rec := httptest.NewRecorder()
		s.handleMemberNames(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("unknown collective → 400", func(t *testing.T) {
		s := partnerServer(&fakePartnerDB{}, false)
		s.collectives = fakeResolver{err: errors.New("unknown collective")}
		s.visibility = &fakeVisibilityDB{}
		rec := httptest.NewRecorder()
		s.handleMemberNames(rec, req(http.MethodGet, "/v1/members/names", "", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("no caller identity → 401", func(t *testing.T) {
		s := partnerServer(&fakePartnerDB{}, false)
		s.visibility = &fakeVisibilityDB{}
		r := httptest.NewRequest(http.MethodGet, q, nil)
		r = r.WithContext(context.WithValue(r.Context(), ctxKeyCollectiveSlug, "c0"))
		rec := httptest.NewRecorder()
		s.handleMemberNames(rec, r)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("ok → names key, empty never nil", func(t *testing.T) {
		s := partnerServer(&fakePartnerDB{}, false)
		s.visibility = &fakeVisibilityDB{}
		rec := httptest.NewRecorder()
		s.handleMemberNames(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := decodeBody(t, rec)
		if _, ok := body["names"]; !ok {
			t.Fatalf("response missing names key: %v", body)
		}
	})
}

// --- internal visibility endpoints ---------------------------------------------

const (
	vViewer = "11111111-1111-1111-1111-111111111111"
	vTarget = "22222222-2222-2222-2222-222222222222"
)

func TestHandleInternalStanding(t *testing.T) {
	t.Run("bad token → 401", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: &fakeCallTokens{ok: false}, visibility: &fakeVisibilityDB{}}
		rec := httptest.NewRecorder()
		s.handleInternalStanding(rec, req(http.MethodGet, "/v1/internal/members/"+vViewer+"/standing", "", map[string]string{"id": vViewer}))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("nil verifier → 401 (fail-closed)", func(t *testing.T) {
		s := &server{logger: discardLogger(), visibility: &fakeVisibilityDB{}}
		rec := httptest.NewRecorder()
		s.handleInternalStanding(rec, req(http.MethodGet, "/v1/internal/members/"+vViewer+"/standing", "", map[string]string{"id": vViewer}))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("resolver error → 500", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: &fakeCallTokens{ok: true, collective: "c-uuid"},
			visibility: &fakeVisibilityDB{err: errors.New("boom")}}
		rec := httptest.NewRecorder()
		s.handleInternalStanding(rec, req(http.MethodGet, "/v1/internal/members/"+vViewer+"/standing", "", map[string]string{"id": vViewer}))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("invalid id → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: &fakeCallTokens{ok: true, collective: "c-uuid"}, visibility: &fakeVisibilityDB{}}
		rec := httptest.NewRecorder()
		s.handleInternalStanding(rec, req(http.MethodGet, "/v1/internal/members/nope/standing", "", map[string]string{"id": "nope"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("ok → standing", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: &fakeCallTokens{ok: true, collective: "c-uuid"},
			visibility: &fakeVisibilityDB{standing: map[string]string{vViewer: "associate"}}}
		rec := httptest.NewRecorder()
		s.handleInternalStanding(rec, req(http.MethodGet, "/v1/internal/members/"+vViewer+"/standing", "", map[string]string{"id": vViewer}))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if body := decodeBody(t, rec); body["standing"] != "associate" {
			t.Fatalf("standing = %v, want associate", body["standing"])
		}
	})
}

func TestHandleInternalVisibleTo(t *testing.T) {
	paths := map[string]string{"viewer": vViewer, "target": vTarget}
	t.Run("bad token → 401", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: &fakeCallTokens{ok: false}, visibility: &fakeVisibilityDB{}}
		rec := httptest.NewRecorder()
		s.handleInternalVisibleTo(rec, req(http.MethodGet, "/v1/internal/members/x/visible/y", "", paths))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid viewer id → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: &fakeCallTokens{ok: true, collective: "c-uuid"}, visibility: &fakeVisibilityDB{}}
		rec := httptest.NewRecorder()
		s.handleInternalVisibleTo(rec, req(http.MethodGet, "/v1/internal/members/nope/visible/"+vTarget, "", map[string]string{"viewer": "nope", "target": vTarget}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("invalid target id → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: &fakeCallTokens{ok: true, collective: "c-uuid"}, visibility: &fakeVisibilityDB{}}
		rec := httptest.NewRecorder()
		s.handleInternalVisibleTo(rec, req(http.MethodGet, "/v1/internal/members/"+vViewer+"/visible/nope", "", map[string]string{"viewer": vViewer, "target": "nope"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("hidden pair → visible false", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: &fakeCallTokens{ok: true, collective: "c-uuid"},
			visibility: &fakeVisibilityDB{hidden: map[string]bool{vViewer + "|" + vTarget: true}}}
		rec := httptest.NewRecorder()
		s.handleInternalVisibleTo(rec, req(http.MethodGet, "/v1/internal/members/"+vViewer+"/visible/"+vTarget, "", paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if body := decodeBody(t, rec); body["visible"] != false {
			t.Fatalf("visible = %v, want false", body["visible"])
		}
	})
	t.Run("resolver error → 500", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: &fakeCallTokens{ok: true, collective: "c-uuid"},
			visibility: &fakeVisibilityDB{err: errors.New("boom")}}
		rec := httptest.NewRecorder()
		s.handleInternalVisibleTo(rec, req(http.MethodGet, "/v1/internal/members/"+vViewer+"/visible/"+vTarget, "", paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

// --- container gates (ADR-0099 §2) ---------------------------------------------

func TestHandleCreateProject_PartnerOnly(t *testing.T) {
	t.Run("associate caller → 403", func(t *testing.T) {
		s := projectServer(happyProjectStore(), nil, true)
		s.visibility = &fakeVisibilityDB{standing: map[string]string{vCaller: "associate"}}
		rec := httptest.NewRecorder()
		s.handleCreateProject(rec, req(http.MethodPost, q, `{"slug":"demo","display_name":"Demo"}`, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("standing error → 500 (fail-closed)", func(t *testing.T) {
		s := projectServer(happyProjectStore(), nil, true)
		s.visibility = &fakeVisibilityDB{err: errors.New("boom")}
		rec := httptest.NewRecorder()
		s.handleCreateProject(rec, req(http.MethodPost, q, `{"slug":"demo","display_name":"Demo"}`, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

func TestHandleAddProjectMember_IntroducerRule(t *testing.T) {
	const member = "33333333-3333-3333-3333-333333333333"
	add := func(vis visibilityDB) *httptest.ResponseRecorder {
		s := projectServer(happyProjectStore(), &fakeWorkspaceStore{partnerID: member}, true)
		s.visibility = vis
		rec := httptest.NewRecorder()
		s.handleAddProjectMember(rec, req(http.MethodPost, q, `{"username":"hana","role_slug":"project.member"}`, slugPath(nil)))
		return rec
	}

	t.Run("associate target, caller not introducer → 403", func(t *testing.T) {
		if rec := add(&fakeVisibilityDB{standing: map[string]string{member: "associate"}}); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("associate target, caller IS introducer → 200", func(t *testing.T) {
		vis := &fakeVisibilityDB{
			standing:    map[string]string{member: "associate"},
			introducers: map[string]bool{vCaller + "|" + member: true},
		}
		if rec := add(vis); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("standing error → 500 (fail-closed)", func(t *testing.T) {
		if rec := add(&fakeVisibilityDB{err: errors.New("boom")}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("introducer check error → 500 (fail-closed)", func(t *testing.T) {
		vis := &fakeVisibilityDB{standing: map[string]string{member: "associate"}, introErr: errors.New("boom")}
		if rec := add(vis); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("former target → 404 (silent denial)", func(t *testing.T) {
		if rec := add(&fakeVisibilityDB{standing: map[string]string{member: "former"}}); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("partner target → 200, no introducer needed", func(t *testing.T) {
		if rec := add(&fakeVisibilityDB{}); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- aclRowsForStanding (pure) ---------------------------------------------------

func TestACLRowsForStanding(t *testing.T) {
	caller := vViewer
	rows := []ACLRow{
		{Subject: "open", Level: "full"},
		{Subject: "partner:" + caller, Level: "bounded"},
		{Subject: "partner:" + vTarget, Level: "full"},
	}
	t.Run("partner keeps every rung", func(t *testing.T) {
		if got := aclRowsForStanding(rows, "partner", caller); len(got) != 3 {
			t.Fatalf("rows = %d, want 3", len(got))
		}
	})
	t.Run("associate keeps only their own grants", func(t *testing.T) {
		got := aclRowsForStanding(rows, "associate", caller)
		if len(got) != 1 || got[0].Subject != "partner:"+caller {
			t.Fatalf("rows = %v, want only the caller's partner grant", got)
		}
	})
	t.Run("former keeps nothing", func(t *testing.T) {
		if got := aclRowsForStanding(rows, "former", caller); len(got) != 0 {
			t.Fatalf("rows = %v, want none", got)
		}
	})
}
