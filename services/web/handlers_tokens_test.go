package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestHandleTokenCreate(t *testing.T) {
	t.Run("success without back → default redirect", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/workspaces/alice/tokens", http.StatusOK,
			`{"token":"tok-abc","id":"t1","name":"laptop","scope":"workspace:read"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleTokenCreate,
			ctxReq(http.MethodPost, "/workspaces/alice/tokens", "name=laptop&scope=workspace%3Aread",
				map[string]string{"slug": "alice"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "/workspaces/alice/tokens") {
			t.Errorf("Location = %q; want default tokens path", loc)
		}
		if strings.Contains(loc, "tok-abc") {
			t.Errorf("Location = %q; the token must not be in it", loc)
		}
	})

	t.Run("success with back containing ? → back unchanged", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/workspaces/alice/tokens", http.StatusOK,
			`{"token":"tok-xyz","id":"t2","name":"ci","scope":"workspace:read"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleTokenCreate,
			ctxReq(http.MethodPost, "/workspaces/alice/tokens",
				"name=ci&scope=workspace%3Aread&back=/profile?tab=pat",
				map[string]string{"slug": "alice"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "/profile?tab=pat") {
			t.Errorf("Location = %q; want back URL", loc)
		}
		if strings.Contains(loc, "tok-xyz") {
			t.Errorf("Location = %q; the token must not be in it", loc)
		}
	})

	t.Run("success with back without ? → back unchanged", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/workspaces/alice/tokens", http.StatusOK,
			`{"token":"tok-def","id":"t3","name":"cli","scope":"workspace:read"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleTokenCreate,
			ctxReq(http.MethodPost, "/workspaces/alice/tokens",
				"name=cli&scope=workspace%3Aread&back=/profile",
				map[string]string{"slug": "alice"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if loc != "/profile" {
			t.Errorf("Location = %q; want /profile", loc)
		}
	})

	t.Run("registry error → renders page with error", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/workspaces/alice/tokens", http.StatusBadRequest,
			`{"error":"name required"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleTokenCreate,
			ctxReq(http.MethodPost, "/workspaces/alice/tokens", "name=&scope=workspace%3Aread",
				map[string]string{"slug": "alice"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d; want 200 (error page)", rec.Code)
		}
	})

	// The form's <input type="datetime-local"> sends "2006-01-02T15:04" (no zone);
	// the handler normalises it to RFC3339 before forwarding to the registry.
	t.Run("datetime-local expires_at → normalised to RFC3339", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/workspaces/alice/tokens", http.StatusOK,
			`{"token":"tok-exp","id":"t4","name":"k","scope":"workspace:read"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleTokenCreate,
			ctxReq(http.MethodPost, "/workspaces/alice/tokens",
				"name=k&scope=workspace%3Aread&expires_at=2027-01-01T00:00",
				map[string]string{"slug": "alice"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		call := reg.lastTo(http.MethodPost, "/v1/workspaces/alice/tokens")
		if call == nil {
			t.Fatal("no POST to registry tokens")
		}
		if !strings.Contains(string(call.body), `"expires_at":"2027-01-01T00:00:00Z"`) {
			t.Errorf("expires_at not normalised to RFC3339; body = %s", call.body)
		}
	})
}

func TestHandleTokenRevoke(t *testing.T) {
	t.Run("revoke without back → default redirect", func(t *testing.T) {
		reg := newFake().on(http.MethodDelete, "/v1/workspaces/alice/tokens/t1", http.StatusOK, `{}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleTokenRevoke,
			ctxReq(http.MethodPost, "/workspaces/alice/tokens/t1/revoke", "",
				map[string]string{"slug": "alice", "id": "t1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "/workspaces/alice/tokens") {
			t.Errorf("Location = %q; want default tokens path", loc)
		}
	})

	t.Run("revoke with back → redirects there", func(t *testing.T) {
		reg := newFake().on(http.MethodDelete, "/v1/workspaces/alice/tokens/t1", http.StatusOK, `{}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleTokenRevoke,
			ctxReq(http.MethodPost, "/workspaces/alice/tokens/t1/revoke", "back=/profile?tab=pat",
				map[string]string{"slug": "alice", "id": "t1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if loc != "/profile?tab=pat" {
			t.Errorf("Location = %q; want /profile?tab=pat", loc)
		}
	})
}
