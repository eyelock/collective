package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// --- pure: buildBundle / buildMarketplaceEntries ----------------------------

func TestBuildBundle(t *testing.T) {
	b := bundleRow{
		Name: "poem", Description: "writes poems", Classification: "assistant",
		SystemPrompt: "be poetic", ResponseField: "poem",
		OwnerUsername: "alice", CollectiveSlug: "c0",
		PublishedAt: time.Date(2026, 5, 23, 10, 0, 0, 0, time.UTC),
	}
	bundle := buildBundle(b, true, "agent-1", "http://reg.test")

	if bundle["$schema"] != ynhPluginSchema || bundle["name"] != "poem" || bundle["version"] != "1.0.0" {
		t.Fatalf("top-level wrong: %+v", bundle)
	}
	author := bundle["author"].(map[string]string)
	if author["url"] != "http://reg.test/v1/partners/alice" {
		t.Errorf("author url = %q", author["url"])
	}
	ca := bundle["collective_agent"].(map[string]any)
	origin := ca["origin"].(map[string]any)
	if origin["agent_id"] != "agent-1" || origin["collective_slug"] != "c0" {
		t.Errorf("origin = %+v", origin)
	}
	if origin["published_at"] != "2026-05-23T10:00:00Z" {
		t.Errorf("published_at = %v", origin["published_at"])
	}
	if got := ca["behaviour"].(map[string]any)["system_prompt"]; got != "be poetic" {
		t.Errorf("system_prompt = %v", got)
	}
	if _, ok := ca["acl_contract"]; ok {
		t.Error("the bundle carries no access list")
	}
}

func TestBuildBundlePromptKey(t *testing.T) {
	behaviour := func(b bundleRow, withPrompt bool) map[string]any {
		ca := buildBundle(b, withPrompt, "a1", "http://reg.test")["collective_agent"].(map[string]any)
		return ca["behaviour"].(map[string]any)
	}
	if got, ok := behaviour(bundleRow{}, true)["system_prompt"]; !ok || got != "" {
		t.Errorf("agent with no prompt: system_prompt = %v (present %v), want present and empty", got, ok)
	}
	if _, ok := behaviour(bundleRow{SystemPrompt: "p"}, false)["system_prompt"]; ok {
		t.Error("a prompt that is not given leaves no key")
	}
}

func TestBuildMarketplaceEntries(t *testing.T) {
	rows := []marketplaceRow{
		{AgentID: "a1", Name: "poem", Description: "d", OwnerUsername: "alice", PublishedAt: time.Date(2026, 5, 23, 10, 0, 0, 0, time.UTC)},
	}
	out := buildMarketplaceEntries(rows, "http://reg.test")
	if len(out) != 1 {
		t.Fatalf("len = %d", len(out))
	}
	if out[0]["name"] != "alice/poem" || out[0]["source"] != "http://reg.test/v1/agents/a1/bundle" {
		t.Errorf("entry = %+v", out[0])
	}
	if out[0]["published_at"] != "2026-05-23T10:00:00Z" {
		t.Errorf("published_at = %v", out[0]["published_at"])
	}
}

func TestBuildMarketplaceEntriesEmpty(t *testing.T) {
	if got := buildMarketplaceEntries(nil, "http://x"); got == nil || len(got) != 0 {
		t.Errorf("want empty non-nil slice, got %+v", got)
	}
}

// --- fake publicationStore --------------------------------------------------

type fakePublicationStore struct {
	publishErr error
	unpubCount int64
	unpubErr   error
	bundle     bundleRow
	bundleErr  error
	slug       string
	slugErr    error
	mktRows    []marketplaceRow
	mktErr     error

	mktPublicOwnersOnly bool
}

func (f *fakePublicationStore) Publish(_ context.Context, _, _, _ string) error { return f.publishErr }
func (f *fakePublicationStore) Unpublish(_ context.Context, _, _ string) (int64, error) {
	return f.unpubCount, f.unpubErr
}
func (f *fakePublicationStore) LoadBundle(_ context.Context, _, _ string) (bundleRow, error) {
	return f.bundle, f.bundleErr
}
func (f *fakePublicationStore) LoadCollectiveSlug(_ context.Context, _ string) (string, error) {
	return f.slug, f.slugErr
}
func (f *fakePublicationStore) MarketplaceRows(_ context.Context, _, _ string, publicOwnersOnly bool) ([]marketplaceRow, error) {
	f.mktPublicOwnersOnly = publicOwnersOnly
	return f.mktRows, f.mktErr
}

func pubServer(p publicationStore, acl aclStore, allowed bool) *server {
	return &server{
		logger:        discardLogger(),
		collectives:   fakeResolver{id: "c-uuid"},
		rbac:          &fakeRBAC{hasAllowed: allowed},
		acl:           acl,
		publications:  p,
		visibility:    &fakeVisibilityDB{},
		workspaces:    &fakeWorkspaceStore{agentScope: "partner", scopeWsID: "w1"},
		publicBaseURL: "http://reg.test",
	}
}

// --- handlePublishAgent -----------------------------------------------------

func TestHandlePublishAgent(t *testing.T) {
	idPath := map[string]string{"id": vAgent}
	meta := func() *fakeACLStore { return &fakeACLStore{owner: "o1", wsID: "w1"} }

	t.Run("agent not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{}, &fakeACLStore{metaErr: pgx.ErrNoRows}, true).handlePublishAgent(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("permission denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{}, meta(), false).handlePublishAgent(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("publish error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{publishErr: errors.New("boom")}, meta(), true).handlePublishAgent(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 with bundle_url", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{}, meta(), true).handlePublishAgent(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := decodeBody(t, rec)["bundle_url"]; got != "http://reg.test/v1/agents/"+vAgent+"/bundle" {
			t.Errorf("bundle_url = %v", got)
		}
	})
}

// --- handleUnpublishAgent ---------------------------------------------------

func TestHandleUnpublishAgent(t *testing.T) {
	idPath := map[string]string{"id": vAgent}
	meta := func() *fakeACLStore { return &fakeACLStore{owner: "o1", wsID: "w1"} }

	t.Run("agent not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{}, &fakeACLStore{metaErr: pgx.ErrNoRows}, true).handleUnpublishAgent(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("permission denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{}, meta(), false).handleUnpublishAgent(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("unpublish error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{unpubErr: errors.New("boom")}, meta(), true).handleUnpublishAgent(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{unpubCount: 1}, meta(), true).handleUnpublishAgent(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- marketplace JSON (unauthenticated) -------------------------------------

func TestHandleMarketplaceJSON(t *testing.T) {
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{mktErr: errors.New("boom")}, &fakeACLStore{}, true).handleMarketplaceJSON(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		p := &fakePublicationStore{slug: "c0", mktRows: []marketplaceRow{{AgentID: "a1", Name: "x", OwnerUsername: "alice"}}}
		pubServer(p, &fakeACLStore{}, true).handleMarketplaceJSON(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestHandlePartnerMarketplaceJSON(t *testing.T) {
	uPath := map[string]string{"username": "alice"}
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{mktErr: errors.New("boom")}, &fakeACLStore{}, true).handlePartnerMarketplaceJSON(rec, req(http.MethodGet, q, "", uPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{}, &fakeACLStore{}, true).handlePartnerMarketplaceJSON(rec, req(http.MethodGet, q, "", uPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// TestPublicReadEndpointsAnonymous guards the regression where the public
// marketplace/bundle endpoints used the strict requireCollective: YNH and other
// anonymous consumers fetch these with ?collective_id= and NO JWT, so the tenant
// must resolve from the query — never 401. Plain httptest.NewRequest carries no
// stamped collective context, unlike req(), so this exercises the anonymous path
// the e2e suite caught but the context-stamping unit tests missed.
func TestPublicReadEndpointsAnonymous(t *testing.T) {
	const aq = "/x?collective_id=c0"
	t.Run("marketplace.json resolves from query, not 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{slug: "c0"}, &fakeACLStore{}, true).
			handleMarketplaceJSON(rec, httptest.NewRequest(http.MethodGet, aq, nil))
		if rec.Code == http.StatusUnauthorized {
			t.Fatalf("anonymous marketplace.json got 401 — must resolve from ?collective_id")
		}
	})
	t.Run("partner marketplace.json resolves from query, not 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, aq, nil)
		r.SetPathValue("username", "alice")
		pubServer(&fakePublicationStore{}, &fakeACLStore{}, true).handlePartnerMarketplaceJSON(rec, r)
		if rec.Code == http.StatusUnauthorized {
			t.Fatalf("anonymous partner marketplace.json got 401")
		}
	})
	t.Run("agent bundle resolves from query, not 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, aq, nil)
		r.SetPathValue("id", vAgent)
		p := &fakePublicationStore{bundle: publicBundle()}
		pubServer(p, &fakeACLStore{}, true).handleAgentBundle(rec, r)
		if rec.Code == http.StatusUnauthorized {
			t.Fatalf("anonymous agent bundle got 401")
		}
	})
}

// --- handleAgentBundle ------------------------------------------------------

func TestHandleAgentBundle(t *testing.T) {
	idPath := map[string]string{"id": vAgent}

	t.Run("not published → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		pubServer(&fakePublicationStore{bundleErr: pgx.ErrNoRows}, &fakeACLStore{}, true).handleAgentBundle(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("success → 200 bundle", func(t *testing.T) {
		rec := httptest.NewRecorder()
		p := &fakePublicationStore{bundle: bundleRow{Name: "poem", OwnerUsername: "alice", CollectiveSlug: "c0"}}
		pubServer(p, &fakeACLStore{}, true).handleAgentBundle(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if decodeBody(t, rec)["name"] != "poem" {
			t.Errorf("bundle name wrong")
		}
	})
	t.Run("no signing key → no X-Collective-Signature header", func(t *testing.T) {
		rec := httptest.NewRecorder()
		p := &fakePublicationStore{bundle: bundleRow{Name: "poem", OwnerUsername: "alice"}}
		pubServer(p, &fakeACLStore{}, true).handleAgentBundle(rec, req(http.MethodGet, q, "", idPath))
		if h := rec.Header().Get("X-Collective-Signature"); h != "" {
			t.Errorf("expected no signature header, got %q", h)
		}
	})
	t.Run("signing key set → X-Collective-Signature verifies", func(t *testing.T) {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		p := &fakePublicationStore{bundle: bundleRow{Name: "poem", OwnerUsername: "alice"}}
		srv := pubServer(p, &fakeACLStore{}, true)
		srv.signingKey = priv
		srv.signingPublicKey = pub
		srv.handleAgentBundle(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		sigB64 := rec.Header().Get("X-Collective-Signature")
		if sigB64 == "" {
			t.Fatal("expected X-Collective-Signature header")
		}
		sig, err := base64.StdEncoding.DecodeString(sigB64)
		if err != nil {
			t.Fatalf("decode sig: %v", err)
		}
		// Re-marshal the body the same way the handler does to verify.
		var body json.RawMessage = rec.Body.Bytes()
		if !ed25519.Verify(pub, body, sig) {
			t.Error("signature verification failed")
		}
	})
}

// publicBundle is a published agent that anyone may see.
func publicBundle() bundleRow {
	return bundleRow{Name: "poem", SystemPrompt: "the-prompt", OwnerUsername: "alice", CollectiveSlug: "c0",
		OwnerScope: "partner", OwnerPartner: "00000000-0000-0000-0000-00000000000a",
		OwnerActive: true, OwnerPublic: true}
}

// --- who is given what ------------------------------------------------------

func TestBundleByCaller(t *testing.T) {
	const (
		owner  = "00000000-0000-0000-0000-00000000000a"
		member = "00000000-0000-0000-0000-00000000000b"
	)
	with := func(change func(*bundleRow)) bundleRow {
		b := publicBundle()
		change(&b)
		return b
	}
	public := publicBundle()
	collectiveOnly := with(func(b *bundleRow) { b.OwnerPublic = false })
	hidden := with(func(b *bundleRow) { b.Hidden = true })
	deactivated := with(func(b *bundleRow) { b.OwnerActive = false })

	get := func(t *testing.T, p *fakePublicationStore, caller, standing string, editPermission bool) *httptest.ResponseRecorder {
		t.Helper()
		srv := pubServer(p, &fakeACLStore{}, editPermission)
		srv.visibility = &fakeVisibilityDB{standing: map[string]string{caller: standing}}
		r := httptest.NewRequest(http.MethodGet, "/x?collective_id=c0", nil)
		r.SetPathValue("id", vAgent)
		if caller != "" {
			r = asCaller(r, caller)
		}
		rec := httptest.NewRecorder()
		srv.handleAgentBundle(rec, r)
		return rec
	}
	notFound := get(t, &fakePublicationStore{bundleErr: pgx.ErrNoRows}, "", "partner", false).Body.String()

	const (
		none = iota
		details
		full
	)
	for name, tc := range map[string]struct {
		bundle           bundleRow
		caller, standing string
		editPermission   bool
		want             int
	}{
		"signed out, public profile":            {public, "", "partner", false, details},
		"signed out, profile not public":        {collectiveOnly, "", "partner", false, none},
		"signed out, hidden":                    {hidden, "", "partner", false, none},
		"signed out, owner deactivated":         {deactivated, "", "partner", false, none},
		"partner, public profile":               {public, member, "partner", false, details},
		"partner, profile not public":           {collectiveOnly, member, "partner", false, details},
		"associate":                             {collectiveOnly, member, "associate", false, details},
		"associate with edit permission":        {collectiveOnly, member, "associate", true, details},
		"partner, hidden":                       {hidden, member, "partner", false, none},
		"partner, owner deactivated":            {deactivated, member, "partner", false, none},
		"owner":                                 {collectiveOnly, owner, "partner", false, full},
		"owner, hidden":                         {hidden, owner, "partner", false, full},
		"member with edit permission":           {public, member, "partner", true, full},
		"member with edit permission, hidden":   {hidden, member, "partner", true, full},
		"editor of a deactivated owner's agent": {deactivated, member, "partner", true, full},
	} {
		t.Run(name, func(t *testing.T) {
			rec := get(t, &fakePublicationStore{bundle: tc.bundle}, tc.caller, tc.standing, tc.editPermission)
			if tc.want == none {
				if rec.Code != http.StatusNotFound || rec.Body.String() != notFound {
					t.Fatalf("= %d %s; want the unpublished 404 %s", rec.Code, rec.Body, notFound)
				}
				return
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body)
			}
			ca := decodeBody(t, rec)["collective_agent"].(map[string]any)
			prompt, ok := ca["behaviour"].(map[string]any)["system_prompt"]
			if ok != (tc.want == full) || (ok && prompt != "the-prompt") {
				t.Errorf("system_prompt = %v (present %v), want present %v", prompt, ok, tc.want == full)
			}
			if _, ok := ca["acl_contract"]; ok {
				t.Error("the bundle carries no access list")
			}
		})
	}
}

func TestMarketplaceListingByCaller(t *testing.T) {
	for name, handler := range map[string]func(*server) http.HandlerFunc{
		"collective": func(s *server) http.HandlerFunc { return s.handleMarketplaceJSON },
		"partner":    func(s *server) http.HandlerFunc { return s.handlePartnerMarketplaceJSON },
	} {
		t.Run(name, func(t *testing.T) {
			p := &fakePublicationStore{slug: "c0"}
			h := handler(pubServer(p, &fakeACLStore{}, false))
			h(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x?collective_id=c0", nil))
			if !p.mktPublicOwnersOnly {
				t.Error("signed out: want public owners only")
			}
			h(httptest.NewRecorder(), req(http.MethodGet, q, "", nil))
			if p.mktPublicOwnersOnly {
				t.Error("signed in: want every owner")
			}
		})
	}
}
