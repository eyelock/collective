package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jwt"

	"github.com/eyelock/collective/libs/auth"
)

// admitAll is the member lookup for tests that are not about deactivation.
func admitAll(context.Context, string, string) (bool, error) { return true, nil }

var memberCases = []struct {
	name   string
	active bool
	err    error
	status int
}{
	{"active", true, nil, http.StatusOK},
	{"deactivated or no row", false, nil, http.StatusUnauthorized},
	{"lookup failed", false, errors.New("db down"), http.StatusServiceUnavailable},
}

func TestMiddlewareRefusesInactiveMember(t *testing.T) {
	issuer, token := partnerIssuer(t)
	signer, err := auth.GenerateSigner("http://gateway.local")
	if err != nil {
		t.Fatal(err)
	}
	member, err := signer.MintMemberToken(auth.MemberTokenClaims{
		PartnerID: "a0000000-0000-0000-0000-000000000002", CollectiveSlug: "c0", CollectiveID: "c-uuid",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range memberCases {
		t.Run(c.name, func(t *testing.T) {
			var asked string
			lookup := func(_ context.Context, partnerID, slug string) (bool, error) {
				asked = slug + "/" + partnerID
				return c.active, c.err
			}
			a, err := NewAuthenticator(context.Background(), []string{issuer}, "collective-platform", lookup, discardLogger())
			if err != nil {
				t.Fatal(err)
			}
			a.EnableMemberTokens(signer.PublicJWKS(), signer.Issuer())
			for kind, raw := range map[string]string{"partner": token, "member": member} {
				served := false
				h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
				req.Header.Set("Authorization", "Bearer "+raw)
				h.ServeHTTP(rec, req)
				if rec.Code != c.status || served != (c.status == http.StatusOK) {
					t.Errorf("%s token: code=%d served=%v, want %d", kind, rec.Code, served, c.status)
				}
				if asked == "" {
					t.Errorf("%s token: member was not looked up", kind)
				}
				req.Header.Set("Authorization", "Bearer "+raw)
				if _, _, ok := a.TryIdentify(req); ok != (c.status == http.StatusOK) {
					t.Errorf("%s token: TryIdentify ok=%v", kind, ok)
				}
			}
		})
	}
}

func TestNewAuthenticatorRequiresMemberLookup(t *testing.T) {
	issuer, _ := partnerIssuer(t)
	if _, err := NewAuthenticator(context.Background(), []string{issuer}, "collective-platform", nil, discardLogger()); err == nil {
		t.Fatal("want an error without a member lookup")
	}
}

// partnerIssuer is a stand-in Keycloak realm: it serves a JWKS and signs partner
// JWTs against it, so a test runs the real constructor and verification.
func partnerIssuer(t *testing.T) (issuer, token string) {
	t.Helper()
	raw, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwk.Import(raw)
	if err != nil {
		t.Fatal(err)
	}
	_ = key.Set(jwk.KeyIDKey, "k1")
	_ = key.Set(jwk.AlgorithmKey, jwa.RS256())
	public, err := key.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	set := jwk.NewSet()
	_ = set.AddKey(public)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(set)
	}))
	t.Cleanup(srv.Close)
	tok, err := jwt.NewBuilder().Issuer(srv.URL).Audience([]string{"collective-platform"}).
		Expiration(time.Now().Add(time.Hour)).
		Claim("partner_id", "a0000000-0000-0000-0000-000000000001").Claim("collective_id", "c0").Build()
	if err != nil {
		t.Fatal(err)
	}
	signed, err := jwt.Sign(tok, jwt.WithKey(jwa.RS256(), key))
	if err != nil {
		t.Fatal(err)
	}
	return srv.URL, string(signed)
}
