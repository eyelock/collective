package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The context-stores read (slice 2) is party-guarded: a party sees the bound
// stores' items + referenced items; a non-party is silently denied (404).

func TestContextStores_CollaborationPartyReads(t *testing.T) {
	st := &fakeStoreStore{
		ctxBindings: []storeBindingRow{
			{ID: "b1", StoreID: "s1", Grain: "store", ContextKind: "collaboration", ContextID: "ask-1"},
			{ID: "b2", StoreID: "s1", ItemID: "i9", Grain: "item", ContextKind: "collaboration", ContextID: "ask-1"},
		},
		storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native", Name: "Store A"},
		listItems: []storeItemRow{{ID: "i1", Kind: "file", Title: "spec.pdf"}},
		itemByID:  storeItemRow{ID: "i9", Kind: "link", Title: "Spec site", URL: "https://e.x"},
	}
	ws := &fakeWorkspaceStore{isOwner: false}
	// the caller is the ask's asker → a party
	parties := map[string][]string{"collaboration/ask-1": {vCaller, "99999999-9999-9999-9999-999999999999"}}
	rec := httptest.NewRecorder()
	storeServerParties(st, ws, parties).handleContextStores(rec,
		req(http.MethodGet, "/v1/contexts/collaboration/ask-1/stores", "",
			map[string]string{"kind": "collaboration", "id": "ask-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("party read = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	body := storeBody(t, rec)
	stores, _ := body["stores"].([]any)
	if len(stores) != 1 {
		t.Fatalf("want 1 bound store, got %d", len(stores))
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("want 1 referenced item, got %d", len(items))
	}
}

func TestContextStores_NonPartySilentlyDenied(t *testing.T) {
	st := &fakeStoreStore{}
	ws := &fakeWorkspaceStore{isOwner: false}
	// the caller is neither party to ask-1
	parties := map[string][]string{"collaboration/ask-1": {"someone-else", "another"}}
	rec := httptest.NewRecorder()
	storeServerParties(st, ws, parties).handleContextStores(rec,
		req(http.MethodGet, "/v1/contexts/collaboration/ask-1/stores", "",
			map[string]string{"kind": "collaboration", "id": "ask-1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-party = %d, want 404 silent denial", rec.Code)
	}
}

func TestContextStores_ProjectMemberReads(t *testing.T) {
	st := &fakeStoreStore{
		ctxBindings: []storeBindingRow{{ID: "b1", StoreID: "s1", Grain: "store", ContextKind: "project", ContextID: "p1"}},
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native", Name: "Store B"},
		listItems:   []storeItemRow{{ID: "i1", Kind: "file", Title: "a"}},
	}
	ws := &fakeWorkspaceStore{isOwner: false}
	parties := map[string][]string{"project/p1": {vCaller}} // the caller is a project member
	rec := httptest.NewRecorder()
	storeServerParties(st, ws, parties).handleContextStores(rec,
		req(http.MethodGet, "/v1/contexts/project/p1/stores", "",
			map[string]string{"kind": "project", "id": "p1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("project member read = %d, want 200", rec.Code)
	}
}

// ADR-0084: a review and a consultancy are party-readable contexts. A party sees
// the bound store payload; a non-party is silently denied.
func TestContextStores_ReviewAndConsultancyPartyReads(t *testing.T) {
	for _, kind := range []string{"review", "consultancy"} {
		st := &fakeStoreStore{
			ctxBindings: []storeBindingRow{{ID: "b1", StoreID: "s1", Grain: "store", ContextKind: kind, ContextID: "x1"}},
			storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native", Name: "Crate"},
			listItems:   []storeItemRow{{ID: "i1", Kind: "file", Title: "brief.pdf"}},
		}
		ws := &fakeWorkspaceStore{isOwner: false}
		parties := map[string][]string{kind + "/x1": {vCaller, "99999999-9999-9999-9999-999999999999"}}
		rec := httptest.NewRecorder()
		storeServerParties(st, ws, parties).handleContextStores(rec,
			req(http.MethodGet, "/v1/contexts/"+kind+"/x1/stores", "", map[string]string{"kind": kind, "id": "x1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s party read = %d, want 200 (%s)", kind, rec.Code, rec.Body.String())
		}
		// a non-party (empty resolver entry for this caller) is silently denied
		rec2 := httptest.NewRecorder()
		none := map[string][]string{kind + "/x1": {"stranger-a", "stranger-b"}}
		storeServerParties(st, ws, none).handleContextStores(rec2,
			req(http.MethodGet, "/v1/contexts/"+kind+"/x1/stores", "", map[string]string{"kind": kind, "id": "x1"}))
		if rec2.Code != http.StatusNotFound {
			t.Fatalf("%s non-party = %d, want 404", kind, rec2.Code)
		}
	}
}

func TestContextStores_UnknownKindDenied(t *testing.T) {
	// 'agent' is NOT a party kind (ADR-0084 §3) — the context read rejects it so an
	// agent's grounding set is never enumerable through this surface.
	rec := httptest.NewRecorder()
	storeServer(&fakeStoreStore{}, &fakeWorkspaceStore{}).handleContextStores(rec,
		req(http.MethodGet, "/v1/contexts/agent/a1/stores", "",
			map[string]string{"kind": "agent", "id": "a1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown kind = %d, want 404", rec.Code)
	}
}

func TestMyStoreContexts_ReturnsTouchedContexts(t *testing.T) {
	st := &fakeStoreStore{ctxForOwner: []contextRef{
		{Kind: "collaboration", ID: "ask-1"},
		{Kind: "project", ID: "p1"},
	}}
	rec := httptest.NewRecorder()
	storeServer(st, &fakeWorkspaceStore{}).handleMyStoreContexts(rec,
		req(http.MethodGet, "/v1/me/store-contexts", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	ctxs, _ := storeBody(t, rec)["contexts"].([]any)
	if len(ctxs) != 2 {
		t.Fatalf("want 2 contexts, got %d", len(ctxs))
	}
}

func TestRenameStore_OwnerRenames(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1"}}
	ws := &fakeWorkspaceStore{isOwner: true}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleRenameStore(rec,
		req(http.MethodPatch, "/v1/stores/s1", `{"name":"New name"}`, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("owner rename = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if got := storeBody(t, rec)["name"]; got != "New name" {
		t.Fatalf("name = %v, want New name", got)
	}
}

func TestRenameStore_NonOwnerDenied(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1"}}
	ws := &fakeWorkspaceStore{isOwner: false}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleRenameStore(rec,
		req(http.MethodPatch, "/v1/stores/s1", `{"name":"x"}`, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner rename = %d, want 404", rec.Code)
	}
}

func TestRenameStore_EmptyNameRejected(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1"}}
	ws := &fakeWorkspaceStore{isOwner: true}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleRenameStore(rec,
		req(http.MethodPatch, "/v1/stores/s1", `{"name":"  "}`, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty name = %d, want 400", rec.Code)
	}
}
