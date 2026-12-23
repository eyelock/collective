package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyelock/collective/libs/auth"
)

// Covers the issue-#218 hardening: the JWKS fetch URL is decoupled from the
// issuer assertion (fetch internal, assert public), and registry boot
// cross-checks the issuer the gateway advertises against COLLECTIVE_ISSUER so
// config skew dies at startup instead of 401ing every standing check.

// fakeGateway serves a signer's JWKS at the well-known path and, unless
// configStatus is 404, a collective-configuration document advertising
// advertisedIssuer with the given status.
func fakeGateway(t *testing.T, signer *auth.Signer, advertisedIssuer string, configStatus int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/.well-known/jwks.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(signer.PublicJWKS())
		case "/v1/.well-known/collective-configuration":
			if configStatus != http.StatusOK {
				http.Error(w, http.StatusText(configStatus), configStatus)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": advertisedIssuer})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestEnableMemberTokens_FetchAssertSplit(t *testing.T) {
	const publicIssuer = "https://c0.example.test"
	cases := []struct {
		name             string
		advertisedIssuer string
		configStatus     int
		wantErr          string // substring of the boot error; "" → boot succeeds
	}{
		{"advertised issuer matches", publicIssuer, http.StatusOK, ""},
		{"issuer skew fails boot", "http://gateway:7100", http.StatusOK, "issuer config skew"},
		{"older gateway without endpoint is tolerated", "", http.StatusNotFound, ""},
		{"config endpoint error fails boot", "", http.StatusInternalServerError, "returned 500"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// The signer mints iss=publicIssuer; the JWKS is only reachable on
			// the fake gateway's (internal) URL — the prod topology.
			signer, err := auth.GenerateSigner(publicIssuer)
			if err != nil {
				t.Fatal(err)
			}
			srv := fakeGateway(t, signer, c.advertisedIssuer, c.configStatus)

			a := &Authenticator{logger: discardLogger()}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err = a.EnableMemberTokens(ctx, publicIssuer, srv.URL)

			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("EnableMemberTokens err = %v, want substring %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("EnableMemberTokens: %v", err)
			}
			if a.memberIssuer != publicIssuer {
				t.Errorf("memberIssuer = %q, want the public issuer %q", a.memberIssuer, publicIssuer)
			}
			if want := srv.URL + "/v1/.well-known/jwks.json"; a.memberJWKSURL != want {
				t.Errorf("memberJWKSURL = %q, want the internal fetch URL %q", a.memberJWKSURL, want)
			}
			// A token minted with the public iss verifies against keys fetched
			// from the internal base — the decoupling this fix exists for.
			tok, err := signer.Mint(auth.CallTokenClaims{
				RequestID: "r1", CollectiveID: "c-uuid", CallerPartnerID: "p-1",
			}, internalPartiesAudience, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := a.VerifyCallToken(httptest.NewRequest(http.MethodGet, "/x", nil), tok, internalPartiesAudience); !ok {
				t.Fatal("public-issuer call-token rejected despite internal JWKS fetch")
			}
		})
	}
}

func TestEnableMemberTokens_EmptyFetchBaseUsesIssuer(t *testing.T) {
	var holder atomic.Value // *auth.Signer
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/.well-known/jwks.json" {
			http.NotFound(w, r) // no config endpoint → cross-check skipped
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(holder.Load().(*auth.Signer).PublicJWKS())
	}))
	t.Cleanup(srv.Close)
	signer, err := auth.GenerateSigner(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	holder.Store(signer)

	a := &Authenticator{logger: discardLogger()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.EnableMemberTokens(ctx, srv.URL, ""); err != nil {
		t.Fatalf("EnableMemberTokens: %v", err)
	}
	if want := srv.URL + "/v1/.well-known/jwks.json"; a.memberJWKSURL != want {
		t.Errorf("memberJWKSURL = %q, want issuer-derived %q", a.memberJWKSURL, want)
	}
}

// TestVerifyCallToken_LogsVerifyFailure pins the observability fix: the verify
// reason was swallowed behind a bool and the prod 401s were undiagnosable from
// logs (#218).
func TestVerifyCallToken_LogsVerifyFailure(t *testing.T) {
	const publicIssuer = "https://c0.example.test"
	// Same signing key under two issuers — verification fails on `iss` alone,
	// the exact prod failure mode.
	raw, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(raw)})
	signer, err := auth.NewSignerFromPEM(publicIssuer, pemBytes)
	if err != nil {
		t.Fatal(err)
	}
	skewed, err := auth.NewSignerFromPEM("http://gateway:7100", pemBytes)
	if err != nil {
		t.Fatal(err)
	}
	srv := fakeGateway(t, signer, publicIssuer, http.StatusOK)

	var buf bytes.Buffer
	a := &Authenticator{logger: slog.New(slog.NewTextHandler(&buf, nil))}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.EnableMemberTokens(ctx, publicIssuer, srv.URL); err != nil {
		t.Fatalf("EnableMemberTokens: %v", err)
	}

	tok, err := skewed.Mint(auth.CallTokenClaims{RequestID: "r1", CollectiveID: "c", CallerPartnerID: "p"},
		internalPartiesAudience, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.VerifyCallToken(httptest.NewRequest(http.MethodGet, "/x", nil), tok, internalPartiesAudience); ok {
		t.Fatal("skewed-issuer token accepted")
	}
	out := buf.String()
	if !strings.Contains(out, "call-token verification failed") || !strings.Contains(out, "level=WARN") {
		t.Errorf("verify failure not logged at WARN; log output:\n%s", out)
	}
	if !strings.Contains(out, "iss") {
		t.Errorf("logged reason should name the iss check; log output:\n%s", out)
	}
}
