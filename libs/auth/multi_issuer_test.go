package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwk"
)

// TestMultiIssuer covers the ADR-0104 security invariants. Tests marked
// MANDATORY GATE must remain green before any downstream wiring merges.
func TestMultiIssuer(t *testing.T) {
	const (
		c0Issuer = "http://kc/realms/c0"
		c1Issuer = "http://kc/realms/c1"
		aud      = "collective-platform"
		pid      = "00000000-0000-0000-0000-000000000001"
	)

	c0Priv, c0Keys := newTestKeySet(t, "c0-key")
	c1Priv, c1Keys := newTestKeySet(t, "c1-key")

	// Both realms trusted by this installation's verifier.
	authn := newWithKeysets(map[string]jwk.Set{
		c0Issuer: c0Keys,
		c1Issuer: c1Keys,
	}, aud)

	t.Run("c0 token verifies against c0", func(t *testing.T) {
		tok := mintFull(t, c0Priv, c0Issuer, aud, pid, "", "c0", "", time.Hour)
		got, errMsg := authn.VerifyToken(context.Background(), tok)
		if errMsg != "" || got.PartnerID != pid || got.CollectiveID != "c0" {
			t.Errorf("expected ok, got %+v err=%q", got, errMsg)
		}
	})

	t.Run("c1 token verifies against c1", func(t *testing.T) {
		tok := mintFull(t, c1Priv, c1Issuer, aud, pid, "", "c1", "", time.Hour)
		got, errMsg := authn.VerifyToken(context.Background(), tok)
		if errMsg != "" || got.PartnerID != pid || got.CollectiveID != "c1" {
			t.Errorf("expected ok, got %+v err=%q", got, errMsg)
		}
	})

	t.Run("c1 token rejected by c0-only verifier", func(t *testing.T) {
		c0only := newWithKeysets(map[string]jwk.Set{c0Issuer: c0Keys}, aud)
		tok := mintFull(t, c1Priv, c1Issuer, aud, pid, "", "c1", "", time.Hour)
		_, errMsg := c0only.VerifyToken(context.Background(), tok)
		if errMsg == "" {
			t.Error("expected rejection, got ok")
		}
	})

	// MANDATORY GATE: attacker signs a token with c1's key but claims c0's
	// issuer. The verifier fetches c0's keyset and the signature check fails
	// because c0's keys do not include c1's key.
	t.Run("cross-realm forgery: c1 key + c0 iss → rejected", func(t *testing.T) {
		forged := mintFull(t, c1Priv, c0Issuer, aud, pid, "", "c0", "", time.Hour)
		_, errMsg := authn.VerifyToken(context.Background(), forged)
		if errMsg == "" {
			t.Fatal("SECURITY FAILURE: forged cross-realm token accepted")
		}
	})

	// MANDATORY GATE: symmetric — c0 key, c1 iss.
	t.Run("cross-realm forgery: c0 key + c1 iss → rejected", func(t *testing.T) {
		forged := mintFull(t, c0Priv, c1Issuer, aud, pid, "", "c1", "", time.Hour)
		_, errMsg := authn.VerifyToken(context.Background(), forged)
		if errMsg == "" {
			t.Fatal("SECURITY FAILURE: forged cross-realm token accepted")
		}
	})

	t.Run("unknown realm rejected before crypto", func(t *testing.T) {
		roguePriv, _ := newTestKeySet(t, "rogue-key")
		tok := mintFull(t, roguePriv, "http://kc/realms/unknown", aud, pid, "", "x", "", time.Hour)
		_, errMsg := authn.VerifyToken(context.Background(), tok)
		if errMsg == "" {
			t.Error("expected rejection for unknown realm")
		}
	})

	t.Run("token without iss claim rejected", func(t *testing.T) {
		// mintFull with empty issuer omits the iss claim.
		tok := mintFull(t, c0Priv, "", aud, pid, "", "c0", "", time.Hour)
		_, errMsg := authn.VerifyToken(context.Background(), tok)
		if errMsg == "" {
			t.Error("expected rejection for missing iss")
		}
	})

	t.Run("wrong audience rejected", func(t *testing.T) {
		tok := mintFull(t, c0Priv, c0Issuer, "wrong-aud", pid, "", "c0", "", time.Hour)
		_, errMsg := authn.VerifyToken(context.Background(), tok)
		if errMsg == "" {
			t.Error("expected rejection for wrong audience")
		}
	})
}

// TestNewMultiValidation checks that NewMulti rejects bad inputs early.
func TestNewMultiValidation(t *testing.T) {
	ctx := context.Background()

	t.Run("empty issuer list rejected", func(t *testing.T) {
		_, err := NewMulti(ctx, nil, "aud")
		if err == nil {
			t.Error("expected error for empty issuer list")
		}
	})

	t.Run("empty issuer string in list rejected", func(t *testing.T) {
		_, err := NewMulti(ctx, []string{""}, "aud")
		if err == nil {
			t.Error("expected error for empty issuer string")
		}
	})

	t.Run("New with empty issuer rejected", func(t *testing.T) {
		_, err := New(ctx, "", "aud")
		if err == nil {
			t.Error("expected error for empty issuer")
		}
	})
}

// TestNewMultiLive exercises the production cache path (NewMulti + getKeys via
// cache) using an httptest JWKS server. Also covers VerifyToken's ParseInsecure
// error branch and the New single-issuer shim.
func TestNewMultiLive(t *testing.T) {
	privKey, pubKeys := newTestKeySet(t, "live-key")
	buf, err := json.Marshal(pubKeys)
	if err != nil {
		t.Fatalf("marshal jwks: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(buf)
	}))
	defer srv.Close()

	issuer := srv.URL
	ctx := context.Background()

	// NewMulti with a reachable JWKS endpoint — exercises cache setup.
	authn, err := NewMulti(ctx, []string{issuer}, "aud")
	if err != nil {
		t.Fatalf("NewMulti: %v", err)
	}

	// Valid token — exercises the cache path in getKeys.
	tok := mintFull(t, privKey, issuer, "aud", "p1", "", "c0", "", time.Hour)
	if _, msg := authn.VerifyToken(ctx, tok); msg != "" {
		t.Errorf("expected ok, got %q", msg)
	}

	// Malformed token — exercises ParseInsecure error branch.
	if _, msg := authn.VerifyToken(ctx, "not-a-jwt"); msg == "" {
		t.Error("expected error for malformed token")
	}

	// New (single-issuer shim) delegates to NewMulti correctly.
	authn2, err := New(ctx, issuer, "aud")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, msg := authn2.VerifyToken(ctx, tok); msg != "" {
		t.Errorf("New+VerifyToken: expected ok, got %q", msg)
	}
}

// TestNewMultiUnreachable checks fail-closed behaviour on an unreachable endpoint.
// The short deadline caps NewMulti's 2-minute priming budget (it derives that
// budget from ctx), so the test proves the failure without waiting it out (#918).
func TestNewMultiUnreachable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := NewMulti(ctx, []string{"http://127.0.0.1:1"}, "aud")
	if err == nil {
		t.Fatal("expected error for unreachable JWKS endpoint")
	}
	if !strings.Contains(err.Error(), "JWKS priming failed") {
		t.Errorf("expected a priming failure, got: %v", err)
	}
}
