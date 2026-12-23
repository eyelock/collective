package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// closedServerURL returns the URL of an httptest server that has already been
// shut down, so any HTTP request to it fails at the transport layer. Used to
// exercise the http.Get error branches without depending on a live registry.
func closedServerURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := srv.URL
	srv.Close()
	return addr
}

// cmdMarketplace surfaces a transport failure as a "fetch failed" error. The
// -url override skips identity resolution, so this needs no saved credentials.
func TestCmdMarketplace_FetchFails(t *testing.T) {
	err := cmdMarketplace([]string{"-url", closedServerURL(t)})
	if err == nil {
		t.Fatal("expected a fetch error against a closed server")
	}
	if !strings.Contains(err.Error(), "fetch failed") {
		t.Fatalf("error should mention fetch failed, got: %v", err)
	}
}

// cmdMarketplace against a live registry parses and renders the listing.
func TestCmdMarketplace_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/marketplace.json" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"name":"Test Market","plugins":[{"name":"p1","description":"d","source":"s"}]}`))
	}))
	defer srv.Close()

	if err := cmdMarketplace([]string{"-url", srv.URL}); err != nil {
		t.Fatalf("cmdMarketplace: %v", err)
	}
}

// materialiseBundle surfaces a transport failure as a "bundle fetch failed"
// error instead of dereferencing the nil response.
func TestMaterialiseBundle_FetchFails(t *testing.T) {
	err := materialiseBundle(closedServerURL(t)+"/bundle", t.TempDir())
	if err == nil {
		t.Fatal("expected a fetch error against a closed server")
	}
	if !strings.Contains(err.Error(), "bundle fetch failed") {
		t.Fatalf("error should mention bundle fetch failed, got: %v", err)
	}
}

// materialiseBundle writes the YNH-plugin directory layout from a live bundle.
func TestMaterialiseBundle_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"my-plugin","description":"A test plugin"}`))
	}))
	defer srv.Close()

	out := t.TempDir()
	if err := materialiseBundle(srv.URL+"/bundle", out); err != nil {
		t.Fatalf("materialiseBundle: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "my-plugin", ".agents", "harness", "plugin.json")); err != nil {
		t.Fatalf("expected plugin.json to be written: %v", err)
	}
}
