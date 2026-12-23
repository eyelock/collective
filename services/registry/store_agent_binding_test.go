package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/outbound"
)

// agentBindingServer wires the store + workspace + acl fakes the agent-binding
// handler needs (the agent guard reads acl.AgentMeta). The store→agent binding
// survives ADR-0085 as the RUNTIME grain (the bundle placement moved to skills).
func agentBindingServer(st *fakeStoreStore, ws *fakeWorkspaceStore, acl *fakeACLStore) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		stores:      st,
		workspaces:  ws,
		acl:         acl,
	}
}

func TestCreateBinding_StoreGrainToAgent_OwnerBindsBoth(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}, createBindingID: "b1"}
	ws := &fakeWorkspaceStore{isOwner: true}         // owns the store
	acl := &fakeACLStore{owner: vCaller, wsID: "w1"} // owns the agent
	rec := httptest.NewRecorder()
	body := `{"grain":"store","context_kind":"agent","context_id":"agent-1"}`
	agentBindingServer(st, ws, acl).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("bind store->agent (double owner) = %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestCreateBinding_AgentNotOwnedSilentlyDenied(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	ws := &fakeWorkspaceStore{isOwner: true}                // owns the store
	acl := &fakeACLStore{owner: "someone-else", wsID: "w1"} // does NOT own the agent
	rec := httptest.NewRecorder()
	body := `{"grain":"store","context_kind":"agent","context_id":"agent-1"}`
	agentBindingServer(st, ws, acl).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("bind to an agent the caller does not own = %d, want 404 (silent denial)", rec.Code)
	}
}

func TestCreateBinding_ItemGrainToAgentRejected(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	ws := &fakeWorkspaceStore{isOwner: true}
	acl := &fakeACLStore{owner: vCaller, wsID: "w1"}
	rec := httptest.NewRecorder()
	body := `{"grain":"item","item_id":"i1","context_kind":"agent","context_id":"agent-1"}`
	agentBindingServer(st, ws, acl).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("item->agent reference = %d, want 400 (only store grain grounds an agent)", rec.Code)
	}
}

func TestHandleAgentStores_OwnerListsRuntimeStores(t *testing.T) {
	st := &fakeStoreStore{
		ctxBindings: []storeBindingRow{
			{ID: "b1", StoreID: "s1", Grain: "store", ContextKind: "agent", ContextID: "agent-1"},
		},
		storeByID: storeRow{ID: "s1", Name: "Blueprints", Backend: "native"},
		listItems: []storeItemRow{{ID: "i1", Kind: "file"}},
	}
	ws := &fakeWorkspaceStore{}
	acl := &fakeACLStore{owner: vCaller, wsID: "w1"}
	rec := httptest.NewRecorder()
	agentBindingServer(st, ws, acl).handleAgentStores(rec, req(http.MethodGet, "/v1/agents/agent-1/stores", "", map[string]string{"id": "agent-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("owner lists runtime stores = %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Blueprints") || !strings.Contains(rec.Body.String(), `"binding_id":"b1"`) {
		t.Fatalf("expected the store name + binding id in the payload: %s", rec.Body.String())
	}
}

func TestHandleAgentStores_NonOwnerSilentlyDenied(t *testing.T) {
	st := &fakeStoreStore{}
	ws := &fakeWorkspaceStore{}
	acl := &fakeACLStore{owner: "someone-else", wsID: "w1"}
	rec := httptest.NewRecorder()
	agentBindingServer(st, ws, acl).handleAgentStores(rec, req(http.MethodGet, "/v1/agents/agent-1/stores", "", map[string]string{"id": "agent-1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner agent-stores read = %d, want 404 (runtime set not enumerable)", rec.Code)
	}
}

// --- skill binding (ADR-0085, the packaging grain) --------------------------

// skillBindingServer wires the fakes the skill-binding handler needs. The skill
// guard resolves the skill's workspace via plugins.GetPluginWorkspaceIDForSkill
// and requires the caller owns that workspace (= owns the store, checked first).
func skillBindingServer(st *fakeStoreStore, ws *fakeWorkspaceStore, pl *fakePluginStore) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		stores:      st,
		workspaces:  ws,
		plugins:     pl,
	}
}

func TestCreateBinding_StoreGrainToSkill_SameWorkspace(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}, createBindingID: "b1"}
	ws := &fakeWorkspaceStore{isOwner: true}                                                                             // owns the store's workspace
	pl := &fakePluginStore{getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return "w1", nil }} // skill in the same workspace
	rec := httptest.NewRecorder()
	body := `{"grain":"store","context_kind":"skill","context_id":"skill-1"}`
	skillBindingServer(st, ws, pl).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("bind store->skill (same ws) = %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestCreateBinding_SkillInOtherWorkspaceSilentlyDenied(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	ws := &fakeWorkspaceStore{isOwner: true}
	pl := &fakePluginStore{getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return "w2", nil }} // skill in a DIFFERENT workspace
	rec := httptest.NewRecorder()
	body := `{"grain":"store","context_kind":"skill","context_id":"skill-1"}`
	skillBindingServer(st, ws, pl).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("bind to a cross-workspace skill = %d, want 404 (not enumerable)", rec.Code)
	}
}

func TestCreateBinding_UnknownSkillSilentlyDenied(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	ws := &fakeWorkspaceStore{isOwner: true}
	pl := &fakePluginStore{getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return "", pgx.ErrNoRows }} // skill does not exist
	rec := httptest.NewRecorder()
	body := `{"grain":"store","context_kind":"skill","context_id":"missing"}`
	skillBindingServer(st, ws, pl).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("bind to a missing skill = %d, want 404 (silent denial)", rec.Code)
	}
}

func TestCreateBinding_ItemGrainToSkillRejected(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	ws := &fakeWorkspaceStore{isOwner: true}
	pl := &fakePluginStore{getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return "w1", nil }}
	rec := httptest.NewRecorder()
	body := `{"grain":"item","item_id":"i1","context_kind":"skill","context_id":"skill-1"}`
	skillBindingServer(st, ws, pl).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("item->skill reference = %d, want 400 (only store grain packages a skill)", rec.Code)
	}
}

func TestHandleSkillStores_OwnerListsPackagingStores(t *testing.T) {
	st := &fakeStoreStore{
		ctxBindings: []storeBindingRow{
			{ID: "b1", StoreID: "s1", Grain: "store", ContextKind: "skill", ContextID: "skill-1"},
		},
		storeByID: storeRow{ID: "s1", Name: "Blueprints", Backend: "native"},
		listItems: []storeItemRow{{ID: "i1", Kind: "file"}},
	}
	ws := &fakeWorkspaceStore{isOwner: true}
	pl := &fakePluginStore{getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return "w1", nil }}
	rec := httptest.NewRecorder()
	skillBindingServer(st, ws, pl).handleSkillStores(rec, req(http.MethodGet, "/v1/skills/skill-1/stores", "", map[string]string{"id": "skill-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("owner lists packaging stores = %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Blueprints") || !strings.Contains(rec.Body.String(), `"binding_id":"b1"`) {
		t.Fatalf("expected the store name + binding id in the payload: %s", rec.Body.String())
	}
}

func TestHandleSkillStores_NonOwnerSilentlyDenied(t *testing.T) {
	st := &fakeStoreStore{}
	ws := &fakeWorkspaceStore{isOwner: false} // does NOT own the skill's workspace
	pl := &fakePluginStore{getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return "w1", nil }}
	rec := httptest.NewRecorder()
	skillBindingServer(st, ws, pl).handleSkillStores(rec, req(http.MethodGet, "/v1/skills/skill-1/stores", "", map[string]string{"id": "skill-1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner skill-stores read = %d, want 404 (packaging set not enumerable)", rec.Code)
	}
}

// --- skill packaging export (ADR-0085) --------------------------------------

func TestAppendSkillPackaging_NativeStoreMaterialisesFlatReferences(t *testing.T) {
	ks := newTestKeyStore(t)
	wsID := uuid.New()
	body := []byte("the grounding doc body\n")

	st := &fakeStoreStore{
		skillPackaging: []storeRow{{ID: "s1", Name: "Blueprints", Backend: "native", WorkspaceID: wsID.String()}},
		listItems: []storeItemRow{
			{ID: "i1", Kind: "file", Title: "spec.md", BackendKey: "spec.md"},
			{ID: "i2", Kind: "link", Title: "Council site", URL: "https://example.com/council"},
		},
		nativeContent: body,
		nativeItem:    storeItemRow{ID: "i1", ContentType: "text/markdown"},
	}
	s := &server{logger: discardLogger(), stores: st, keyStore: ks}

	skills := []skillRow{{ID: "sk1", Name: "advisor"}}
	files, err := s.appendSkillPackaging(context.Background(), "c-uuid", wsID, skills)
	if err != nil {
		t.Fatalf("appendSkillPackaging: %v", err)
	}
	got := map[string]string{}
	var paths []string
	for _, f := range files {
		got[f.path] = string(f.content)
		paths = append(paths, f.path)
	}
	// FLAT — the store name must NEVER appear in the path.
	const fileRef = "skills/advisor/references/spec.md"
	const linksRef = "skills/advisor/references/links.md"
	if _, ok := got[fileRef]; !ok {
		t.Fatalf("expected flat file item at %s; got paths %v", fileRef, paths)
	}
	if got[fileRef] != string(body) {
		t.Fatalf("file content not round-tripped: %q", got[fileRef])
	}
	for p := range got {
		if strings.Contains(p, "Blueprints") {
			t.Fatalf("store name leaked into a bundle path: %s", p)
		}
	}
	if !strings.Contains(got[linksRef], "https://example.com/council") {
		t.Fatalf("expected the link in the manifest at %s; got %q", linksRef, got[linksRef])
	}
}

// Two stores packaging one skill that carry the same item name fail the whole export,
// naming both stores and the item (provenance must never disambiguate a path).
func TestAppendSkillPackaging_CollisionFailsExport(t *testing.T) {
	ks := newTestKeyStore(t)
	wsID := uuid.New()
	st := &fakeStoreStore{
		skillPackaging: []storeRow{
			{ID: "s1", Name: "Store A", Backend: "native", WorkspaceID: wsID.String()},
			{ID: "s2", Name: "Store B", Backend: "native", WorkspaceID: wsID.String()},
		},
		// Both stores' ListItems return the same fake set (the fake is not per-store);
		// that is exactly the collision case — the same name "spec.md" twice.
		listItems:     []storeItemRow{{ID: "i1", Kind: "file", Title: "spec.md", BackendKey: "spec.md"}},
		nativeContent: []byte("x"),
		nativeItem:    storeItemRow{ID: "i1"},
	}
	s := &server{logger: discardLogger(), stores: st, keyStore: ks}
	_, err := s.appendSkillPackaging(context.Background(), "c-uuid", wsID, []skillRow{{ID: "sk1", Name: "advisor"}})
	if err == nil {
		t.Fatal("an item-name collision across packaging stores must fail the export")
	}
	if !strings.Contains(err.Error(), "Store A") || !strings.Contains(err.Error(), "Store B") || !strings.Contains(err.Error(), "spec.md") {
		t.Fatalf("collision error must name BOTH stores and the item: %v", err)
	}
}

// One merged links.md per skill references dir, sectioned by source store.
func TestRenderSkillLinksManifest_MergesAndSectionsByStore(t *testing.T) {
	md := renderSkillLinksManifest("advisor", []skillLinkSection{
		{store: "Zoning", links: []storeItemRow{{Kind: "link", Title: "Plan", URL: "https://z.example/plan"}}},
		{store: "Codes", links: []storeItemRow{{Kind: "link", URL: "https://c.example/code"}}},
	})
	s := string(md)
	// Both store sections present (prose headers, not path segments).
	if !strings.Contains(s, "## Zoning") || !strings.Contains(s, "## Codes") {
		t.Fatalf("manifest must section by source store: %s", s)
	}
	// Title falls back to the URL when empty.
	if !strings.Contains(s, "https://c.example/code") {
		t.Fatalf("manifest must list a titleless link by URL: %s", s)
	}
	// Deterministic section order (Codes before Zoning, sorted by store name).
	if strings.Index(s, "## Codes") > strings.Index(s, "## Zoning") {
		t.Fatalf("manifest sections must be deterministically ordered: %s", s)
	}
}

func TestAppendSkillPackaging_FetchFailureFailsExport(t *testing.T) {
	wsID := uuid.New()
	st := &fakeStoreStore{
		skillPackaging: []storeRow{{ID: "s1", Name: "Blueprints", Backend: "native", WorkspaceID: wsID.String()}},
		listItems:      []storeItemRow{{ID: "i1", Kind: "file", Title: "spec.md", BackendKey: "spec.md"}},
		nativeErr:      errors.New("decrypt boom"),
	}
	s := &server{logger: discardLogger(), stores: st, keyStore: newTestKeyStore(t)}
	_, err := s.appendSkillPackaging(context.Background(), "c-uuid", wsID, []skillRow{{ID: "sk1", Name: "advisor"}})
	if err == nil {
		t.Fatal("a packaging fetch failure must fail the whole export, never ship partial")
	}
	if !strings.Contains(err.Error(), "spec.md") {
		t.Fatalf("error should name the failing item actionably: %v", err)
	}
}

func TestAppendSkillPackaging_OverCapFailsExport(t *testing.T) {
	wsID := uuid.New()
	big := bytes.Repeat([]byte("x"), int(maxSkillGroundingBytes)+1)
	st := &fakeStoreStore{
		skillPackaging: []storeRow{{ID: "s1", Name: "Blueprints", Backend: "native", WorkspaceID: wsID.String()}},
		listItems:      []storeItemRow{{ID: "i1", Kind: "file", Title: "huge.bin", BackendKey: "huge.bin"}},
		nativeContent:  big,
		nativeItem:     storeItemRow{ID: "i1"},
	}
	s := &server{logger: discardLogger(), stores: st, keyStore: newTestKeyStore(t)}
	_, err := s.appendSkillPackaging(context.Background(), "c-uuid", wsID, []skillRow{{ID: "sk1", Name: "advisor"}})
	if err == nil || !strings.Contains(err.Error(), "cap") {
		t.Fatalf("over-cap packaging must fail with a cap error, got %v", err)
	}
}

// A backend that PANICS mid-fetch must fail the export cleanly, never crash the registry.
func TestAppendSkillPackaging_BackendPanicBecomesError(t *testing.T) {
	wsID := uuid.New()
	st := &fakeStoreStore{
		skillPackaging: []storeRow{{ID: "s1", Name: "Repo Store", Backend: "github-repo", WorkspaceID: wsID.String(), Repo: "octo/x"}},
	}
	st.ghPanic = true
	s := &server{logger: discardLogger(), stores: st, keyStore: newTestKeyStore(t)}
	_, err := s.appendSkillPackaging(context.Background(), "c-uuid", wsID, []skillRow{{ID: "sk1", Name: "advisor"}})
	if err == nil {
		t.Fatal("a backend panic must surface as a clean export error, never crash")
	}
	if !strings.Contains(err.Error(), "advisor") {
		t.Fatalf("error should name the failing skill: %v", err)
	}
}

func TestAppendSkillPackaging_NoStoreLayerIsNoop(t *testing.T) {
	s := &server{logger: discardLogger()} // s.stores == nil (the assembleBundle unit tests)
	files, err := s.appendSkillPackaging(context.Background(), "c-uuid", uuid.New(), []skillRow{{ID: "sk1", Name: "x"}})
	if err != nil || len(files) != 0 {
		t.Fatalf("nil store layer should be a no-op; got %d files, err %v", len(files), err)
	}
}

func TestSanitizeSegment_NeverEscapesReferencesDir(t *testing.T) {
	cases := map[string]string{
		"../../etc/passwd": "-.-etc-passwd", // no separators, no ".." traversal survives
		"a/b":              "a-b",
		"  ":               "store",
		"normal":           "normal",
	}
	for in, want := range cases {
		if got := sanitizeSegment(in); got != want {
			t.Fatalf("sanitizeSegment(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(sanitizeSegment(in), "/") {
			t.Fatalf("sanitizeSegment(%q) leaked a path separator", in)
		}
	}
}

func TestBackendItemsToRows_AndItemName(t *testing.T) {
	rows := backendItemsToRows("s1", []BackendItem{{Key: "dir/leaf.txt", Title: "Leaf", SizeBytes: 7}})
	if len(rows) != 1 || rows[0].Kind != "file" || rows[0].StoreID != "s1" {
		t.Fatalf("backendItemsToRows shape: %+v", rows)
	}
	// the on-disk name keeps just the leaf of a pathful backend key
	if got := groundingItemName(rows[0]); got != "leaf.txt" {
		t.Fatalf("groundingItemName(path key) = %q, want leaf.txt", got)
	}
	if got := groundingItemName(storeItemRow{Title: "Only Title"}); got != "Only Title" {
		t.Fatalf("groundingItemName(title fallback) = %q", got)
	}
	if got := groundingItemName(storeItemRow{}); got != "item" {
		t.Fatalf("groundingItemName(empty) = %q, want item", got)
	}
}

// s3 export branch: items list live from the bucket and bytes fetch through the adapter.
func TestAppendSkillPackaging_S3StoreStreamsFromBucket(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1") // the fake bucket is on loopback
	store := map[string][]byte{
		"/my-bucket/store/plan.pdf":  []byte("%PDF-1.7 plan bytes"),
		"/my-bucket/store/notes.txt": []byte("the notes"),
	}
	srv := s3Server(t, store)
	defer srv.Close()

	st := &fakeStoreStore{
		skillPackaging: []storeRow{{ID: "s1", Name: "Bucket Store", Backend: "s3", WorkspaceID: uuid.New().String()}},
		s3creds: s3Creds{
			EndpointURL: srv.URL, AccessKey: "AKIAEXAMPLE", SecretKey: "secret",
			Bucket: "my-bucket", Prefix: "store",
		},
	}
	s := &server{logger: discardLogger(), stores: st, keyStore: newTestKeyStore(t)}
	files, err := s.appendSkillPackaging(context.Background(), "c-uuid", uuid.New(), []skillRow{{ID: "sk1", Name: "advisor"}})
	if err != nil {
		t.Fatalf("s3 packaging export: %v", err)
	}
	got := map[string]string{}
	for _, f := range files {
		got[f.path] = string(f.content)
	}
	if got["skills/advisor/references/plan.pdf"] != "%PDF-1.7 plan bytes" {
		t.Fatalf("s3 file not materialised/round-tripped flat: %v", got)
	}
	if _, ok := got["skills/advisor/references/notes.txt"]; !ok {
		t.Fatalf("second s3 file missing: %v", got)
	}
}

// github-repo export branch: items list + bytes come from the Contents API.
func TestAppendSkillPackaging_GithubStoreStreamsFromRepo(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/contents/") || strings.HasSuffix(r.URL.Path, "/contents"):
			_, _ = w.Write([]byte(`[{"path":"README.md","name":"README.md","type":"file","size":5}]`))
		case strings.Contains(r.URL.Path, "/contents/README.md"):
			// base64("hello") = aGVsbG8=
			_, _ = w.Write([]byte(`{"path":"README.md","name":"README.md","type":"file","size":5,"content":"aGVsbG8=","encoding":"base64"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gh.Close()

	st := &fakeStoreStore{
		skillPackaging: []storeRow{{ID: "s1", Name: "Repo Store", Backend: "github-repo", WorkspaceID: uuid.New().String(), Repo: "octo/hello"}},
		ghToken:        "tkn",
		ghRepo:         "octo/hello",
	}
	s := &server{logger: discardLogger(), stores: st, keyStore: newTestKeyStore(t), githubAPIBase: gh.URL}
	files, err := s.appendSkillPackaging(context.Background(), "c-uuid", uuid.New(), []skillRow{{ID: "sk1", Name: "advisor"}})
	if err != nil {
		t.Fatalf("github packaging export: %v", err)
	}
	for _, f := range files {
		if f.path == "skills/advisor/references/README.md" {
			if string(f.content) != "hello" {
				t.Fatalf("github file content = %q, want hello", f.content)
			}
			return
		}
	}
	t.Fatalf("github file not materialised flat; got %d files", len(files))
}
