package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// profileServer stands in for Keycloak's /users/profile endpoint. It holds a
// mutable policy value so a GET reflects whatever the last PUT wrote — enough to
// exercise the enable (changed / no-op) and verify (pass / fail) decisions
// without a live Keycloak.
func profileServer(t *testing.T, initialPolicy string) (*httptest.Server, *string) {
	t.Helper()
	policy := initialPolicy
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			body := map[string]any{"attributes": []any{}, "groups": []any{}}
			if policy != "" {
				body["unmanagedAttributePolicy"] = policy
			}
			_ = json.NewEncoder(w).Encode(body)
		case http.MethodPut:
			var in map[string]any
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if p, ok := in["unmanagedAttributePolicy"].(string); ok {
				policy = p
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &policy
}

func newTestClient(base string) *keycloakClient {
	return &keycloakClient{base: base, realm: "collective", http: &http.Client{}}
}

func TestEnableUnmanagedAttributes_FromUnset(t *testing.T) {
	srv, policy := profileServer(t, "") // unset, like a fresh import
	kc := newTestClient(srv.URL)

	changed, err := kc.EnableUnmanagedAttributes(context.Background())
	if err != nil {
		t.Fatalf("EnableUnmanagedAttributes: %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true when policy was unset")
	}
	if *policy != "ADMIN_EDIT" {
		t.Fatalf("policy = %q, want ADMIN_EDIT", *policy)
	}
	// Verify-after must now pass.
	if err := kc.VerifyUnmanagedAttributes(context.Background()); err != nil {
		t.Fatalf("VerifyUnmanagedAttributes after enable: %v", err)
	}
}

func TestEnableUnmanagedAttributes_Idempotent(t *testing.T) {
	srv, _ := profileServer(t, "ADMIN_EDIT") // already set
	kc := newTestClient(srv.URL)

	changed, err := kc.EnableUnmanagedAttributes(context.Background())
	if err != nil {
		t.Fatalf("EnableUnmanagedAttributes: %v", err)
	}
	if changed {
		t.Fatalf("expected changed=false when policy was already ADMIN_EDIT")
	}
}

func TestVerifyUnmanagedAttributes_FailsWhenUnset(t *testing.T) {
	srv, _ := profileServer(t, "") // never set
	kc := newTestClient(srv.URL)

	if err := kc.VerifyUnmanagedAttributes(context.Background()); err == nil {
		t.Fatalf("expected verify to fail when policy is unset")
	}
}

func TestEnableUnmanagedAttributes_ReadAndWriteFailures(t *testing.T) {
	t.Run("read fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		t.Cleanup(srv.Close)
		kc := newTestClient(srv.URL)
		if _, err := kc.EnableUnmanagedAttributes(context.Background()); err == nil ||
			!strings.Contains(err.Error(), "read user profile config") {
			t.Fatalf("expected read failure surfaced, got %v", err)
		}
	})
	t.Run("write fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`{}`)) // policy unset → a PUT follows
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		}))
		t.Cleanup(srv.Close)
		kc := newTestClient(srv.URL)
		if _, err := kc.EnableUnmanagedAttributes(context.Background()); err == nil ||
			!strings.Contains(err.Error(), "set unmanagedAttributePolicy") {
			t.Fatalf("expected write failure surfaced, got %v", err)
		}
	})
}

// realmServer is profileServer plus the master-realm token endpoint — the full
// surface runRealmInit touches.
func realmServer(t *testing.T, initialPolicy string) (*httptest.Server, *string) {
	t.Helper()
	policy := initialPolicy
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/realms/master/protocol/openid-connect/token":
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "admin-tok"})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/clients"):
			// ADR-0121 mapper reconcile: no clients → a clean no-op (the provisioner
			// client reconcile is skipped here since the test sets no secret).
			_, _ = w.Write([]byte("[]"))
		case r.Method == http.MethodGet:
			body := map[string]any{}
			if policy != "" {
				body["unmanagedAttributePolicy"] = policy
			}
			_ = json.NewEncoder(w).Encode(body)
		case r.Method == http.MethodPut:
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			if p, ok := in["unmanagedAttributePolicy"].(string); ok {
				policy = p
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &policy
}

func TestRunRealmInit_EnablesAndVerifies(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	srv, policy := realmServer(t, "") // fresh import: policy unset

	if err := runRealmInit(context.Background(), []string{"-keycloak-base", srv.URL}); err != nil {
		t.Fatalf("runRealmInit: %v", err)
	}
	if *policy != "ADMIN_EDIT" {
		t.Fatalf("policy = %q, want ADMIN_EDIT", *policy)
	}
	// Idempotent: a second run is a clean no-op.
	if err := runRealmInit(context.Background(), []string{"-keycloak-base", srv.URL}); err != nil {
		t.Fatalf("second runRealmInit: %v", err)
	}
}

func TestRunRealmInit_ArgumentErrors(t *testing.T) {
	t.Run("empty realm", func(t *testing.T) {
		t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
		err := runRealmInit(context.Background(), []string{"-realm", "  "})
		if err == nil || !strings.Contains(err.Error(), "--realm") {
			t.Fatalf("expected empty-realm error, got %v", err)
		}
	})
	t.Run("missing admin password", func(t *testing.T) {
		t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "")
		err := runRealmInit(context.Background(), nil)
		if err == nil || !strings.Contains(err.Error(), "KEYCLOAK_ADMIN_PASSWORD") {
			t.Fatalf("expected missing-password error, got %v", err)
		}
	})
}
