package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// Live-Postgres tests of what an edit of a GitHub or JIRA integration does to its
// webhook secret. Opt-in: needs a migrated database in DEMO_SEED_DSN.

type allowAll struct{}

func (allowAll) HasPermission(context.Context, string, string, string, string, string) (bool, error) {
	return true, nil
}

// archived counts the payloads the gateway keeps of what was delivered to it.
type archived struct{ n int }

func (a *archived) Record(context.Context, string, string, string, []byte) error {
	a.n++
	return nil
}

// hooked is one integration with a webhook secret, a ticket bound to it, and a
// member who has linked the handle that writes on it.
type hooked struct {
	f                   *proofFixture
	kind, adapter       string
	integration, secret string
	ticket, repo        string
	handle, link        string
	who                 member
	archive             *archived
}

func newHooked(t *testing.T, kind, adapter string) *hooked {
	t.Helper()
	f := newProofFixture(t)
	h := &hooked{f: f, kind: kind, adapter: adapter, secret: "old-" + uuid.NewString(), archive: &archived{}}
	f.srv.perms = allowAll{}
	f.srv.inboundLog = h.archive
	creds := map[string]string{"token": "t", "webhook_secret": h.secret}
	if kind == "jira" {
		creds["site_url"] = "https://one.example.invalid"
	}
	h.integration = f.integration(kind, creds)
	ticket, ref := f.bindTask(h.integration)
	h.ticket, h.repo = ticket, strings.TrimSuffix(ref, "/1")
	if kind == "jira" {
		h.repo = "PROJ-" + strings.ToUpper(f.tag)
		ref = h.repo
	}
	bound := "github-issues"
	if kind == "jira" {
		bound = "jira"
	}
	f.exec(`UPDATE task_bindings SET adapter_type = $2, external_ref = $3 WHERE ticket_id = $1`, ticket, bound, ref)
	h.who = f.member("m" + uuid.NewString()[:8])
	h.handle = "handle-" + uuid.NewString()
	h.link = f.claim(h.who, kind, h.handle, h.integration)
	return h
}

// moved is an edit that points h at another server, its token entered again.
func (h *hooked) moved() map[string]string {
	if h.kind == "jira" {
		return map[string]string{"token": "t", "site_url": "https://two.example.invalid"}
	}
	return map[string]string{"token": "t", "api_base": "https://two.example.invalid/api/v3"}
}

// patch edits the integration as the web UI and the CLI do.
func (h *hooked) patch(name string, creds map[string]string) {
	t := h.f.t
	t.Helper()
	body, err := json.Marshal(map[string]any{"display_name": name, "credentials": creds})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPatch, "/v1/integrations/"+h.integration, strings.NewReader(string(body)))
	r = r.WithContext(authctx.WithIdentity(r.Context(), h.f.ann.id, "c0", "", h.f.ann.username))
	r.SetPathValue("id", h.integration)
	w := httptest.NewRecorder()
	h.f.srv.integrationsDeps().HandlePatchIntegration(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("patch = %d: %s", w.Code, w.Body.String())
	}
}

func (h *hooked) delivery(secret, body string) delivery {
	return delivery{adapter: h.adapter, secret: secret, sender: h.handle, body: body, ref: h.repo}
}

func (h *hooked) comments() (n int) {
	h.f.t.Helper()
	if err := h.f.pool.QueryRow(h.f.ctx, `SELECT count(*) FROM ticket_comments WHERE ticket_id = $1`, h.ticket).Scan(&n); err != nil {
		h.f.t.Fatal(err)
	}
	return n
}

var hookedKinds = []struct{ kind, adapter string }{
	{"github", "github-issues"},
	{"github", "github-discussions"},
	{"jira", "jira"},
}

func TestExternalHandles_MoveClearsTheWebhookSecret(t *testing.T) {
	for _, tc := range hookedKinds {
		for name, sent := range map[string]func(h *hooked) map[string]string{
			"left out":  func(*hooked) map[string]string { return map[string]string{} },
			"blank":     func(*hooked) map[string]string { return map[string]string{"webhook_secret": ""} },
			"unchanged": func(h *hooked) map[string]string { return map[string]string{"webhook_secret": h.secret} },
		} {
			t.Run(tc.adapter+" "+name, func(t *testing.T) {
				h := newHooked(t, tc.kind, tc.adapter)
				f := h.f
				line := f.line(h.who, h.link)
				edit := h.moved()
				for k, v := range sent(h) {
					edit[k] = v
				}
				h.patch("", edit)

				// A member can no longer ask for a line, so none can be waiting.
				asked := f.start(h.who, h.link)
				if asked.status != http.StatusBadRequest || !strings.Contains(asked.Reason, "no webhook secret") {
					t.Errorf("start after the move = %d %s", asked.status, asked.raw)
				}
				if asked.Line != "" {
					line = asked.Line
				}
				// A github-discussions delivery stores on no ticket; the archive covers it.
				unsigned := h.delivery("", line)
				unsigned.unsigned = true
				for what, d := range map[string]delivery{
					"signed with the old secret":        h.delivery(h.secret, line),
					"an ordinary comment, old secret":   h.delivery(h.secret, "Hello"),
					"signed with an empty secret":       h.delivery("", line),
					"an ordinary comment, empty secret": h.delivery("", "Hello"),
					"not signed":                        unsigned,
				} {
					if w := f.send(d); w.Code != http.StatusUnauthorized {
						t.Errorf("%s = %d, want 401: %s", what, w.Code, w.Body.String())
					}
				}
				if f.proven(h.link) {
					t.Error("the old server proved the handle")
				}
				if n := h.comments(); n != 0 {
					t.Errorf("%d comments stored", n)
				}
				if h.archive.n != 0 {
					t.Errorf("%d payloads archived", h.archive.n)
				}
			})
		}
	}
}

func TestExternalHandles_MoveWithANewWebhookSecret(t *testing.T) {
	for _, tc := range hookedKinds {
		t.Run(tc.adapter, func(t *testing.T) {
			h := newHooked(t, tc.kind, tc.adapter)
			f := h.f
			fresh := "new-" + uuid.NewString()
			edit := h.moved()
			edit["webhook_secret"] = fresh
			h.patch("", edit)

			line := f.line(h.who, h.link)
			if w := f.send(h.delivery(h.secret, line)); w.Code != http.StatusUnauthorized || f.proven(h.link) {
				t.Errorf("old secret = %d, proven %v", w.Code, f.proven(h.link))
			}
			f.post(h.delivery(fresh, line))
			if !f.proven(h.link) {
				t.Error("the new secret did not prove the handle")
			}
		})
	}
}

// An older web form saved a Jira site address as api_base.
func TestExternalHandles_MoveMadeInTheWebFormClearsTheWebhookSecret(t *testing.T) {
	h := newHooked(t, "jira", "jira")
	h.secret = "web-" + uuid.NewString()
	h.patch("", map[string]string{"token": "t", "api_base": "https://one.example.invalid", "webhook_secret": h.secret})
	moves := func() (n int) {
		if err := h.f.pool.QueryRow(h.f.ctx, `SELECT count(*) FROM integration_moves WHERE integration_id = $1::uuid`, h.integration).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := moves()

	h.patch("", map[string]string{"token": "t", "api_base": "https://two.example.invalid"})

	if got := moves(); got != before+1 {
		t.Errorf("moves recorded = %d, want %d", got, before+1)
	}
	if w := h.f.send(h.delivery(h.secret, "Hello")); w.Code != http.StatusUnauthorized {
		t.Errorf("signed with the old secret = %d, want 401: %s", w.Code, w.Body.String())
	}
}

// A credential saved under the old field name is edited in the web form, which
// shows its address and sends it back as site_url.
func TestExternalHandles_OldSiteFieldNameSavedInTheWebForm(t *testing.T) {
	for name, tc := range map[string]struct {
		edit  map[string]string
		moves int
	}{
		"same address": {map[string]string{"site_url": "https://one.example.invalid"}, 0},
		"new address":  {map[string]string{"site_url": "https://two.example.invalid", "token": "t"}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHooked(t, "jira", "jira")
			f := h.f
			// The store saves what it is given, so this row holds the old name.
			id := f.integration("jira", map[string]string{"token": "t", "api_base": "https://one.example.invalid", "webhook_secret": h.secret})
			h.integration = id

			list, err := f.store.ListCollectiveIntegrations(f.ctx, f.cid)
			if err != nil {
				t.Fatal(err)
			}
			shown := ""
			for _, in := range list {
				if in.ID == id {
					shown = in.Config["site_url"]
				}
			}
			if shown != "https://one.example.invalid" {
				t.Errorf("the edit form is given %q", shown)
			}

			h.patch("", tc.edit)

			var moves int
			if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM integration_moves WHERE integration_id = $1::uuid`, id).Scan(&moves); err != nil {
				t.Fatal(err)
			}
			if moves != tc.moves {
				t.Errorf("moves recorded = %d, want %d", moves, tc.moves)
			}
			creds, err := f.store.GetPartnerIntegrationCreds(f.ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if _, old := creds["api_base"]; old || creds["site_url"] != tc.edit["site_url"] {
				t.Errorf("saved address = %q / %q, want site_url only", creds["site_url"], creds["api_base"])
			}
			if kept := creds["webhook_secret"] == h.secret; kept != (tc.moves == 0) {
				t.Errorf("webhook secret kept = %v", kept)
			}
		})
	}
}

// An admin whose move cleared the secret turns inbound on again with a second
// edit.
func TestExternalHandles_WebhookSecretSetAfterAMove(t *testing.T) {
	h := newHooked(t, "github", "github-issues")
	h.patch("", h.moved())
	fresh := "new-" + uuid.NewString()
	h.patch("", map[string]string{"webhook_secret": fresh})
	h.f.post(h.delivery(fresh, h.f.line(h.who, h.link)))
	if !h.f.proven(h.link) {
		t.Error("the new secret did not prove the handle")
	}
}

func TestExternalHandles_EditThatKeepsTheWebhookSecret(t *testing.T) {
	for _, tc := range hookedKinds {
		for name, edit := range map[string]func(h *hooked) (string, map[string]string){
			"a rename": func(*hooked) (string, map[string]string) {
				return "renamed-" + uuid.NewString(), map[string]string{}
			},
			"a new token": func(*hooked) (string, map[string]string) {
				return "", map[string]string{"token": "other"}
			},
			"the same address again": func(h *hooked) (string, map[string]string) {
				if h.kind == "jira" {
					return "", map[string]string{"token": "t", "site_url": "https://one.example.invalid/"}
				}
				return "", map[string]string{"token": "t", "api_base": "https://api.github.com/"}
			},
		} {
			t.Run(tc.adapter+" "+name, func(t *testing.T) {
				h := newHooked(t, tc.kind, tc.adapter)
				h.patch(edit(h))
				h.f.post(h.delivery(h.secret, h.f.line(h.who, h.link)))
				if !h.f.proven(h.link) {
					t.Error("the secret did not survive the edit")
				}
			})
		}
	}
}
