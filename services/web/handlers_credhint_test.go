package main

import (
	"html"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Both bundle fragments show where credentials go in the git URL. The hint must
// keep the URL's own scheme, host and port, and warn that ynh stores the token.
func TestBundleFragments_CredentialHint(t *testing.T) {
	bases := []struct{ name, base, want string }{
		{"https", "https://collective.example", "https://<username>:<pat>@collective.example/git/c-uuid/alice"},
		{"https with port", "https://localhost:17443/", "https://<username>:<pat>@localhost:17443/git/c-uuid/alice"},
		{"http", "http://registry", "http://<username>:<pat>@registry/git/c-uuid/alice"},
		{"http with port", "http://localhost:7101", "http://<username>:<pat>@localhost:7101/git/c-uuid/alice"},
		{"path prefix", "https://collective.example/api", "https://<username>:<pat>@collective.example/api/git/c-uuid/alice"},
		{"user info already set", "https://old@collective.example", "https://<username>:<pat>@collective.example/git/c-uuid/alice"},
	}
	for _, tc := range bases {
		reg := newFake().
			on(http.MethodPost, "/v1/agents/ag-1/plugin/ensure", http.StatusOK, `{"status":"ok","plugin_id":"pl-1"}`).
			on(http.MethodGet, "/v1/agents/ag-1/bundle/members", http.StatusOK, `{"agents":[]}`).
			on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
		s := newTestServer(t, reg, nil, nil)
		s.gitBaseURL = tc.base

		fragments := map[string]http.HandlerFunc{
			"plugin bundle": s.handleBundleFragment,
			"agent bundle":  s.handleAgentBundleFragment,
		}
		for fragment, handle := range fragments {
			t.Run(fragment+"/"+tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				handle(rec, ctxReq(http.MethodGet, "/bundle", "",
					map[string]string{"slug": "alice", "id": "ag-1", "plugin_id": "pl-1"}))

				body := html.UnescapeString(rec.Body.String())
				if want := "Format: <code>" + tc.want + "</code>"; !strings.Contains(body, want) {
					t.Errorf("want %q in body:\n%s", want, body)
				}
				for _, want := range []string{"stored in clear text", "git's credential helper"} {
					if !strings.Contains(body, want) {
						t.Errorf("warning %q missing", want)
					}
				}
			})
		}
	}
}

func TestCredentialURL_NoScheme(t *testing.T) {
	if got := credentialURL("/git/c-uuid/alice"); got != "" {
		t.Errorf("want no hint for a URL without a scheme, got %q", got)
	}
}
