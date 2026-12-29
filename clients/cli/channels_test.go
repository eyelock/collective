package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// cmdChannels with no verb returns a usage error rather than panicking on the
// empty args slice.
func TestCmdChannels_NoArgs(t *testing.T) {
	err := cmdChannels(nil)
	if err == nil {
		t.Fatal("expected a usage error when no verb is given")
	}
	if !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("error should mention usage, got: %v", err)
	}
}

type identityCall struct{ method, path, body string }

// identityServer answers as both the registry and the gateway, records each
// call, and runs the verb with its output captured.
func identityServer(t *testing.T, status int, answer string) *[]identityCall {
	t.Helper()
	calls := &[]identityCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*calls = append(*calls, identityCall{r.Method, r.URL.Path, string(body)})
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("GATEWAY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{"preferred_username": "alice"})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
	return calls
}

func channelsOutput(t *testing.T, args ...string) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()
	runErr := cmdChannels(args)
	_ = w.Close()
	out, _ := io.ReadAll(r)
	return string(out), runErr
}

func TestCmdChannelsLink(t *testing.T) {
	calls := identityServer(t, http.StatusOK, `{"identity_id":"id-1"}`)

	out, err := channelsOutput(t, "link", "-adapter", "email", "-address", "a@example.com")
	if err != nil || !strings.Contains(out, "channels prove id-1") {
		t.Fatalf("email link: out=%q err=%v", out, err)
	}
	if got := (*calls)[0].body; strings.Contains(got, "integration_id") {
		t.Errorf("email link sent an integration: %s", got)
	}
	if _, err := channelsOutput(t, "link", "-adapter", "slack", "-address", "U1", "-integration", "i-1"); err != nil {
		t.Fatalf("slack link: %v", err)
	}
	if got := (*calls)[1].body; !strings.Contains(got, `"integration_id":"i-1"`) {
		t.Errorf("slack link body = %s", got)
	}
	_, err = channelsOutput(t, "link", "-adapter", "github", "-address", "octo")
	if err == nil || !strings.Contains(err.Error(), "-integration is needed") || len(*calls) != 2 {
		t.Errorf("github link with no integration: err=%v calls=%d", err, len(*calls))
	}
}

func TestCmdChannelsProve(t *testing.T) {
	t.Run("by code", func(t *testing.T) {
		calls := identityServer(t, http.StatusOK, `{"status":"ok","method":"code","expires_at":"2030-01-01T00:00:00Z"}`)
		out, err := channelsOutput(t, "prove", "id-1")
		if err != nil || !strings.Contains(out, "channels prove id-1 -code") {
			t.Fatalf("start: out=%q err=%v", out, err)
		}
		for _, args := range [][]string{{"prove", "id-1", "-code", "ABCD"}, {"prove", "-code", "ABCD", "id-1"}} {
			out, err = channelsOutput(t, args...)
			last := (*calls)[len(*calls)-1]
			if err != nil || !strings.Contains(out, "Proven.") ||
				last.path != "/v1/identity-links/id-1/proof/confirm" || last.body != `{"code":"ABCD"}` {
				t.Errorf("%v: out=%q err=%v call=%+v", args, out, err, last)
			}
		}
		if (*calls)[0].path != "/v1/identity-links/id-1/proof" || (*calls)[0].method != http.MethodPost {
			t.Errorf("start call = %+v", (*calls)[0])
		}
	})
	t.Run("by line", func(t *testing.T) {
		identityServer(t, http.StatusOK, `{"status":"ok","method":"comment","line":"Collective link: member alice, code ABCD","expires_at":"2030-01-01T00:00:00Z"}`)
		out, err := channelsOutput(t, "prove", "id-1")
		if err != nil || !strings.Contains(out, "Collective link: member alice, code ABCD") || !strings.Contains(out, "new comment") {
			t.Fatalf("out=%q err=%v", out, err)
		}
	})
	t.Run("refused", func(t *testing.T) {
		identityServer(t, http.StatusConflict, `{"status":"denied","reason":"already proven by another member"}`)
		_, err := channelsOutput(t, "prove", "id-1", "-code", "ABCD")
		if err == nil || !strings.HasSuffix(err.Error(), "already proven by another member") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("usage", func(t *testing.T) {
		if _, err := channelsOutput(t, "prove"); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestCmdChannelsIdentities(t *testing.T) {
	identityServer(t, http.StatusOK, `{"identities":[
		{"identity_id":"1","adapter":"slack","address":"U1","integration_id":"i","integration_name":"Acme","state":"proven"},
		{"identity_id":"2","adapter":"github","address":"octo","state":"not_proven"},
		{"identity_id":"3","adapter":"email","address":"a@example.com","state":"held"},
		{"identity_id":"4","adapter":"jira","address":"j1","integration_id":"i","state":"waiting"}]}`)
	out, err := channelsOutput(t, "identities")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"U1  1  [proven]  via Acme",
		"octo  2  [not proven]  (remove it and link again)",
		"[already proven by another member]\n",
		"j1  4  [waiting]\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}
