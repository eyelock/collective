package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// storeServer builds a server wired with the given fakes + an empty party resolver
// (no context admits anyone). Tests that exercise bound-party reads set the
// resolver via storeServerParties. The shared req() helper stamps
// ctxKeyPartnerID=vCaller and ctxKeyCollectiveSlug="c0".
func storeServer(st *fakeStoreStore, ws *fakeWorkspaceStore) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		stores:      st,
		workspaces:  ws,
		parties:     fakePartyResolver{},
	}
}

// storeServerParties is storeServer with a party resolver wired — for the
// bound-party read branches (ADR-0084). parties maps "kind/id" → party partner ids.
func storeServerParties(st *fakeStoreStore, ws *fakeWorkspaceStore, parties map[string][]string) *server {
	s := storeServer(st, ws)
	s.parties = fakePartyResolver{parties: parties}
	return s
}

func storeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return m
}

func TestListItems_OwnerReads(t *testing.T) {
	st := &fakeStoreStore{
		storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		listItems: []storeItemRow{{ID: "i1", Kind: "file", Title: "spec.pdf"}},
	}
	ws := &fakeWorkspaceStore{isOwner: true}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("owner read = %d, want 200", rec.Code)
	}
}

func TestListItems_BoundProjectPartyReads(t *testing.T) {
	st := &fakeStoreStore{
		storeByID:  storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		ctxToStore: []contextRef{{Kind: "project", ID: "p1"}},
		listItems:  []storeItemRow{{ID: "i1"}},
	}
	ws := &fakeWorkspaceStore{isOwner: false}               // not the owner — admitted via binding
	parties := map[string][]string{"project/p1": {vCaller}} // the caller is a project member
	rec := httptest.NewRecorder()
	storeServerParties(st, ws, parties).handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("bound project party read = %d, want 200", rec.Code)
	}
}

func TestListItems_BoundCollaborationPartyReads(t *testing.T) {
	st := &fakeStoreStore{
		storeByID:  storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		ctxToStore: []contextRef{{Kind: "collaboration", ID: "ask-1"}},
		listItems:  []storeItemRow{{ID: "i1"}},
	}
	ws := &fakeWorkspaceStore{isOwner: false}
	// the caller is the ask's asker
	parties := map[string][]string{"collaboration/ask-1": {vCaller, "99999999-9999-9999-9999-999999999999"}}
	rec := httptest.NewRecorder()
	storeServerParties(st, ws, parties).handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("bound collaboration party read = %d, want 200", rec.Code)
	}
}

func TestListItems_NonPartySilentlyDenied(t *testing.T) {
	st := &fakeStoreStore{
		storeByID:  storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		ctxToStore: []contextRef{{Kind: "project", ID: "p1"}},
	}
	ws := &fakeWorkspaceStore{isOwner: false}
	// the caller is party to nothing — the empty resolver admits no one
	parties := map[string][]string{"project/p1": {"someone-else", "another"}}
	rec := httptest.NewRecorder()
	storeServerParties(st, ws, parties).handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-party = %d, want 404 (silent denial)", rec.Code)
	}
}

// GET /v1/stores/{id}/items (native backend) gains ADR-0139 pagination (was
// previously unbounded).
func TestListItems_Pagination(t *testing.T) {
	items := func(n int) []storeItemRow {
		out := make([]storeItemRow, n)
		for i := range out {
			out[i] = storeItemRow{ID: fmt.Sprintf("i%d", i)}
		}
		return out
	}
	ws := &fakeWorkspaceStore{isOwner: true}

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		st := &fakeStoreStore{
			storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
			listItems: items(3),
		}
		rec := httptest.NewRecorder()
		storeServer(st, ws).handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items?limit=2", "", map[string]string{"id": "s1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []storeItemRow
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("items = %d, want page trimmed to limit=2", len(got))
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		st := &fakeStoreStore{
			storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
			listItems: items(2),
		}
		rec := httptest.NewRecorder()
		storeServer(st, ws).handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items?limit=5", "", map[string]string{"id": "s1"}))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})
}

func TestCreateStore_GithubNeedsRepoAndIntegration(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: true}
	st := &fakeStoreStore{}
	rec := httptest.NewRecorder()
	body := `{"name":"specs","backend":"github-repo"}` // missing repo + integration
	storeServer(st, ws).handleCreateStore(rec, req(http.MethodPost, "/v1/workspaces/acme/stores", body, map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("incomplete github-repo = %d, want 400", rec.Code)
	}
}

func TestCreateItem_WriteToReadOnlyBackendRejected(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "github-repo", Repo: "acme/specs"}}
	ws := &fakeWorkspaceStore{isOwner: true}
	rec := httptest.NewRecorder()
	body := `{"title":"x","url":"https://e.x"}`
	storeServer(st, ws).handleCreateItem(rec, req(http.MethodPost, "/v1/stores/s1/items", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("write to github-repo = %d, want 400 (read/reference only)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "read/reference") {
		t.Fatalf("reason should explain read/reference: %s", rec.Body.String())
	}
}

func TestCreateLinkItem_Native(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}, createItemID: "i9"}
	ws := &fakeWorkspaceStore{isOwner: true}
	rec := httptest.NewRecorder()
	body := `{"title":"Spec","url":"https://example.com/spec"}`
	storeServer(st, ws).handleCreateItem(rec, req(http.MethodPost, "/v1/stores/s1/items", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("create link = %d (%s)", rec.Code, rec.Body.String())
	}
	if storeBody(t, rec)["item_id"] != "i9" {
		t.Fatalf("item_id not echoed: %s", rec.Body.String())
	}
}

func TestDeleteItem_ReportsRemovedReferences(t *testing.T) {
	st := &fakeStoreStore{
		itemByID:    storeItemRow{ID: "i1", StoreID: "s1", Kind: "file"},
		itemStoreID: "s1",
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		ctxToItem:   []contextRef{{Kind: "collaboration", ID: "ask-1"}, {Kind: "project", ID: "p1"}},
	}
	ws := &fakeWorkspaceStore{isOwner: true}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleDeleteItem(rec, req(http.MethodDelete, "/v1/items/i1", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d", rec.Code)
	}
	if got := storeBody(t, rec)["removed_references"]; got != float64(2) {
		t.Fatalf("removed_references = %v, want 2 (delete must not strand silently)", got)
	}
}

func TestCreateBinding_RejectsUnknownContextKind(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	ws := &fakeWorkspaceStore{isOwner: true}
	rec := httptest.NewRecorder()
	body := `{"grain":"store","context_kind":"forum","context_id":"f1"}`
	storeServer(st, ws).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("forum (future rung) context_kind = %d, want 400", rec.Code)
	}
}

func TestCreateBinding_StoreGrainToProject(t *testing.T) {
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}, createBindingID: "b1"}
	ws := &fakeWorkspaceStore{isOwner: true}
	rec := httptest.NewRecorder()
	body := `{"grain":"store","context_kind":"project","context_id":"p1"}`
	storeServer(st, ws).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("bind store->project = %d (%s)", rec.Code, rec.Body.String())
	}
}

// ADR-0084: a store may bind to a review or a consultancy (the two new party
// kinds). The owner-on-the-store guard is unchanged; the handler accepts the kinds.
func TestCreateBinding_StoreGrainToReviewAndConsultancy(t *testing.T) {
	for _, kind := range []string{"review", "consultancy"} {
		st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}, createBindingID: "b1"}
		ws := &fakeWorkspaceStore{isOwner: true}
		rec := httptest.NewRecorder()
		body := `{"grain":"store","context_kind":"` + kind + `","context_id":"x1"}`
		storeServer(st, ws).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("bind store->%s = %d (%s)", kind, rec.Code, rec.Body.String())
		}
	}
}

func TestCreateStore_NonOwnerSilentlyDenied(t *testing.T) {
	st := &fakeStoreStore{}
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: false}
	rec := httptest.NewRecorder()
	body := `{"name":"stores"}`
	storeServer(st, ws).handleCreateStore(rec, req(http.MethodPost, "/v1/workspaces/acme/stores", body, map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner create = %d, want 404 (silent denial)", rec.Code)
	}
}

// --- create store: happy native + validation + collision --------------------

func TestCreateStore_NativeHappy(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: true}
	st := &fakeStoreStore{createStoreID: "s9"}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleCreateStore(rec, req(http.MethodPost, "/v1/workspaces/acme/stores", `{"name":"stores"}`, map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("create native = %d (%s)", rec.Code, rec.Body.String())
	}
	b := storeBody(t, rec)
	if b["store_id"] != "s9" || b["backend"] != "native" {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestCreateStore_InvalidJSON(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: true}
	rec := httptest.NewRecorder()
	storeServer(&fakeStoreStore{}, ws).handleCreateStore(rec, req(http.MethodPost, "/v1/workspaces/acme/stores", `{`, map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid json = %d, want 400", rec.Code)
	}
}

func TestCreateStore_MissingName(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: true}
	rec := httptest.NewRecorder()
	storeServer(&fakeStoreStore{}, ws).handleCreateStore(rec, req(http.MethodPost, "/v1/workspaces/acme/stores", `{"name":"  "}`, map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing name = %d, want 400", rec.Code)
	}
}

func TestCreateStore_UnknownBackend(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: true}
	rec := httptest.NewRecorder()
	storeServer(&fakeStoreStore{}, ws).handleCreateStore(rec, req(http.MethodPost, "/v1/workspaces/acme/stores", `{"name":"x","backend":"dropbox"}`, map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown backend = %d, want 400", rec.Code)
	}
}

func TestCreateStore_DuplicateNameConflict(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: true}
	st := &fakeStoreStore{createStoreErr: errors.New(`duplicate key value violates unique constraint "stores_workspace_name_key"`)}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleCreateStore(rec, req(http.MethodPost, "/v1/workspaces/acme/stores", `{"name":"stores"}`, map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name = %d, want 409", rec.Code)
	}
}

// --- list / delete stores ----------------------------------------------------

func TestListStores_OwnerHappy(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: true}
	st := &fakeStoreStore{listStores: []storeRow{{ID: "s1", Name: "A", Backend: "native"}}}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleListStores(rec, req(http.MethodGet, "/v1/workspaces/acme/stores", "", map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d", rec.Code)
	}
}

func TestListStores_NonOwnerSilentlyDenied(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: false}
	rec := httptest.NewRecorder()
	storeServer(&fakeStoreStore{}, ws).handleListStores(rec, req(http.MethodGet, "/v1/workspaces/acme/stores", "", map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner list = %d, want 404", rec.Code)
	}
}

func TestDeleteStore_OwnerHappy(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleDeleteStore(rec, req(http.MethodDelete, "/v1/stores/s1", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete store = %d", rec.Code)
	}
}

func TestDeleteStore_NonOwnerSilentlyDenied(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: false}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleDeleteStore(rec, req(http.MethodDelete, "/v1/stores/s1", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner delete = %d, want 404", rec.Code)
	}
}

func TestDeleteStore_MissingStoreSilentlyDenied(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{storeByIDErr: pgx.ErrNoRows}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleDeleteStore(rec, req(http.MethodDelete, "/v1/stores/sX", "", map[string]string{"id": "sX"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing store = %d, want 404", rec.Code)
	}
}

// --- file upload (multipart) -------------------------------------------------

func multipartFileReq(t *testing.T, target, field, filename, title, content string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if title != "" {
		_ = mw.WriteField("title", title)
	}
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", `form-data; name="`+field+`"; filename="`+filename+`"`)
	hdr.Set("Content-Type", "text/plain")
	pw, _ := mw.CreatePart(hdr)
	_, _ = pw.Write([]byte(content))
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, target, &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.SetPathValue("id", "s1")
	ctx := context.WithValue(r.Context(), ctxKeyPartnerID, vCaller)
	ctx = context.WithValue(ctx, ctxKeyCollectiveSlug, "c0")
	return r.WithContext(ctx)
}

func TestCreateItem_FileUploadNative(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: uuid.New().String(), Backend: "native"}, createItemID: "i7"}
	s := storeServer(st, ws)
	s.keyStore = newMemKeyStore()
	rec := httptest.NewRecorder()
	s.handleCreateItem(rec, multipartFileReq(t, "/v1/stores/s1/items", "file", "blueprint.txt", "Blueprint", "secret blueprint"))
	if rec.Code != http.StatusOK {
		t.Fatalf("file upload = %d (%s)", rec.Code, rec.Body.String())
	}
	if storeBody(t, rec)["item_id"] != "i7" {
		t.Fatalf("item_id not echoed: %s", rec.Body.String())
	}
}

func TestCreateItem_FileFieldMissing(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: uuid.New().String(), Backend: "native"}}
	s := storeServer(st, ws)
	s.keyStore = newMemKeyStore()
	rec := httptest.NewRecorder()
	// A multipart body with the wrong field name → "file field required".
	s.handleCreateItem(rec, multipartFileReq(t, "/v1/stores/s1/items", "nope", "x.txt", "", "data"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing file field = %d, want 400", rec.Code)
	}
}

func TestCreateItem_LinkMissingURL(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleCreateItem(rec, req(http.MethodPost, "/v1/stores/s1/items", `{"title":"x"}`, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("link without url = %d, want 400", rec.Code)
	}
}

func TestCreateItem_NonOwnerSilentlyDenied(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: false}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleCreateItem(rec, req(http.MethodPost, "/v1/stores/s1/items", `{"url":"https://e.x"}`, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner create item = %d, want 404", rec.Code)
	}
}

// --- get item / item content -------------------------------------------------

func TestGetItem_OwnerReads(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{
		itemByID:    storeItemRow{ID: "i1", StoreID: "s1", Kind: "link", Title: "Spec"},
		itemStoreID: "s1",
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
	}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleGetItem(rec, req(http.MethodGet, "/v1/items/i1", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("get item = %d", rec.Code)
	}
}

func TestGetItem_BoundCollaborationPartyReads(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: false}
	st := &fakeStoreStore{
		itemByID:    storeItemRow{ID: "i1", StoreID: "s1", Kind: "link"},
		itemStoreID: "s1",
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		ctxToItem:   []contextRef{{Kind: "collaboration", ID: "ask-1"}},
	}
	parties := map[string][]string{"collaboration/ask-1": {vCaller, "99999999-9999-9999-9999-999999999999"}}
	rec := httptest.NewRecorder()
	storeServerParties(st, ws, parties).handleGetItem(rec, req(http.MethodGet, "/v1/items/i1", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("item-grain party read = %d, want 200", rec.Code)
	}
}

func TestGetItem_MissingSilentlyDenied(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{itemByIDErr: pgx.ErrNoRows}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleGetItem(rec, req(http.MethodGet, "/v1/items/iX", "", map[string]string{"id": "iX"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing item = %d, want 404", rec.Code)
	}
}

func TestGetItemContent_LinkReturnsURL(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{
		itemByID:    storeItemRow{ID: "i1", StoreID: "s1", Kind: "link", URL: "https://example.com/spec"},
		itemStoreID: "s1",
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
	}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleGetItemContent(rec, req(http.MethodGet, "/v1/items/i1/content", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("link content = %d", rec.Code)
	}
	if storeBody(t, rec)["url"] != "https://example.com/spec" {
		t.Fatalf("url not returned: %s", rec.Body.String())
	}
}

func TestGetItemContent_NativeDecrypts(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{
		itemByID:      storeItemRow{ID: "i1", StoreID: "s1", Kind: "file", ContentType: "text/plain"},
		itemStoreID:   "s1",
		storeByID:     storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		nativeContent: []byte("secret blueprint"),
		nativeItem:    storeItemRow{ID: "i1", Kind: "file", ContentType: "text/plain"},
	}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleGetItemContent(rec, req(http.MethodGet, "/v1/items/i1/content", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("native content = %d", rec.Code)
	}
	if rec.Body.String() != "secret blueprint" {
		t.Fatalf("native body = %q", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain" {
		t.Fatalf("content-type = %q", ct)
	}
}

func TestGetItemContent_NonPartySilentlyDenied(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: false}
	st := &fakeStoreStore{
		itemByID:    storeItemRow{ID: "i1", StoreID: "s1", Kind: "file"},
		itemStoreID: "s1",
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
	}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleGetItemContent(rec, req(http.MethodGet, "/v1/items/i1/content", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-party content = %d, want 404", rec.Code)
	}
}

// --- delete item: ownership + no references ----------------------------------

func TestDeleteItem_NonOwnerSilentlyDenied(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: false}
	st := &fakeStoreStore{
		itemByID:    storeItemRow{ID: "i1", StoreID: "s1", Kind: "file"},
		itemStoreID: "s1",
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
	}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleDeleteItem(rec, req(http.MethodDelete, "/v1/items/i1", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner delete item = %d, want 404", rec.Code)
	}
}

func TestDeleteItem_NoReferencesReportsZero(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{
		itemByID:    storeItemRow{ID: "i1", StoreID: "s1", Kind: "file"},
		itemStoreID: "s1",
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
	}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleDeleteItem(rec, req(http.MethodDelete, "/v1/items/i1", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d", rec.Code)
	}
	if got := storeBody(t, rec)["removed_references"]; got != float64(0) {
		t.Fatalf("removed_references = %v, want 0", got)
	}
}

// --- bindings: item-grain + validation + collision ---------------------------

func TestCreateBinding_ItemGrainHappy(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{
		storeByID:       storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		itemByID:        storeItemRow{ID: "i1", StoreID: "s1"},
		itemStoreID:     "s1",
		createBindingID: "b1",
	}
	rec := httptest.NewRecorder()
	body := `{"grain":"item","item_id":"i1","context_kind":"collaboration","context_id":"ask-1"}`
	storeServer(st, ws).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("item-grain bind = %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestCreateBinding_ItemGrainRequiresItemID(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	rec := httptest.NewRecorder()
	body := `{"grain":"item","context_kind":"collaboration","context_id":"ask-1"}`
	storeServer(st, ws).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("item grain w/o item_id = %d, want 400", rec.Code)
	}
}

func TestCreateBinding_ItemMustBelongToStore(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		itemByID:    storeItemRow{ID: "i1", StoreID: "OTHER"},
		itemStoreID: "OTHER",
	}
	rec := httptest.NewRecorder()
	body := `{"grain":"item","item_id":"i1","context_kind":"collaboration","context_id":"ask-1"}`
	storeServer(st, ws).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("foreign item = %d, want 400", rec.Code)
	}
}

func TestCreateBinding_MissingContextID(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	rec := httptest.NewRecorder()
	body := `{"grain":"store","context_kind":"project","context_id":"  "}`
	storeServer(st, ws).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing context_id = %d, want 400", rec.Code)
	}
}

func TestCreateBinding_BadGrain(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	rec := httptest.NewRecorder()
	body := `{"grain":"chunk","context_kind":"project","context_id":"p1"}`
	storeServer(st, ws).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad grain = %d, want 400", rec.Code)
	}
}

func TestCreateBinding_DuplicateConflict(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{
		storeByID:        storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		createBindingErr: errors.New(`duplicate key value violates unique constraint "idx_store_bindings_unique"`),
	}
	rec := httptest.NewRecorder()
	body := `{"grain":"store","context_kind":"project","context_id":"p1"}`
	storeServer(st, ws).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate binding = %d, want 409", rec.Code)
	}
}

func TestCreateBinding_NonOwnerSilentlyDenied(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: false}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	rec := httptest.NewRecorder()
	body := `{"grain":"store","context_kind":"project","context_id":"p1"}`
	storeServer(st, ws).handleCreateBinding(rec, req(http.MethodPost, "/v1/stores/s1/bindings", body, map[string]string{"id": "s1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner bind = %d, want 404", rec.Code)
	}
}

func TestListBindings_OwnerHappy(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{
		storeByID:        storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		bindingsForStore: []storeBindingRow{{ID: "b1", Grain: "store"}, {ID: "b2", Grain: "item"}},
	}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleListBindings(rec, req(http.MethodGet, "/v1/stores/s1/bindings", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("list bindings = %d", rec.Code)
	}
}

func TestListBindings_NonOwnerSilentlyDenied(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: false}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleListBindings(rec, req(http.MethodGet, "/v1/stores/s1/bindings", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner list bindings = %d, want 404", rec.Code)
	}
}

// --- non-party where the only context is a collaboration that admits nobody ---

func TestListItems_CollaborationAdmitsNeither(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: false}
	st := &fakeStoreStore{
		storeByID:  storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		ctxToStore: []contextRef{{Kind: "collaboration", ID: "ask-1"}},
	}
	parties := map[string][]string{"collaboration/ask-1": {"someone", "another"}}
	rec := httptest.NewRecorder()
	storeServerParties(st, ws, parties).handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-party collaboration = %d, want 404", rec.Code)
	}
}

// --- 500 error paths: a failing store surfaces a clean 5xx, never a panic -----

func TestListStores_QueryErrorIs500(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: true}
	st := &fakeStoreStore{listStoresErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleListStores(rec, req(http.MethodGet, "/v1/workspaces/acme/stores", "", map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("list error = %d, want 500", rec.Code)
	}
}

func TestCreateStore_StoreErrorIs500(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: true}
	st := &fakeStoreStore{createStoreErr: errors.New("write failed")}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleCreateStore(rec, req(http.MethodPost, "/v1/workspaces/acme/stores", `{"name":"x"}`, map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("create error = %d, want 500", rec.Code)
	}
}

func TestDeleteStore_StoreErrorIs500(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}, deleteStoreErr: errors.New("boom")}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleDeleteStore(rec, req(http.MethodDelete, "/v1/stores/s1", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("delete error = %d, want 500", rec.Code)
	}
}

func TestResolveStore_LoadErrorIs500(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{storeByIDErr: errors.New("connection reset")}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleDeleteStore(rec, req(http.MethodDelete, "/v1/stores/s1", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("store load error = %d, want 500", rec.Code)
	}
}

func TestListItems_QueryErrorIs500(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"}, listItemsErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("list items error = %d, want 500", rec.Code)
	}
}

func TestGetItemContent_NativeFetchErrorIs500(t *testing.T) {
	ws := &fakeWorkspaceStore{isOwner: true}
	st := &fakeStoreStore{
		itemByID:    storeItemRow{ID: "i1", StoreID: "s1", Kind: "file"},
		itemStoreID: "s1",
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "native"},
		nativeErr:   errors.New("decrypt failed"),
	}
	rec := httptest.NewRecorder()
	storeServer(st, ws).handleGetItemContent(rec, req(http.MethodGet, "/v1/items/i1/content", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("native fetch error = %d, want 500", rec.Code)
	}
}

func TestListItems_GithubCredsErrorIs502(t *testing.T) {
	st := &fakeStoreStore{
		storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "github-repo", Repo: "octocat/hello"},
		ghErr:     errors.New("integration not found"),
	}
	s := storeServer(st, &fakeWorkspaceStore{isOwner: true})
	rec := httptest.NewRecorder()
	s.handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("github creds error = %d, want 502", rec.Code)
	}
}
