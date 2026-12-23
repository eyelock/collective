package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/auth"
)

// Each offboard write carries a token for that action and that member only.
func TestMemberOffboardCall_TokenNamesActionAndMember(t *testing.T) {
	signer, err := auth.GenerateSigner("http://gateway.test")
	if err != nil {
		t.Fatal(err)
	}
	var gotRequest string
	var gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRequest = r.Method + " " + r.URL.Path
		gotToken = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}))
	defer srv.Close()
	rc := &registryClient{baseURL: srv.URL, signer: signer, http: srv.Client()}
	ctx := context.Background()

	for _, tc := range []struct {
		action, request string
		call            func() (int, error)
	}{
		{"deactivate", "POST /v1/internal/members/p1/deactivate", func() (int, error) { return rc.DeactivateMemberDB(ctx, "c1", "a1", "p1", "misconduct", "") }},
		{"reactivate", "POST /v1/internal/members/p1/reactivate", func() (int, error) { return rc.ReactivateMemberDB(ctx, "c1", "a1", "p1") }},
		{"purge", "DELETE /v1/internal/members/p1", func() (int, error) { return rc.PurgeMemberDB(ctx, "c1", "a1", "p1") }},
	} {
		t.Run(tc.action, func(t *testing.T) {
			if _, err := tc.call(); err != nil {
				t.Fatal(err)
			}
			if gotRequest != tc.request {
				t.Fatalf("request = %q, want %q", gotRequest, tc.request)
			}
			claims, reason := auth.VerifyCallToken(gotToken, signer.PublicJWKS(), signer.Issuer(), "collective:internal/offboard/"+tc.action)
			if reason != "" {
				t.Fatalf("token refused: %s", reason)
			}
			if claims.CallerPartnerID != "p1" || claims.CollectiveID != "c1" {
				t.Fatalf("claims = %+v, want member p1 in collective c1", claims)
			}
		})
	}
}
