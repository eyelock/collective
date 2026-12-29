package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// login signs in to the development stack's realm unless REALM names another.
func TestCmdLoginRealm(t *testing.T) {
	for _, tc := range []struct{ name, env, want string }{
		{"default", "", "c0"},
		{"REALM selects another", "c1", "c1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var path string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.Path
				_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":60}`))
			}))
			defer srv.Close()
			t.Setenv("KEYCLOAK_URL", srv.URL)
			t.Setenv("REALM", tc.env)
			t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())

			if err := cmdLogin(nil); err != nil {
				t.Fatalf("cmdLogin: %v", err)
			}
			if want := "/realms/" + tc.want + "/protocol/openid-connect/token"; path != want {
				t.Errorf("token request path = %q, want %q", path, want)
			}
		})
	}
}
