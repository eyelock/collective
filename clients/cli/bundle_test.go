package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// bundleTestSetup wires REGISTRY_URL + a saved JWT so cmdBundleVerify can run
// without a live stack. The returned server routes based on URL path.
func bundleTestSetup(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{
		"partner_id":         "p-1",
		"collective_id":      "c0",
		"preferred_username": "alice",
	})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
}

func TestCmdBundleDispatch_NoArgs(t *testing.T) {
	if err := cmdBundle(nil); err == nil {
		t.Error("expected error for missing subcommand")
	}
}

func TestCmdBundleDispatch_UnknownSubcommand(t *testing.T) {
	if err := cmdBundle([]string{"publish"}); err == nil {
		t.Error("expected error for unknown subcommand")
	}
}

func TestCmdBundleVerify_NoAgentID(t *testing.T) {
	bundleTestSetup(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	if err := cmdBundleVerify(nil); err == nil {
		t.Error("expected error when no agent-id supplied")
	}
}

func TestCmdBundleVerify_BundleNotFound(t *testing.T) {
	bundleTestSetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	if err := cmdBundleVerify([]string{"bad-agent-id"}); err == nil {
		t.Error("expected error for 404 bundle")
	}
}

func TestCmdBundleVerify_Unsigned(t *testing.T) {
	const bundleJSON = `{"name":"test-agent","version":"1.0.0"}`
	bundleTestSetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(bundleJSON))
	}))
	// No X-Collective-Signature → should succeed with "UNSIGNED" message.
	if err := cmdBundleVerify([]string{"agent-1"}); err != nil {
		t.Errorf("unsigned bundle should not return error, got: %v", err)
	}
}

func TestCmdBundleVerify_SignedValid(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	const bundleJSON = `{"name":"test-agent","version":"1.0.0"}`
	sig := ed25519.Sign(priv, []byte(bundleJSON))
	sigB64 := base64.StdEncoding.EncodeToString(sig)
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	bundleTestSetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/git/.well-known/signing-key") {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(pubB64))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Collective-Signature", sigB64)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(bundleJSON))
	}))
	if err := cmdBundleVerify([]string{"agent-1"}); err != nil {
		t.Errorf("valid signature should verify OK, got: %v", err)
	}
}

func TestCmdBundleVerify_SignedTampered(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	// Sign the original; serve tampered body.
	sig := ed25519.Sign(priv, []byte(`{"name":"original"}`))
	sigB64 := base64.StdEncoding.EncodeToString(sig)
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	bundleTestSetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/git/.well-known/signing-key") {
			_, _ = w.Write([]byte(pubB64))
			return
		}
		w.Header().Set("X-Collective-Signature", sigB64)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"name":"tampered"}`))
	}))
	if err := cmdBundleVerify([]string{"agent-1"}); err == nil {
		t.Error("expected error for tampered bundle")
	}
}
