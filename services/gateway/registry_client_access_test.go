package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

type staticCollectives struct {
	id  string
	err error
}

func (s staticCollectives) Resolve(context.Context, string) (string, error) { return s.id, s.err }

// The gateway reads an agent as itself: a call-token on the internal route,
// naming the collective and the caller, and never the caller's own token.
func TestResolveAccessUsesInternalRoute(t *testing.T) {
	signer, err := auth.GenerateSigner("https://gateway.example")
	if err != nil {
		t.Fatal(err)
	}
	var path string
	var claims auth.CallTokenClaims
	var verifyErr string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		claims, verifyErr = auth.VerifyCallToken(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
			signer.PublicJWKS(), signer.Issuer(), internalAgentRunAudience)
		_, _ = w.Write([]byte(`{"agent":{"agent_id":"a1","system_prompt":"p","runtime_url":"https://r.example"},"access":{"allowed":true,"level":"full"}}`))
	}))
	defer srv.Close()

	rc := &registryClient{baseURL: srv.URL, signer: signer, http: srv.Client(), collectives: staticCollectives{id: "c-uuid"}}
	ctx := authctx.WithIdentity(context.Background(), "p-1", "c0", "the-users-token", "kai")
	got, err := rc.ResolveAccess(ctx, "c0", "a1", "p-1")
	if err != nil {
		t.Fatal(err)
	}
	if path != "/v1/internal/agents/a1/access" || verifyErr != "" {
		t.Errorf("path %q, call-token error %q", path, verifyErr)
	}
	if claims.CollectiveID != "c-uuid" || claims.CallerPartnerID != "p-1" {
		t.Errorf("claims = %+v", claims)
	}
	if got.Agent.SystemPrompt != "p" || got.Agent.RuntimeURL != "https://r.example" || !got.Access.Allowed {
		t.Errorf("response = %+v", got)
	}
}

func TestResolveAccessFailures(t *testing.T) {
	signer, err := auth.GenerateSigner("https://gateway.example")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		status      int
		body        string
		collectives staticCollectives
		notFound    bool
	}{
		"missing agent":              {404, `{"status":"error","reason":"agent not found"}`, staticCollectives{id: "c"}, true},
		"registry without the route": {404, "404 page not found", staticCollectives{id: "c"}, false},
		"call-token refused":         {401, `{"status":"denied"}`, staticCollectives{id: "c"}, false},
		"unknown collective":         {200, `{}`, staticCollectives{err: errors.New("unknown collective")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			rc := &registryClient{baseURL: srv.URL, signer: signer, http: srv.Client(), collectives: tc.collectives}
			_, err := rc.ResolveAccess(context.Background(), "c0", "a1", "p-1")
			if err == nil || errors.Is(err, errAgentNotFound) != tc.notFound {
				t.Errorf("err = %v, want not-found %v", err, tc.notFound)
			}
			// No fallback to the public read.
			if calls > 1 {
				t.Errorf("registry called %d times", calls)
			}
		})
	}
}

// ResolveEditor asks the same route for the editor answer. A registry that does
// not give it leaves the caller refused.
func TestResolveEditorAsksForTheEditorAnswer(t *testing.T) {
	signer, err := auth.GenerateSigner("https://gateway.example")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"says yes":  {`{"manages":true}`, true},
		"says none": {`{"access":{"allowed":true,"level":"full"}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			var query string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query = r.URL.RawQuery
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			rc := &registryClient{baseURL: srv.URL, signer: signer, http: srv.Client(), collectives: staticCollectives{id: "c-uuid"}}
			got, err := rc.ResolveEditor(context.Background(), "c0", "a1", "p-1")
			if err != nil {
				t.Fatal(err)
			}
			if query != "editor=1" || got.Manages != tc.want {
				t.Errorf("query = %q, manages = %v, want editor=1 and %v", query, got.Manages, tc.want)
			}
		})
	}
}
