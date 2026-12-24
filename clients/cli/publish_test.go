package main

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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

// materialiseBundle writes a manifest holding only ynh's fields, the system
// prompt as AGENTS.md and Collective's block in its own file.
func TestMaterialiseBundle_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"$schema":"s","name":"My Agent","version":"1.0.0","description":"A test agent",` +
			`"author":{"name":"kai","url":"u"},"collective_agent":{"origin":{"agent_id":"a-1"},` +
			`"behaviour":{"system_prompt":"Tell jokes."},"acl_contract":[{"subject":"open","level":"full"}]}}`))
	}))
	defer srv.Close()

	out := t.TempDir()
	if err := materialiseBundle(srv.URL+"/bundle", out); err != nil {
		t.Fatalf("materialiseBundle: %v", err)
	}
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(out, "my-agent", path))
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return b
	}

	var manifest map[string]any
	if err := json.Unmarshal(read(".agents/harness/plugin.json"), &manifest); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	keys := slices.Sorted(maps.Keys(manifest))
	want := []string{"$schema", "author", "description", "name", "version"}
	if !slices.Equal(keys, want) || manifest["name"] != "my-agent" {
		t.Fatalf("manifest = %v, want only %v with name my-agent", manifest, want)
	}
	if got := string(read("AGENTS.md")); got != "Tell jokes.\n" {
		t.Fatalf("AGENTS.md = %q", got)
	}
	var data map[string]any
	if err := json.Unmarshal(read(collectiveDataFile), &data); err != nil {
		t.Fatalf("%s: %v", collectiveDataFile, err)
	}
	for _, key := range []string{"origin", "behaviour", "acl_contract"} {
		if _, ok := data[key]; !ok {
			t.Fatalf("%s has no %s", collectiveDataFile, key)
		}
	}
}

// publish -out tells a single-host registry which collective to read from.
func TestCmdPublish_Out(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{"partner_id": "p-1", "collective_id": "c0"})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"status":"ok","bundle_url":"` + srv.URL + `/bundle"}`))
		case r.URL.Query().Get("collective_id") == "c0":
			_, _ = w.Write([]byte(`{"name":"joke","description":"d"}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	t.Setenv("REGISTRY_URL", srv.URL)

	out := t.TempDir()
	if err := cmdPublish([]string{"-out", out, "a-1"}); err != nil {
		t.Fatalf("cmdPublish: %v", err)
	}
	// No system prompt: the instructions fall back to the name and description.
	got, err := os.ReadFile(filepath.Join(out, "joke", "AGENTS.md"))
	if err != nil || string(got) != "# joke\n\nd\n" {
		t.Fatalf("AGENTS.md = %q, %v", got, err)
	}
}

// An agent's name never names a directory outside the output one.
func TestHarnessName(t *testing.T) {
	for name, want := range map[string]string{
		"tell-me-a-joke": "tell-me-a-joke",
		"My Agent":       "My-Agent",
		"../../etc":      "etc",
		"a/b":            "a-b",
		"..":             "agent-1234abcd",
	} {
		if got := harnessName(name, "1234abcd-0000"); got != strings.ToLower(want) {
			t.Errorf("harnessName(%q) = %q, want %q", name, got, strings.ToLower(want))
		}
	}
}
