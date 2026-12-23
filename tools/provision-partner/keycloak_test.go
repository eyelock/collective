package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestNewKeycloakClient_MintsAdminToken(t *testing.T) {
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/realms/master/protocol/openid-connect/token" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = r.ParseForm()
		form = r.PostForm
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "admin-tok"})
	}))
	t.Cleanup(srv.Close)

	cfg := config{keycloakBase: srv.URL + "/", realm: "c0", clientID: "collective-platform",
		adminUser: "admin", adminPass: "pw"}
	kc, err := newKeycloakClient(context.Background(), cfg)
	if err != nil {
		t.Fatalf("newKeycloakClient: %v", err)
	}
	if kc.token != "admin-tok" {
		t.Fatalf("token = %q, want admin-tok", kc.token)
	}
	// The admin grant must go through admin-cli with the supplied creds.
	if form.Get("grant_type") != "password" || form.Get("client_id") != "admin-cli" ||
		form.Get("username") != "admin" || form.Get("password") != "pw" {
		t.Fatalf("admin grant form wrong: %v", form)
	}
}

func TestNewKeycloakClient_FailsClosedOnBadCreds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Invalid user credentials"}`))
	}))
	t.Cleanup(srv.Close)

	cfg := config{keycloakBase: srv.URL, realm: "c0", adminUser: "admin", adminPass: "wrong"}
	_, err := newKeycloakClient(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "authenticate to Keycloak admin") {
		t.Fatalf("expected authenticate error, got %v", err)
	}
	if !strings.Contains(err.Error(), "Invalid user credentials") {
		t.Fatalf("expected Keycloak's reason surfaced, got %v", err)
	}
}

func TestMintUserToken_UsesRealmClientAndUserCreds(t *testing.T) {
	var gotPath string
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = r.ParseForm()
		form = r.PostForm
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "user-tok"})
	}))
	t.Cleanup(srv.Close)

	kc := &keycloakClient{base: srv.URL, realm: "c0", client: "collective-platform", http: srv.Client()}
	tok, err := kc.MintUserToken(context.Background(), "priya", "pw")
	if err != nil {
		t.Fatalf("MintUserToken: %v", err)
	}
	if tok != "user-tok" {
		t.Fatalf("token = %q, want user-tok", tok)
	}
	if gotPath != "/realms/c0/protocol/openid-connect/token" {
		t.Fatalf("path = %q, want the collective realm token endpoint", gotPath)
	}
	if form.Get("client_id") != "collective-platform" || form.Get("username") != "priya" {
		t.Fatalf("user grant form wrong: %v", form)
	}
}

func TestPasswordGrant_Errors(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantSub string
	}{
		{"non-200 surfaces the Keycloak reason", http.StatusUnauthorized,
			`{"error":"invalid_grant","error_description":"Invalid user credentials"}`, "Invalid user credentials"},
		{"200 without a token", http.StatusOK, `{}`, "no access_token"},
		{"200 with a non-JSON body", http.StatusOK, `not-json`, "decode token response"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			t.Cleanup(srv.Close)
			kc := &keycloakClient{base: srv.URL, realm: "c0", http: srv.Client()}
			_, err := kc.passwordGrant(context.Background(), srv.URL+"/token", url.Values{})
			if err == nil || !strings.Contains(err.Error(), c.wantSub) {
				t.Fatalf("expected error containing %q, got %v", c.wantSub, err)
			}
		})
	}
}

// adminServer fakes the /admin/realms/c0/users surface: lookup, create,
// delete. The bearer token is checked on every call — a request without the
// admin token must never succeed silently in a test.
func adminServer(t *testing.T, handler http.HandlerFunc) *keycloakClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer admin-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return &keycloakClient{base: srv.URL, realm: "c0", http: srv.Client(), token: "admin-tok"}
}

func TestUserByUsername(t *testing.T) {
	t.Run("found", func(t *testing.T) {
		kc := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("exact") != "true" || r.URL.Query().Get("username") != "priya" {
				t.Errorf("query = %v, want exact=true&username=priya", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`[{"id":"u-1"}]`))
		})
		id, err := kc.UserByUsername(context.Background(), "priya")
		if err != nil || id != "u-1" {
			t.Fatalf("UserByUsername = (%q, %v), want (u-1, nil)", id, err)
		}
	})
	t.Run("absent", func(t *testing.T) {
		kc := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[]`))
		})
		id, err := kc.UserByUsername(context.Background(), "ghost")
		if err != nil || id != "" {
			t.Fatalf("UserByUsername = (%q, %v), want (\"\", nil)", id, err)
		}
	})
	t.Run("error status", func(t *testing.T) {
		kc := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"unknown_error"}`))
		})
		if _, err := kc.UserByUsername(context.Background(), "priya"); err == nil ||
			!strings.Contains(err.Error(), "403") {
			t.Fatalf("expected 403 error, got %v", err)
		}
	})
}

func TestCreateUser(t *testing.T) {
	t.Run("id from Location header", func(t *testing.T) {
		var got kcUser
		kc := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&got)
			w.Header().Set("Location", "http://kc/admin/realms/c0/users/kc-42")
			w.WriteHeader(http.StatusCreated)
		})
		id, err := kc.CreateUser(context.Background(), kcUser{Username: "priya", LastName: "Nadkarni"})
		if err != nil || id != "kc-42" {
			t.Fatalf("CreateUser = (%q, %v), want (kc-42, nil)", id, err)
		}
		if got.Username != "priya" || got.LastName != "Nadkarni" {
			t.Fatalf("posted user wrong: %+v", got)
		}
	})
	t.Run("falls back to lookup when Location absent", func(t *testing.T) {
		kc := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
				return
			}
			_, _ = w.Write([]byte(`[{"id":"kc-77"}]`))
		})
		id, err := kc.CreateUser(context.Background(), kcUser{Username: "priya"})
		if err != nil || id != "kc-77" {
			t.Fatalf("CreateUser = (%q, %v), want (kc-77, nil)", id, err)
		}
	})
	t.Run("conflict surfaces Keycloak's message", func(t *testing.T) {
		kc := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"errorMessage":"User exists with same username"}`))
		})
		if _, err := kc.CreateUser(context.Background(), kcUser{Username: "priya"}); err == nil ||
			!strings.Contains(err.Error(), "User exists with same username") {
			t.Fatalf("expected conflict message, got %v", err)
		}
	})
}

func TestDeleteUser(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusOK} {
		kc := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete || !strings.HasSuffix(r.URL.Path, "/users/kc-1") {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			w.WriteHeader(status)
		})
		if err := kc.DeleteUser(context.Background(), "kc-1"); err != nil {
			t.Fatalf("DeleteUser with %d: %v", status, err)
		}
	}
	kc := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"User not found"}`))
	})
	if err := kc.DeleteUser(context.Background(), "kc-1"); err == nil ||
		!strings.Contains(err.Error(), "User not found") {
		t.Fatalf("expected not-found error, got %v", err)
	}
}

func TestErrorDescription(t *testing.T) {
	long := strings.Repeat("x", 250)
	cases := []struct {
		name, body, want string
	}{
		{"errorMessage wins", `{"errorMessage":"boom","error":"e"}`, "boom"},
		{"error_description next", `{"error_description":"desc","error":"e"}`, "desc"},
		{"error last", `{"error":"invalid_grant"}`, "invalid_grant"},
		{"raw body fallback", `plain text`, "plain text"},
		{"long raw body trimmed", long, long[:200] + "…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := errorDescription([]byte(c.body)); got != c.want {
				t.Fatalf("errorDescription = %q, want %q", got, c.want)
			}
		})
	}
}
