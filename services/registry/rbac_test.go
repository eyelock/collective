package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// --- test doubles for the RBAC/identity seam (ADR-0030) ---------------------

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeResolver is a collectiveResolver that returns canned values.
type fakeResolver struct {
	id  string
	err error
}

func (f fakeResolver) resolve(_ context.Context, _ string) (string, error) { return f.id, f.err }

// fakeRBAC is an rbacStore that returns canned values and records the
// AssignRole arguments so tests can assert the grantedBy plumbing.
type fakeRBAC struct {
	hasAllowed bool
	hasErr     error
	// hasFn, when set, decides per call (permission, scopeType, scopeID) —
	// for tests that need scope-sensitive answers (e.g. channel vs collective).
	hasFn      func(permission, scopeType, scopeID string) (bool, error)
	roleID     string
	resolveErr error
	assignErr  error
	revoked    int64
	revokeErr  error

	assignCalled bool
	assignArgs   [6]string // partnerID, roleID, scopeType, scopeID, collectiveID, grantedBy

	nativeAllowed   bool
	nativeErr       error
	nativeSetCalled bool
	nativeSetTo     bool
	nativeSetErr    error

	assignments []RoleAssignment
	listErr     error
}

func (f *fakeRBAC) HasPermission(_ context.Context, _, _, permission, scopeType, scopeID string) (bool, error) {
	if f.hasFn != nil {
		return f.hasFn(permission, scopeType, scopeID)
	}
	return f.hasAllowed, f.hasErr
}
func (f *fakeRBAC) ResolveRole(_ context.Context, _, _ string) (string, error) {
	return f.roleID, f.resolveErr
}
func (f *fakeRBAC) AssignRole(_ context.Context, partnerID, roleID, scopeType, scopeID, collectiveID, grantedBy string) error {
	f.assignCalled = true
	f.assignArgs = [6]string{partnerID, roleID, scopeType, scopeID, collectiveID, grantedBy}
	return f.assignErr
}
func (f *fakeRBAC) RevokeRole(_ context.Context, _, _, _, _, _ string) (int64, error) {
	return f.revoked, f.revokeErr
}
func (f *fakeRBAC) ListAssignments(_ context.Context, _, _ string) ([]RoleAssignment, error) {
	return f.assignments, f.listErr
}
func (f *fakeRBAC) CollectiveAllowsNative(_ context.Context, _ string) (bool, error) {
	return f.nativeAllowed, f.nativeErr
}
func (f *fakeRBAC) SetCollectiveNativeAllowed(_ context.Context, _ string, allowed bool) error {
	f.nativeSetCalled = true
	f.nativeSetTo = allowed
	return f.nativeSetErr
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("response body not JSON: %v (%q)", err, rec.Body.String())
	}
	return m
}

// --- requireCaller (token-derived: reads the verified partner from context) -

func TestRequireCaller(t *testing.T) {
	const valid = "00000000-0000-0000-0000-000000000001"
	// caller carries the value the auth middleware would stamp; "" means no
	// verified identity present (request never went through the middleware).
	cases := []struct {
		name       string
		caller     string
		want       string
		wantStatus int
	}{
		{"missing identity → 401", "", "", http.StatusUnauthorized},
		{"non-uuid identity → 401", "nope", "", http.StatusUnauthorized},
		{"valid uuid", valid, valid, http.StatusOK}, // no write on success → default 200
	}
	s := &server{logger: discardLogger()}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.caller != "" {
				r = r.WithContext(context.WithValue(r.Context(), ctxKeyPartnerID, tc.caller))
			}
			got := s.requireCaller(rec, r)
			if got != tc.want {
				t.Errorf("requireCaller = %q, want %q", got, tc.want)
			}
			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

// --- requireCollective (delegates to collectiveResolver) --------------------

func TestRequireCollective(t *testing.T) {
	t.Run("no verified collective in context writes 401", func(t *testing.T) {
		// The tenant must come from the verified JWT context — a ?collective_id=
		// query param is NOT honoured, so this fails closed rather than resolving it.
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/?collective_id=c0", nil)
		if got := s.requireCollective(rec, req); got != "" {
			t.Errorf("requireCollective = %q, want \"\"", got)
		}
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("resolver error writes 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{err: errors.New("unknown collective")}}
		rec := httptest.NewRecorder()
		req := withSlug(httptest.NewRequest(http.MethodGet, "/", nil), "bogus")
		if got := s.requireCollective(rec, req); got != "" {
			t.Errorf("requireCollective = %q, want \"\"", got)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("resolved id returned, no write", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}}
		rec := httptest.NewRecorder()
		req := withSlug(httptest.NewRequest(http.MethodGet, "/", nil), "c0")
		if got := s.requireCollective(rec, req); got != "c-uuid" {
			t.Errorf("requireCollective = %q, want c-uuid", got)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want 200 (untouched)", rec.Code)
		}
	})
}

// --- requirePermission (delegates to rbacStore.HasPermission) ---------------

func TestRequirePermission(t *testing.T) {
	cases := []struct {
		name       string
		store      *fakeRBAC
		wantOK     bool
		wantStatus int
	}{
		{"check error → 500", &fakeRBAC{hasErr: errors.New("db down")}, false, http.StatusInternalServerError},
		{"denied → 403", &fakeRBAC{hasAllowed: false}, false, http.StatusForbidden},
		{"allowed → true, no write", &fakeRBAC{hasAllowed: true}, true, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &server{logger: discardLogger(), rbac: tc.store}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			got := s.requirePermission(rec, req, "c0", "p1", "agent.invoke", "workspace", "w1")
			if got != tc.wantOK {
				t.Errorf("requirePermission = %v, want %v", got, tc.wantOK)
			}
			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

// --- handlePermissionCheck --------------------------------------------------

func TestHandlePermissionCheck(t *testing.T) {
	const okQuery = "/v1/permissions/check?collective_id=c0&partner_id=p1&permission=agent.invoke&scope_type=workspace&scope_id=w1"

	t.Run("unknown collective → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{err: errors.New("unknown")}, acl: &fakeACLStore{}, rbac: &fakeRBAC{}}
		rec := httptest.NewRecorder()
		s.handlePermissionCheck(rec, withSlug(httptest.NewRequest(http.MethodGet, okQuery, nil), "c0"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing params → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{}}
		rec := httptest.NewRecorder()
		s.handlePermissionCheck(rec, withSlug(httptest.NewRequest(http.MethodGet, "/v1/permissions/check?collective_id=c0&partner_id=p1", nil), "c0"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("check error → 500", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasErr: errors.New("boom")}}
		rec := httptest.NewRecorder()
		s.handlePermissionCheck(rec, withSlug(httptest.NewRequest(http.MethodGet, okQuery, nil), "c0"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("allowed → 200 allowed:true", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasAllowed: true}}
		rec := httptest.NewRecorder()
		s.handlePermissionCheck(rec, withSlug(httptest.NewRequest(http.MethodGet, okQuery, nil), "c0"))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := decodeBody(t, rec)["allowed"]; got != true {
			t.Errorf("allowed = %v, want true", got)
		}
	})
	t.Run("denied → 200 allowed:false", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasAllowed: false}}
		rec := httptest.NewRecorder()
		s.handlePermissionCheck(rec, withSlug(httptest.NewRequest(http.MethodGet, okQuery, nil), "c0"))
		if got := decodeBody(t, rec)["allowed"]; got != false {
			t.Errorf("allowed = %v, want false", got)
		}
	})
}

// --- handleAssignPartnerRole --------------------------------------------------

// tUUID is a UUID-shaped path target: resolvePartnerRef short-circuits on it,
// so most subtests need no workspaces fake.
const tUUID = "22222222-2222-2222-2222-222222222222" // ≠ vCaller, so tUUID reads are never self-reads

func roleReq(slug, scopeType, scopeID, grantedBy string) string {
	b, _ := json.Marshal(partnerRoleRequest{
		RoleSlug: slug, ScopeType: scopeType, ScopeID: scopeID, GrantedBy: grantedBy,
	})
	return string(b)
}

func assignReq(target, body string) *http.Request {
	return req(http.MethodPost, "/v1/partners/"+target+"/roles", body, map[string]string{"username": target})
}

func TestHandleAssignPartnerRole(t *testing.T) {
	goodBody := roleReq("workspace.co_admin", "workspace", "w1", "admin1")

	t.Run("unknown collective → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{err: errors.New("unknown")}, acl: &fakeACLStore{}, rbac: &fakeRBAC{}}
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v1/partners/"+tUUID+"/roles", strings.NewReader(goodBody))
		r.SetPathValue("username", tUUID)
		s.handleAssignPartnerRole(rec, withSlug(r, "c0"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("unknown username → 404", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{},
			workspaces: &fakeWorkspaceStore{partnerErr: errors.New("no rows")}, rbac: &fakeRBAC{}}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq("nobody", goodBody))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{}}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq(tUUID, "{not json"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing fields → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{}}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq(tUUID, roleReq("", "workspace", "w1", "")))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("workspace scope without scope_id → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{}}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq(tUUID, roleReq("workspace.co_admin", "workspace", "", "")))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("no caller (unauth token) → 401", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasAllowed: true}}
		rec := httptest.NewRecorder()
		// httptest.NewRequest carries no caller context (requireCaller fails).
		r := httptest.NewRequest(http.MethodPost, "/v1/partners/"+tUUID+"/roles", strings.NewReader(goodBody))
		r.SetPathValue("username", tUUID)
		s.handleAssignPartnerRole(rec, withSlug(r, "c0"))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("caller lacks authority over scope → 403", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasAllowed: false, roleID: "r1"}}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq(tUUID, goodBody))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("unknown scope_type → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasAllowed: true}}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq(tUUID, roleReq("x.role", "galaxy", "s1", "")))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("collective-scoped grant: admin (collective_admin:grant) → 200, scope_id from token", func(t *testing.T) {
		store := &fakeRBAC{hasAllowed: true, roleID: "r1"}
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: store}
		rec := httptest.NewRecorder()
		// No scope_id in the body — collective scope derives it from the JWT.
		s.handleAssignPartnerRole(rec, assignReq(tUUID, roleReq("collective.admin", "collective", "", "admin1")))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !store.assignCalled {
			t.Fatal("AssignRole not called on an authorized collective-scoped grant")
		}
		if store.assignArgs[3] != "c-uuid" {
			t.Errorf("scope_id = %q, want the token-derived collective uuid", store.assignArgs[3])
		}
	})
	t.Run("collective-scoped grant: non-admin → 403 (closes the self-grant hole)", func(t *testing.T) {
		store := &fakeRBAC{hasAllowed: false}
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: store}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq(tUUID, roleReq("collective.admin", "collective", "c-uuid", "")))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if store.assignCalled {
			t.Fatal("AssignRole must NOT run for an unauthorized self-grant")
		}
	})
	t.Run("role not found → 404", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasAllowed: true, resolveErr: errors.New("no rows")}}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq(tUUID, goodBody))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("assign error → 500", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasAllowed: true, roleID: "r1", assignErr: errors.New("boom")}}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq(tUUID, goodBody))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200; target, grantedBy plumbed through", func(t *testing.T) {
		store := &fakeRBAC{hasAllowed: true, roleID: "r1"}
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: store}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq(tUUID, goodBody))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !store.assignCalled {
			t.Fatal("AssignRole was not called")
		}
		// target from the path, resolved role id and collective uuid, and the
		// optional grantedBy must all reach the store.
		if store.assignArgs[0] != tUUID || store.assignArgs[1] != "r1" || store.assignArgs[4] != "c-uuid" || store.assignArgs[5] != "admin1" {
			t.Errorf("AssignRole args = %v, want target=%s roleID=r1 collective=c-uuid grantedBy=admin1", store.assignArgs, tUUID)
		}
	})
	t.Run("username target resolves through the workspace store", func(t *testing.T) {
		store := &fakeRBAC{hasAllowed: true, roleID: "r1"}
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{},
			workspaces: &fakeWorkspaceStore{partnerID: "p-resolved"}, rbac: store}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq("kai", goodBody))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if store.assignArgs[0] != "p-resolved" {
			t.Errorf("target = %q, want the resolved partner id", store.assignArgs[0])
		}
	})
}

// --- handleRevokePartnerRole ----------------------------------------------------

func revokeReq(target, slug, query string) *http.Request {
	return req(http.MethodDelete, "/v1/partners/"+target+"/roles/"+slug+query, "",
		map[string]string{"username": target, "slug": slug})
}

func TestHandleRevokePartnerRole(t *testing.T) {
	t.Run("missing scope_type → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{}}
		rec := httptest.NewRecorder()
		s.handleRevokePartnerRole(rec, revokeReq(tUUID, "workspace.co_admin", ""))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("workspace scope without scope_id → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{}}
		rec := httptest.NewRecorder()
		s.handleRevokePartnerRole(rec, revokeReq(tUUID, "workspace.co_admin", "?scope_type=workspace"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("caller lacks authority over scope → 403", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasAllowed: false}}
		rec := httptest.NewRecorder()
		s.handleRevokePartnerRole(rec, revokeReq(tUUID, "workspace.co_admin", "?scope_type=workspace&scope_id=w1"))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("revoke error → 500", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasAllowed: true, revokeErr: errors.New("boom")}}
		rec := httptest.NewRecorder()
		s.handleRevokePartnerRole(rec, revokeReq(tUUID, "workspace.co_admin", "?scope_type=workspace&scope_id=w1"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 with removed count; collective scope_id from token", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasAllowed: true, revoked: 2}}
		rec := httptest.NewRecorder()
		s.handleRevokePartnerRole(rec, revokeReq(tUUID, "collective.admin", "?scope_type=collective"))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := decodeBody(t, rec)["removed"]; got != float64(2) {
			t.Errorf("removed = %v, want 2", got)
		}
	})
}

// --- handleListPartnerRoles -----------------------------------------------------

func TestHandleListPartnerRoles(t *testing.T) {
	listReq := func(target string) *http.Request {
		return req(http.MethodGet, "/v1/partners/"+target+"/roles", "", map[string]string{"username": target})
	}

	t.Run("self-read → 200 bare array", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{},
			rbac: &fakeRBAC{assignments: []RoleAssignment{{RoleSlug: "collective.member", ScopeType: "collective", ScopeID: "c-uuid"}}}}
		rec := httptest.NewRecorder()
		// req() stamps vCaller as the caller; reading vCaller's own roles.
		s.handleListPartnerRoles(rec, listReq(vCaller))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var out []map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out) != 1 {
			t.Fatalf("body = %s, want a 1-element bare array", rec.Body.String())
		}
		if out[0]["role_slug"] != "collective.member" {
			t.Errorf("role_slug = %v", out[0]["role_slug"])
		}
	})
	t.Run("reading another partner without authority → 403", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{}, rbac: &fakeRBAC{hasAllowed: false}}
		rec := httptest.NewRecorder()
		s.handleListPartnerRoles(rec, listReq(tUUID))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("reading another partner as role-admin → 200", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{},
			rbac: &fakeRBAC{hasAllowed: true, assignments: []RoleAssignment{}}}
		rec := httptest.NewRecorder()
		s.handleListPartnerRoles(rec, listReq(tUUID))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{},
			rbac: &fakeRBAC{hasAllowed: true, listErr: errors.New("boom")}}
		rec := httptest.NewRecorder()
		s.handleListPartnerRoles(rec, listReq(tUUID))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

// --- pgxRBACStore.HasPermission argument guard (no DB needed) ----------------

func TestPgxRBACStoreHasPermissionGuard(t *testing.T) {
	store := pgxRBACStore{pool: nil} // guard returns before touching the pool
	cases := []struct {
		name                                          string
		collective, partner, perm, scopeType, scopeID string
	}{
		{"empty collective", "", "p", "x", "workspace", "w"},
		{"empty partner", "c", "", "x", "workspace", "w"},
		{"empty permission", "c", "p", "", "workspace", "w"},
		{"empty scopeType", "c", "p", "x", "", "w"},
		{"empty scopeID", "c", "p", "x", "workspace", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := store.HasPermission(context.Background(), tc.collective, tc.partner, tc.perm, tc.scopeType, tc.scopeID)
			if ok || err == nil {
				t.Errorf("HasPermission(%s) = (%v, %v), want (false, error)", tc.name, ok, err)
			}
		})
	}
}

func TestHandleAssignPartnerRole_AssociatesCannotHoldCollectiveRoles(t *testing.T) {

	t.Run("collective.admin to an associate → 403, AssignRole never called", func(t *testing.T) {
		store := &fakeRBAC{hasAllowed: true, roleID: "r1"}
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"},
			acl:        &fakeACLStore{associateTiers: map[string]bool{"assoc-1": true}},
			workspaces: &fakeWorkspaceStore{partnerID: "assoc-1"}, rbac: store}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq("assoc-1", roleReq("collective.admin", "collective", "c-uuid", "admin1")))
		if rec.Code != http.StatusForbidden || store.assignCalled {
			t.Fatalf("code=%d assignCalled=%v, want 403 + no assign", rec.Code, store.assignCalled)
		}
	})
	t.Run("collective.member baseline to an associate is allowed", func(t *testing.T) {
		store := &fakeRBAC{hasAllowed: true, roleID: "r2"}
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"},
			acl:        &fakeACLStore{associateTiers: map[string]bool{"assoc-1": true}},
			workspaces: &fakeWorkspaceStore{partnerID: "assoc-1"}, rbac: store}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq("assoc-1", roleReq("collective.member", "collective", "c-uuid", "admin1")))
		if rec.Code != http.StatusOK || !store.assignCalled {
			t.Fatalf("code=%d assignCalled=%v, want 200 + assigned", rec.Code, store.assignCalled)
		}
	})
	t.Run("workspace-scoped roles are untouched by the tier guard", func(t *testing.T) {
		store := &fakeRBAC{hasAllowed: true, roleID: "r3"}
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"},
			acl:        &fakeACLStore{associateTiers: map[string]bool{"assoc-1": true}},
			workspaces: &fakeWorkspaceStore{partnerID: "assoc-1"}, rbac: store}
		rec := httptest.NewRecorder()
		s.handleAssignPartnerRole(rec, assignReq("assoc-1", roleReq("workspace.co_admin", "workspace", "w1", "admin1")))
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d, want 200", rec.Code)
		}
	})
}
