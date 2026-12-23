package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jwt"
)

// --- primeWithBackoff + New tests -------------------------------------------

// jwksHandler returns an http.HandlerFunc that serves a valid JWKS after
// skipN requests (which return 503), allowing retry tests without live servers.
func jwksHandler(t *testing.T, skipN *atomic.Int32) http.HandlerFunc {
	t.Helper()
	_, keys := newTestKeySet(t, "prime-key")
	b, err := json.Marshal(keys)
	if err != nil {
		t.Fatalf("marshal keyset: %v", err)
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		if skipN != nil && skipN.Add(-1) >= 0 {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}
}

// newUnprimedCache registers url the way NewMulti does: without waiting for the
// first fetch, so primeWithBackoff is what actually fetches.
func newUnprimedCache(t *testing.T, url string) *jwk.Cache {
	t.Helper()
	cache, err := NewJWKSCache(context.Background())
	if err != nil {
		t.Fatalf("NewJWKSCache: %v", err)
	}
	if err := RegisterJWKS(context.Background(), cache, url); err != nil {
		t.Fatalf("RegisterJWKS: %v", err)
	}
	return cache
}

func TestPrimeWithBackoff_Success(t *testing.T) {
	srv := httptest.NewServer(jwksHandler(t, nil))
	defer srv.Close()

	cache := newUnprimedCache(t, srv.URL)

	if err := primeWithBackoff(context.Background(), cache, srv.URL); err != nil {
		t.Fatalf("expected success, got: %v", err)
	}
}

func TestPrimeWithBackoff_ContextExpires(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	cache := newUnprimedCache(t, srv.URL)

	err := primeWithBackoff(ctx, cache, srv.URL)
	if err == nil {
		t.Fatal("expected error when JWKS permanently unreachable")
	}
	// The timeout error must carry the LAST underlying refresh error, not just
	// ctx.Err() — a fast-failing 404/503 must not be reported as a bare timeout.
	if !strings.Contains(err.Error(), "JWKS priming failed") ||
		!strings.Contains(err.Error(), "503") {
		t.Errorf("expected error carrying the last refresh failure, got: %v", err)
	}
}

func TestNew_Success(t *testing.T) {
	srv := httptest.NewServer(jwksHandler(t, nil))
	defer srv.Close()

	// Serve at the path New() constructs: issuer + /protocol/openid-connect/certs
	mux := http.NewServeMux()
	mux.Handle("/realms/c0/protocol/openid-connect/certs", jwksHandler(t, nil))
	srv2 := httptest.NewServer(mux)
	defer srv2.Close()

	issuerWithBase := srv2.URL + "/realms/c0"
	authn, err := New(context.Background(), issuerWithBase, "test-audience")
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	if authn == nil {
		t.Fatal("New() returned nil authenticator")
	}
}

func TestNew_EmptyIssuer(t *testing.T) {
	_, err := New(context.Background(), "", "aud")
	if err == nil || !strings.Contains(err.Error(), "issuer") {
		t.Fatalf("expected issuer error, got: %v", err)
	}
}

func TestExtractBearer(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		wantToken  string
		wantErrMsg string
	}{
		{"empty header", "", "", "missing Authorization header"},
		{"valid bearer", "Bearer abc.def.ghi", "abc.def.ghi", ""},
		{"basic scheme", "Basic Zm9vOmJhcg==", "", "Authorization header must be 'Bearer <token>'"},
		{"bearer with no token", "Bearer ", "", "empty bearer token"},
		{"lowercase bearer (case-sensitive by design)", "bearer abc.def.ghi", "", "Authorization header must be 'Bearer <token>'"},
		{"long realistic token", "Bearer eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJmb28ifQ.SIGNATURE_HERE", "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJmb28ifQ.SIGNATURE_HERE", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotToken, gotErr := ExtractBearer(c.in)
			if gotToken != c.wantToken || gotErr != c.wantErrMsg {
				t.Errorf("ExtractBearer(%q) = (%q, %q)\nwant (%q, %q)",
					c.in, gotToken, gotErr, c.wantToken, c.wantErrMsg)
			}
		})
	}
}

// --- JWT validation tests ---------------------------------------------------

// newTestKeySet generates an RSA key, returns the private key (for signing in
// tests) and a JWKS containing just the public key (for verification).
func newTestKeySet(t *testing.T, kid string) (jwk.Key, jwk.Set) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa key: %v", err)
	}
	privKey, err := jwk.Import(priv)
	if err != nil {
		t.Fatalf("jwk from raw: %v", err)
	}
	_ = privKey.Set(jwk.KeyIDKey, kid)
	_ = privKey.Set(jwk.AlgorithmKey, jwa.RS256())
	pubKey, err := privKey.PublicKey()
	if err != nil {
		t.Fatalf("public key: %v", err)
	}
	keys := jwk.NewSet()
	_ = keys.AddKey(pubKey)
	return privKey, keys
}

// mintToken builds and signs a JWT with the given claims. Pass exp=0 to skip
// the exp claim entirely; otherwise it's set to now + exp.
func mintToken(t *testing.T, key jwk.Key, issuer, audience, partnerID, sub string, exp time.Duration) string {
	return mintFull(t, key, issuer, audience, partnerID, sub, "c0", "", exp)
}

func mintFull(t *testing.T, key jwk.Key, issuer, audience, partnerID, sub, collectiveID, username string, exp time.Duration) string {
	t.Helper()
	token := jwt.New()
	if issuer != "" {
		_ = token.Set(jwt.IssuerKey, issuer)
	}
	if audience != "" {
		_ = token.Set(jwt.AudienceKey, audience)
	}
	if sub != "" {
		_ = token.Set(jwt.SubjectKey, sub)
	}
	if partnerID != "" {
		_ = token.Set("partner_id", partnerID)
	}
	if collectiveID != "" {
		_ = token.Set("collective_id", collectiveID)
	}
	if username != "" {
		_ = token.Set("preferred_username", username)
	}
	if exp != 0 {
		_ = token.Set(jwt.ExpirationKey, time.Now().Add(exp))
	}
	signed, err := jwt.Sign(token, jwt.WithKey(jwa.RS256(), key))
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return string(signed)
}

func TestVerifyClaims(t *testing.T) {
	priv, keys := newTestKeySet(t, "test-key-1")
	const (
		iss = "http://test/realms/c0"
		aud = "test-audience"
		pid = "00000000-0000-0000-0000-000000000001"
	)

	t.Run("valid token with partner_id, collective_id, username", func(t *testing.T) {
		tok := mintFull(t, priv, iss, aud, pid, "different-sub", "c0", "alice", time.Hour)
		got, errMsg := VerifyClaims(tok, keys, iss, aud)
		if got.PartnerID != pid || got.CollectiveID != "c0" || got.Username != "alice" || errMsg != "" {
			t.Errorf("got %+v err=%q", got, errMsg)
		}
	})

	t.Run("falls back to sub when partner_id absent", func(t *testing.T) {
		tok := mintToken(t, priv, iss, aud, "", "sub-value", time.Hour)
		got, errMsg := VerifyClaims(tok, keys, iss, aud)
		if got.PartnerID != "sub-value" || errMsg != "" {
			t.Errorf("got %+v err=%q", got, errMsg)
		}
	})

	t.Run("username optional — absent is fine", func(t *testing.T) {
		tok := mintToken(t, priv, iss, aud, pid, "", time.Hour)
		got, errMsg := VerifyClaims(tok, keys, iss, aud)
		if got.Username != "" || errMsg != "" {
			t.Errorf("got %+v err=%q", got, errMsg)
		}
	})

	t.Run("missing collective_id rejected", func(t *testing.T) {
		tok := mintFull(t, priv, iss, aud, pid, "", "", "", time.Hour)
		_, errMsg := VerifyClaims(tok, keys, iss, aud)
		if errMsg != "token missing collective_id claim" {
			t.Errorf("want missing collective_id error, got %q", errMsg)
		}
	})

	t.Run("wrong issuer rejected", func(t *testing.T) {
		tok := mintToken(t, priv, "http://other-issuer", aud, pid, "", time.Hour)
		_, errMsg := VerifyClaims(tok, keys, iss, aud)
		if !strings.HasPrefix(errMsg, "invalid token") {
			t.Errorf("got %q", errMsg)
		}
	})

	t.Run("wrong audience rejected", func(t *testing.T) {
		tok := mintToken(t, priv, iss, "wrong-aud", pid, "", time.Hour)
		_, errMsg := VerifyClaims(tok, keys, iss, aud)
		if !strings.HasPrefix(errMsg, "invalid token") {
			t.Errorf("got %q", errMsg)
		}
	})

	t.Run("expired token rejected", func(t *testing.T) {
		tok := mintToken(t, priv, iss, aud, pid, "", -time.Minute)
		_, errMsg := VerifyClaims(tok, keys, iss, aud)
		if !strings.HasPrefix(errMsg, "invalid token") {
			t.Errorf("got %q", errMsg)
		}
	})

	t.Run("rogue-key signature rejected", func(t *testing.T) {
		rogue, _ := newTestKeySet(t, "rogue")
		tok := mintToken(t, rogue, iss, aud, pid, "", time.Hour)
		_, errMsg := VerifyClaims(tok, keys, iss, aud)
		if !strings.HasPrefix(errMsg, "invalid token") {
			t.Errorf("got %q", errMsg)
		}
	})

	t.Run("garbage token rejected", func(t *testing.T) {
		_, errMsg := VerifyClaims("not.a.real.jwt", keys, iss, aud)
		if !strings.HasPrefix(errMsg, "invalid token") {
			t.Errorf("got %q", errMsg)
		}
	})

	t.Run("no partner_id and no sub returns error", func(t *testing.T) {
		tok := mintToken(t, priv, iss, aud, "", "", time.Hour)
		_, errMsg := VerifyClaims(tok, keys, iss, aud)
		if errMsg != "token has no partner_id or sub claim" {
			t.Errorf("got %q", errMsg)
		}
	})

	t.Run("audience check skipped when audience arg is empty", func(t *testing.T) {
		tok := mintToken(t, priv, iss, aud, pid, "", time.Hour)
		got, errMsg := VerifyClaims(tok, keys, iss, "")
		if got.PartnerID != pid || errMsg != "" {
			t.Errorf("got %+v err=%q", got, errMsg)
		}
	})

	t.Run("both issuer and audience checks skipped when both args empty", func(t *testing.T) {
		tok := mintToken(t, priv, "any-iss", "any-aud", pid, "", time.Hour)
		got, errMsg := VerifyClaims(tok, keys, "", "")
		if got.PartnerID != pid || errMsg != "" {
			t.Errorf("got %+v err=%q", got, errMsg)
		}
	})
}

// TestJWKSCache_OutlivesStartupContext pins the jwx v3 trap: a cache started on
// a context that is later cancelled (a boot deadline, a test fixture's
// defer cancel()) must keep serving reads instead of blocking forever.
func TestJWKSCache_OutlivesStartupContext(t *testing.T) {
	srv := httptest.NewServer(jwksHandler(t, nil))
	defer srv.Close()

	startup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	cache, err := NewJWKSCache(startup)
	if err != nil {
		t.Fatalf("NewJWKSCache: %v", err)
	}
	if err := RegisterJWKS(startup, cache, srv.URL); err != nil {
		t.Fatalf("RegisterJWKS: %v", err)
	}
	if err := primeWithBackoff(startup, cache, srv.URL); err != nil {
		t.Fatalf("prime: %v", err)
	}
	cancel() // startup is over

	done := make(chan error, 1)
	go func() {
		_, err := LookupJWKS(context.Background(), cache, srv.URL)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("lookup after startup cancel: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("lookup blocked after the startup context was cancelled")
	}
}
