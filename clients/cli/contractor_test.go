package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// setupCLI points the CLI at a fake server + a logged-in token, and returns
// the recorded requests for assertion.
func setupCLI(t *testing.T, status int, body string) *[]string {
	t.Helper()
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{
		"partner_id": "p-1", "collective_id": "c0", "preferred_username": "sam",
	})); err != nil {
		t.Fatal(err)
	}
	seen := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("GATEWAY_URL", srv.URL)
	return &seen
}

func TestCmdNetwork(t *testing.T) {
	cases := []struct {
		name string
		args []string
		path string
	}{
		{"list", []string{"list"}, "/v1/workspaces/sam/network"},
		{"annotate", []string{"annotate", "e1", "solid"}, "/v1/network/e1"},
		{"remove", []string{"remove", "e1"}, "/v1/network/e1"},
		{"message list", []string{"message", "e1"}, "/v1/network/e1/messages"},
		{"message post", []string{"message", "e1", "hi"}, "/v1/network/e1/messages"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			seen := setupCLI(t, 200, `{"ok":true}`)
			if err := cmdNetwork(c.args); err != nil {
				t.Fatalf("cmdNetwork(%v): %v", c.args, err)
			}
			if len(*seen) == 0 || !strings.Contains((*seen)[len(*seen)-1], c.path) {
				t.Errorf("calls = %v, want a hit on %s", *seen, c.path)
			}
		})
	}
	t.Run("unknown sub", func(t *testing.T) {
		setupCLI(t, 200, `{}`)
		if err := cmdNetwork([]string{"bogus"}); err == nil {
			t.Error("expected error for unknown subcommand")
		}
	})
}

func TestCmdCard(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		path string
	}{
		{"list", []string{"list"}, "/v1/workspaces/sam/cards"},
		{"add", []string{"add", "-name", "Dev", "-skills", "floristry"}, "/v1/workspaces/sam/cards"},
		{"edit", []string{"edit", "card1", "-name", "Dev v2"}, "/v1/cards/card1"},
		{"remove", []string{"remove", "card1"}, "/v1/cards/card1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			seen := setupCLI(t, 200, `{"ok":true}`)
			if err := cmdCard(c.args); err != nil {
				t.Fatalf("cmdCard(%v): %v", c.args, err)
			}
			if len(*seen) == 0 || !strings.Contains((*seen)[len(*seen)-1], c.path) {
				t.Errorf("calls = %v, want a hit on %s", *seen, c.path)
			}
		})
	}
}

func TestCmdCard_EditMissingID(t *testing.T) {
	setupCLI(t, 200, `{"ok":true}`)
	err := cmdCard([]string{"edit"})
	if err == nil || !strings.Contains(err.Error(), "usage: card edit") {
		t.Fatalf("cmdCard(edit with no id) = %v, want a usage error", err)
	}
}

func TestCmdProjectShare(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		path string
	}{
		{"list", []string{"list", "demo"}, "/v1/projects/demo/shares"},
		{"add", []string{"add", "demo", "-agent", "a1", "-member", "noor"}, "/v1/projects/demo/shares"},
		{"remove", []string{"remove", "demo", "-agent", "a1", "-member", "noor"}, "/v1/projects/demo/shares"},
	} {
		t.Run(c.name, func(t *testing.T) {
			seen := setupCLI(t, 200, `{"ok":true}`)
			if err := cmdProjectShare(c.args); err != nil {
				t.Fatalf("cmdProjectShare(%v): %v", c.args, err)
			}
			if len(*seen) == 0 || !strings.Contains((*seen)[len(*seen)-1], c.path) {
				t.Errorf("calls = %v, want a hit on %s", *seen, c.path)
			}
		})
	}
}

func TestCmdInvite(t *testing.T) {
	t.Run("create from card", func(t *testing.T) {
		seen := setupCLI(t, 200, `{"status":"ok","token":"raw"}`)
		if err := cmdInvite([]string{"create", "-card", "card1"}); err != nil {
			t.Fatalf("create: %v", err)
		}
		if !strings.Contains((*seen)[0], "/v1/workspaces/sam/invitations") {
			t.Errorf("calls = %v", *seen)
		}
	})
	t.Run("create requires a card", func(t *testing.T) {
		setupCLI(t, 200, `{}`)
		if err := cmdInvite([]string{"create"}); err == nil {
			t.Error("expected error without -card")
		}
	})
	t.Run("list + revoke", func(t *testing.T) {
		setupCLI(t, 200, `{"invitations":[]}`)
		if err := cmdInvite([]string{"list"}); err != nil {
			t.Fatalf("list: %v", err)
		}
		if err := cmdInvite([]string{"revoke", "i1"}); err != nil {
			t.Fatalf("revoke: %v", err)
		}
	})
	t.Run("accept creates a login (ADR-0120: username+password, no token saved)", func(t *testing.T) {
		setupCLI(t, 200, `{"status":"ok","tier":"partner","username":"dana"}`)
		if err := cmdInvite([]string{"accept", "-token", "raw-abc", "-username", "dana", "-password", "hunter2hunter"}); err != nil {
			t.Fatalf("accept: %v", err)
		}
		// No member token is returned anymore — nothing is saved; the invitee runs
		// `collective login` next.
	})
	t.Run("accept requires token + username + password", func(t *testing.T) {
		setupCLI(t, 200, `{}`)
		if err := cmdInvite([]string{"accept", "-token", "raw-abc"}); err == nil {
			t.Error("expected error without username/password")
		}
	})
}

func TestCmdProfile(t *testing.T) {
	t.Run("show self", func(t *testing.T) {
		seen := setupCLI(t, 200, `{"username":"sam"}`)
		if err := cmdProfile([]string{"show"}); err != nil {
			t.Fatalf("show: %v", err)
		}
		if !strings.Contains((*seen)[0], "/v1/partners/sam/profile") {
			t.Errorf("calls = %v", *seen)
		}
	})
	t.Run("set", func(t *testing.T) {
		setupCLI(t, 200, `{"status":"ok"}`)
		if err := cmdProfile([]string{"set", "-availability", "available", "-skills", "Go, styling"}); err != nil {
			t.Fatalf("set: %v", err)
		}
	})
}

func TestCmdNomination(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
	}{
		{"create", []string{"create", "dana", "-rationale", "great"}},
		{"list", []string{"list"}},
		{"approve", []string{"approve", "n1"}},
		{"decline", []string{"decline", "n1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			setupCLI(t, 200, `{"ok":true}`)
			if err := cmdNomination(c.args); err != nil {
				t.Fatalf("cmdNomination(%v): %v", c.args, err)
			}
		})
	}
}

func TestCmdUpstreamErrorSurfaces(t *testing.T) {
	setupCLI(t, 404, `{"reason":"not found"}`)
	if err := cmdNetwork([]string{"remove", "ghost"}); err == nil {
		t.Error("a 404 from the registry should surface as an error")
	}
}
