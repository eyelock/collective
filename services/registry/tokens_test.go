package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const tokenTestCallerID = "00000000-0000-0000-0000-000000000001"

func tokenRequest(method, path, body string) *http.Request {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	ctx := context.WithValue(r.Context(), ctxKeyPartnerID, tokenTestCallerID)
	ctx = context.WithValue(ctx, ctxKeyCollectiveSlug, "c1")
	return r.WithContext(ctx)
}

type fakeTokenStore struct {
	createFn func(ctx context.Context, partnerID, name, scope, tokenHash string, expiresAt *time.Time) (TokenRow, error)
	listFn   func(ctx context.Context, partnerID string) ([]TokenRow, error)
	revokeFn func(ctx context.Context, tokenID, partnerID string) (int64, error)
	lookupFn func(ctx context.Context, tokenHash string) (string, error)
	evalsFn  func(ctx context.Context, tokenHash string) (*evalsTokenOwner, error)
}

func (f *fakeTokenStore) LookupEvalsToken(ctx context.Context, tokenHash string) (*evalsTokenOwner, error) {
	return f.evalsFn(ctx, tokenHash)
}

func (f *fakeTokenStore) CreateToken(ctx context.Context, partnerID, name, scope, tokenHash string, expiresAt *time.Time) (TokenRow, error) {
	return f.createFn(ctx, partnerID, name, scope, tokenHash, expiresAt)
}
func (f *fakeTokenStore) ListTokens(ctx context.Context, partnerID string) ([]TokenRow, error) {
	return f.listFn(ctx, partnerID)
}
func (f *fakeTokenStore) RevokeToken(ctx context.Context, tokenID, partnerID string) (int64, error) {
	return f.revokeFn(ctx, tokenID, partnerID)
}
func (f *fakeTokenStore) LookupToken(ctx context.Context, tokenHash string) (string, error) {
	return f.lookupFn(ctx, tokenHash)
}

func tokenServer(ts *fakeTokenStore) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{hasAllowed: true},
		workspaces:  happyWsStore(),
		tokens:      ts,
	}
}

func TestHandleCreateToken_Success(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ts := &fakeTokenStore{
		createFn: func(_ context.Context, _, name, scope, _ string, _ *time.Time) (TokenRow, error) {
			return TokenRow{ID: "tok-1", Name: name, Scope: scope, CreatedAt: now}, nil
		},
	}
	r := tokenRequest("POST", "/v1/workspaces/my-ws/tokens", `{"name":"ci-token","scope":"workspace:read"}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	tokenServer(ts).handleCreateToken(w, r)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	token, ok := resp["token"].(string)
	if !ok || !strings.HasPrefix(token, "cpt_") {
		t.Fatalf("expected cpt_ prefixed token, got %v", resp["token"])
	}
}

func TestHandleCreateToken_DefaultScope(t *testing.T) {
	ts := &fakeTokenStore{
		createFn: func(_ context.Context, _, _, scope, _ string, _ *time.Time) (TokenRow, error) {
			return TokenRow{ID: "tok-2", Name: "t", Scope: scope, CreatedAt: time.Now()}, nil
		},
	}
	r := tokenRequest("POST", "/v1/workspaces/my-ws/tokens", `{"name":"t"}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	tokenServer(ts).handleCreateToken(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleCreateToken_WithExpiry(t *testing.T) {
	ts := &fakeTokenStore{
		createFn: func(_ context.Context, _, _, _ string, _ string, exp *time.Time) (TokenRow, error) {
			if exp == nil {
				return TokenRow{}, nil // unexpected
			}
			return TokenRow{ID: "tok-3", Name: "t", Scope: "workspace:read", CreatedAt: time.Now(), ExpiresAt: exp}, nil
		},
	}
	future := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	r := tokenRequest("POST", "/v1/workspaces/my-ws/tokens", `{"name":"t","expires_at":"`+future+`"}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	tokenServer(ts).handleCreateToken(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleCreateToken_MissingName(t *testing.T) {
	r := tokenRequest("POST", "/v1/workspaces/my-ws/tokens", `{}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	tokenServer(&fakeTokenStore{}).handleCreateToken(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleCreateToken_InvalidExpiry(t *testing.T) {
	r := tokenRequest("POST", "/v1/workspaces/my-ws/tokens", `{"name":"t","expires_at":"not-a-date"}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	tokenServer(&fakeTokenStore{}).handleCreateToken(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleListTokens_Success(t *testing.T) {
	now := time.Now().UTC()
	ts := &fakeTokenStore{
		listFn: func(_ context.Context, _ string) ([]TokenRow, error) {
			return []TokenRow{{ID: "tok-1", Name: "ci", Scope: "workspace:read", CreatedAt: now}}, nil
		},
	}
	r := tokenRequest("GET", "/v1/workspaces/my-ws/tokens", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	tokenServer(ts).handleListTokens(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if n := len(resp["tokens"].([]any)); n != 1 {
		t.Fatalf("expected 1 token, got %d", n)
	}
}

func TestHandleListTokens_Empty(t *testing.T) {
	ts := &fakeTokenStore{
		listFn: func(_ context.Context, _ string) ([]TokenRow, error) { return nil, nil },
	}
	r := tokenRequest("GET", "/v1/workspaces/my-ws/tokens", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	tokenServer(ts).handleListTokens(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if n := len(resp["tokens"].([]any)); n != 0 {
		t.Fatalf("expected empty array, got %d items", n)
	}
}

func TestHandleRevokeToken_Success(t *testing.T) {
	ts := &fakeTokenStore{
		revokeFn: func(_ context.Context, _, _ string) (int64, error) { return 1, nil },
	}
	r := tokenRequest("DELETE", "/v1/workspaces/my-ws/tokens/tok-1", "")
	r.SetPathValue("slug", "my-ws")
	r.SetPathValue("id", "tok-1")
	w := httptest.NewRecorder()
	tokenServer(ts).handleRevokeToken(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleRevokeToken_NotFound(t *testing.T) {
	ts := &fakeTokenStore{
		revokeFn: func(_ context.Context, _, _ string) (int64, error) { return 0, nil },
	}
	r := tokenRequest("DELETE", "/v1/workspaces/my-ws/tokens/missing", "")
	r.SetPathValue("slug", "my-ws")
	r.SetPathValue("id", "missing")
	w := httptest.NewRecorder()
	tokenServer(ts).handleRevokeToken(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

// tokenServerWith lets a test override individual server fields.
func tokenServerWith(ts *fakeTokenStore, override func(*server)) *server {
	s := tokenServer(ts)
	override(s)
	return s
}

// --- error-path coverage ----------------------------------------------------

func TestHandleCreateToken_CollectiveResolveFails_Returns400(t *testing.T) {
	r := tokenRequest("POST", "/v1/workspaces/my-ws/tokens", `{"name":"t"}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	s := tokenServerWith(&fakeTokenStore{}, func(s *server) {
		s.collectives = fakeResolver{err: errors.New("not found")}
	})
	s.handleCreateToken(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on collective resolve failure, got %d", w.Code)
	}
}

func TestHandleCreateToken_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/my-ws/tokens", strings.NewReader(`{"name":"t"}`))
	r.SetPathValue("slug", "my-ws")
	// no caller stamped in context
	w := httptest.NewRecorder()
	tokenServer(&fakeTokenStore{}).handleCreateToken(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with no caller, got %d", w.Code)
	}
}

func TestHandleCreateToken_WorkspaceNotFound_Returns404(t *testing.T) {
	r := tokenRequest("POST", "/v1/workspaces/bad-ws/tokens", `{"name":"t"}`)
	r.SetPathValue("slug", "bad-ws")
	w := httptest.NewRecorder()
	s := tokenServerWith(&fakeTokenStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsErr: errors.New("not found")}
	})
	s.handleCreateToken(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on workspace not found, got %d", w.Code)
	}
}

func TestHandleCreateToken_PermissionDenied_Returns403(t *testing.T) {
	r := tokenRequest("POST", "/v1/workspaces/my-ws/tokens", `{"name":"t"}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	s := tokenServerWith(&fakeTokenStore{}, func(s *server) {
		s.rbac = &fakeRBAC{hasAllowed: false}
	})
	s.handleCreateToken(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on permission denied, got %d", w.Code)
	}
}

func TestHandleCreateToken_StoreError_Returns500(t *testing.T) {
	ts := &fakeTokenStore{
		createFn: func(_ context.Context, _, _, _, _ string, _ *time.Time) (TokenRow, error) {
			return TokenRow{}, errors.New("db error")
		},
	}
	r := tokenRequest("POST", "/v1/workspaces/my-ws/tokens", `{"name":"t"}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	tokenServer(ts).handleCreateToken(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on store error, got %d", w.Code)
	}
}

func TestHandleListTokens_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/v1/workspaces/my-ws/tokens", nil)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	tokenServer(&fakeTokenStore{}).handleListTokens(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with no caller, got %d", w.Code)
	}
}

func TestHandleListTokens_WorkspaceNotFound_Returns404(t *testing.T) {
	r := tokenRequest("GET", "/v1/workspaces/bad-ws/tokens", "")
	r.SetPathValue("slug", "bad-ws")
	w := httptest.NewRecorder()
	s := tokenServerWith(&fakeTokenStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsErr: errors.New("not found")}
	})
	s.handleListTokens(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on workspace not found, got %d", w.Code)
	}
}

func TestHandleListTokens_PermissionDenied_Returns403(t *testing.T) {
	r := tokenRequest("GET", "/v1/workspaces/my-ws/tokens", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	s := tokenServerWith(&fakeTokenStore{}, func(s *server) {
		s.rbac = &fakeRBAC{hasAllowed: false}
	})
	s.handleListTokens(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on permission denied, got %d", w.Code)
	}
}

func TestHandleListTokens_StoreError_Returns500(t *testing.T) {
	ts := &fakeTokenStore{
		listFn: func(_ context.Context, _ string) ([]TokenRow, error) {
			return nil, errors.New("db error")
		},
	}
	r := tokenRequest("GET", "/v1/workspaces/my-ws/tokens", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	tokenServer(ts).handleListTokens(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on store error, got %d", w.Code)
	}
}

func TestHandleRevokeToken_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest(http.MethodDelete, "/v1/workspaces/my-ws/tokens/tok-1", nil)
	r.SetPathValue("slug", "my-ws")
	r.SetPathValue("id", "tok-1")
	w := httptest.NewRecorder()
	tokenServer(&fakeTokenStore{}).handleRevokeToken(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with no caller, got %d", w.Code)
	}
}

func TestHandleRevokeToken_WorkspaceNotFound_Returns404(t *testing.T) {
	r := tokenRequest("DELETE", "/v1/workspaces/bad-ws/tokens/tok-1", "")
	r.SetPathValue("slug", "bad-ws")
	r.SetPathValue("id", "tok-1")
	w := httptest.NewRecorder()
	s := tokenServerWith(&fakeTokenStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsErr: errors.New("not found")}
	})
	s.handleRevokeToken(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on workspace not found, got %d", w.Code)
	}
}

func TestHandleRevokeToken_PermissionDenied_Returns403(t *testing.T) {
	r := tokenRequest("DELETE", "/v1/workspaces/my-ws/tokens/tok-1", "")
	r.SetPathValue("slug", "my-ws")
	r.SetPathValue("id", "tok-1")
	w := httptest.NewRecorder()
	s := tokenServerWith(&fakeTokenStore{}, func(s *server) {
		s.rbac = &fakeRBAC{hasAllowed: false}
	})
	s.handleRevokeToken(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on permission denied, got %d", w.Code)
	}
}

func TestHandleRevokeToken_StoreError_Returns500(t *testing.T) {
	ts := &fakeTokenStore{
		revokeFn: func(_ context.Context, _, _ string) (int64, error) {
			return 0, errors.New("db error")
		},
	}
	r := tokenRequest("DELETE", "/v1/workspaces/my-ws/tokens/tok-1", "")
	r.SetPathValue("slug", "my-ws")
	r.SetPathValue("id", "tok-1")
	w := httptest.NewRecorder()
	tokenServer(ts).handleRevokeToken(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on store error, got %d", w.Code)
	}
}
