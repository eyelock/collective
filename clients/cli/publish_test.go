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

// fullBundle is the bundle an editor of the agent is given.
const fullBundle = `{"$schema":"s","name":"My Agent","version":"1.0.0","description":"A test agent",` +
	`"author":{"name":"kai","url":"u"},"collective_agent":{"origin":{"agent_id":"a-1"},` +
	`"behaviour":{"system_prompt":"Tell jokes."}}}`

// materialiseBundle writes a manifest holding only ynh's fields, the system
// prompt as AGENTS.md and Collective's block in its own file.
func TestMaterialiseBundle_Success(t *testing.T) {
	out := t.TempDir()
	if err := materialiseBundle([]byte(fullBundle), out); err != nil {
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
	for _, key := range []string{"origin", "behaviour"} {
		if _, ok := data[key]; !ok {
			t.Fatalf("%s has no %s", collectiveDataFile, key)
		}
	}
}

// A bundle without the prompt is refused and nothing is written.
func TestMaterialiseBundle_NoPrompt(t *testing.T) {
	for name, body := range map[string]string{
		"prompt left out": `{"name":"joke","description":"d","collective_agent":{"behaviour":{"response_field":"r"}}}`,
		"no block":        `{"name":"joke","description":"d"}`,
	} {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")
			err := materialiseBundle([]byte(body), out)
			if err == nil || !strings.Contains(err.Error(), "no system prompt") {
				t.Fatalf("err = %v, want a refusal", err)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatalf("output directory: %v, want none", err)
			}
		})
	}
}

// signedInRegistry answers like a registry for an agent whose owner's profile
// is not public: nothing without the token. It returns the token.
func signedInRegistry(t *testing.T, bundleURL string, bundle string) string {
	t.Helper()
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	token := makeJWT(t, map[string]any{"partner_id": "p-1", "collective_id": "c0"})
	if err := saveToken(token); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer "+token:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"status":"ok","bundle_url":"` + bundleURL + `"}`))
		case r.URL.Path == "/v1/agents/a-1/bundle":
			_, _ = w.Write([]byte(bundle))
		default:
			_, _ = w.Write([]byte(`{"name":"m","plugins":[]}`))
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	return token
}

// elsewhere is another host, recording the Authorization header of each request.
func elsewhere(t *testing.T) (string, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"name":"m","plugins":[]}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &seen
}

// publish -out and bundle verify sign in to our own registry, and never call
// the address the publish response names.
func TestCmdPublish_Out(t *testing.T) {
	other, seen := elsewhere(t)
	signedInRegistry(t, other+"/bundle", fullBundle)

	out := t.TempDir()
	if err := cmdPublish([]string{"-out", out, "a-1"}); err != nil {
		t.Fatalf("cmdPublish: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(out, "my-agent", "AGENTS.md"))
	if err != nil || string(got) != "Tell jokes.\n" {
		t.Fatalf("AGENTS.md = %q, %v", got, err)
	}
	if err := cmdBundleVerify([]string{"a-1"}); err != nil {
		t.Fatalf("cmdBundleVerify: %v", err)
	}
	if len(*seen) != 0 {
		t.Fatalf("the address in the publish response was called: %v", *seen)
	}
}

// An agent with no prompt set still exports, with its name and description.
func TestCmdPublish_OutEmptyPrompt(t *testing.T) {
	signedInRegistry(t, "u", `{"name":"joke","description":"d","collective_agent":{"behaviour":{"system_prompt":""}}}`)
	out := t.TempDir()
	if err := cmdPublish([]string{"-out", out, "a-1"}); err != nil {
		t.Fatalf("cmdPublish: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(out, "joke", "AGENTS.md"))
	if err != nil || string(got) != "# joke\n\nd\n" {
		t.Fatalf("AGENTS.md = %q, %v", got, err)
	}
}

// The token goes to our own registry's listing and never to a -url host.
func TestCmdMarketplace_Token(t *testing.T) {
	signedInRegistry(t, "u", fullBundle)
	if err := cmdMarketplace(nil); err != nil {
		t.Fatalf("own registry: %v", err)
	}
	other, seen := elsewhere(t)
	if err := cmdMarketplace([]string{"-url", other}); err != nil {
		t.Fatalf("-url: %v", err)
	}
	if !slices.Equal(*seen, []string{""}) {
		t.Fatalf("Authorization sent to the -url host: %q", *seen)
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
