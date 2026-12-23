// The Store spine — workspace-owned, adapter-backed stores with context bindings
// (ADR-0079). Registry-side slice 1: schema, adapters, API, e2e. Web is slice 2.
//
// File layout:
//
//	store_adapter.go  StoreBackend seam + caps + size cap
//	store_native.go   native backend (bytes inline, ADR-0062 encryption)
//	store_github.go   github-repo backend (read/reference, ADR-0070 creds)
//	store_store.go    data-access seam (storeStore)
//	store_crypto.go   keyEncryptor (libs/skills adapter)
//	stores.go         HTTP handlers (this file)
//
// Routes:
//
//	GET    /v1/workspaces/{slug}/stores            list stores (owner)
//	POST   /v1/workspaces/{slug}/stores            create a store (owner)
//	GET    /v1/stores/{id}/items                   list items (owner | bound party)
//	POST   /v1/stores/{id}/items                   upload file / create link (owner)
//	GET    /v1/items/{id}                          item metadata (owner | bound party)
//	GET    /v1/items/{id}/content                  stream content through the adapter
//	DELETE /v1/items/{id}                          remove an item (owner)
//	POST   /v1/stores/{id}/bindings                bind store->context OR item->conversation (owner)
//	GET    /v1/stores/{id}/bindings                list a store's bindings (owner)
//	DELETE /v1/bindings/{id}                        remove a binding (owner)
//	DELETE /v1/stores/{id}                          delete a store (owner)
//
// Visibility: owner workspace full control; bound-context parties read bound
// stores' items + referenced items; everyone else is silently denied (404, never
// a 403 that confirms existence).
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
)

// storeItemsInternalLimit bounds the internal/background callers of
// s.stores.ListItems (context view, export, grounding/packaging aggregation
// counts) that need every item rather than a user-paginated page — the
// ADR-0139 "background consumer" case. Generous rather than exact: these
// call sites aren't user-facing pagination, just a one-shot full read.
const storeItemsInternalLimit = 10000

// --- helpers ----------------------------------------------------------------

// silentDeny writes a 404 — the silent-denial idiom. A caller who is neither the
// owner nor a bound party must not be able to tell a store/item exists.
func (s *server) silentDeny(w http.ResponseWriter) {
	respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "not found"})
}

// resolveStoreOrDeny loads a store by id within the collective, silent-denying on
// miss. Returns the store and true on success.
func (s *server) resolveStoreOrDeny(w http.ResponseWriter, r *http.Request, cid, storeID string) (storeRow, bool) {
	st, err := s.stores.StoreByID(r.Context(), cid, storeID)
	if errors.Is(err, pgx.ErrNoRows) {
		s.silentDeny(w)
		return storeRow{}, false
	}
	if err != nil {
		s.logger.Error("store load failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "load failed"})
		return storeRow{}, false
	}
	return st, true
}

// callerOwnsStore reports whether the caller is an owner of the store's workspace.
func (s *server) callerOwnsStore(r *http.Request, st storeRow, caller string) bool {
	owns, err := s.workspaces.IsWorkspaceOwner(r.Context(), st.WorkspaceID, caller)
	if err != nil {
		s.logger.Error("ownership check failed", "err", err)
		return false
	}
	return owns
}

// callerIsBoundParty reports whether the caller is a party to ANY context the
// store (store-grain) or item (item-grain) is bound to. This is the read grant
// for non-owners. itemID empty = store-grain check.
func (s *server) callerIsBoundParty(r *http.Request, cid, storeID, itemID, caller string) bool {
	var refs []contextRef
	var err error
	if itemID != "" {
		// item is readable if its own item-grain reference admits the caller, OR
		// its store is bound to a context the caller is a party to.
		refs, err = s.stores.ContextsBoundToItem(r.Context(), cid, itemID)
		if err == nil {
			if s.anyContextAdmits(r, cid, refs, caller) {
				return true
			}
			refs, err = s.stores.ContextsBoundToStore(r.Context(), cid, storeID)
		}
	} else {
		refs, err = s.stores.ContextsBoundToStore(r.Context(), cid, storeID)
	}
	if err != nil {
		s.logger.Error("bound-party check failed", "err", err)
		return false
	}
	return s.anyContextAdmits(r, cid, refs, caller)
}

// anyContextAdmits reports whether the caller is a party to any of the contexts.
func (s *server) anyContextAdmits(r *http.Request, cid string, refs []contextRef, caller string) bool {
	for _, c := range refs {
		if s.contextAdmits(r, cid, c.Kind, c.ID, caller) {
			return true
		}
	}
	return false
}

// contextAdmits reports whether caller is a party to the context, via the central
// party resolver (ADR-0084). The resolver knows each kind's table + PUBLIC id, so
// the Store guards no longer hand-roll per-kind party logic. An unknown/absent
// context admits no one (found=false → not a party). 'agent' is not a party kind
// (ADR-0084 §3) — the resolver returns "not a party" for it, and an agent binding's
// curation guard lives elsewhere (the bind handler's double-ownership check).
func (s *server) contextAdmits(r *http.Request, cid, kind, id, caller string) bool {
	ok, err := s.parties.IsParty(r.Context(), cid, kind, id, caller)
	if err != nil {
		s.logger.Error("party resolution failed", "err", err, "kind", kind)
		return false
	}
	return ok
}

// --- stores -----------------------------------------------------------------

type createStoreRequest struct {
	Name                 string `json:"name"`
	Backend              string `json:"backend,omitempty"` // default native
	Repo                 string `json:"repo,omitempty"`
	PartnerIntegrationID string `json:"partner_integration_id,omitempty"`
}

// POST /v1/workspaces/{slug}/stores — create a store (owner only).
func (s *server) handleCreateStore(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	wsID := s.resolveWorkspaceOrNotFound(w, r, cid, r.PathValue("slug"))
	if wsID == "" {
		return
	}
	if !s.callerOwnsStore(r, storeRow{WorkspaceID: wsID}, caller) {
		s.silentDeny(w)
		return
	}
	var req createStoreRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Backend == "" {
		req.Backend = "native"
	}
	if req.Name == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "name required"})
		return
	}
	if !validBackend(req.Backend) {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "unknown backend"})
		return
	}
	if req.Backend == "github-repo" && (strings.TrimSpace(req.Repo) == "" || strings.TrimSpace(req.PartnerIntegrationID) == "") {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error", "reason": "github-repo store needs repo and partner_integration_id",
		})
		return
	}
	if req.Backend == "s3" && strings.TrimSpace(req.PartnerIntegrationID) == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error", "reason": "s3 store needs partner_integration_id (the bucket credentials)",
		})
		return
	}
	id, err := s.stores.CreateStore(r.Context(), cid, wsID, caller, newStoreInput{
		Backend: req.Backend, Name: req.Name, Repo: req.Repo, PartnerIntegrationID: req.PartnerIntegrationID,
	})
	if err != nil {
		if strings.Contains(err.Error(), "stores_workspace_name_key") || strings.Contains(err.Error(), "duplicate") {
			respondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "a store with that name already exists in this workspace"})
			return
		}
		s.logger.Error("store create failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "store_id": id, "name": req.Name, "backend": req.Backend})
}

// GET /v1/workspaces/{slug}/stores — list stores (owner only).
func (s *server) handleListStores(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	wsID := s.resolveWorkspaceOrNotFound(w, r, cid, r.PathValue("slug"))
	if wsID == "" {
		return
	}
	if !s.callerOwnsStore(r, storeRow{WorkspaceID: wsID}, caller) {
		s.silentDeny(w)
		return
	}
	out, err := s.stores.ListStores(r.Context(), cid, wsID)
	if err != nil {
		s.logger.Error("list stores failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"stores": out})
}

type renameStoreRequest struct {
	Name string `json:"name"`
}

// PATCH /v1/stores/{id} — rename a store (owner only). The library page's edit.
func (s *server) handleRenameStore(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	st, ok := s.resolveStoreOrDeny(w, r, cid, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.callerOwnsStore(r, st, caller) {
		s.silentDeny(w)
		return
	}
	var req renameStoreRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "name required"})
		return
	}
	if err := s.stores.UpdateStoreName(r.Context(), cid, st.ID, req.Name); err != nil {
		if strings.Contains(err.Error(), "stores_workspace_name_key") || strings.Contains(err.Error(), "duplicate") {
			respondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "a store with that name already exists in this workspace"})
			return
		}
		s.logger.Error("store rename failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "rename failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "store_id": st.ID, "name": req.Name})
}

// DELETE /v1/stores/{id} — delete a store (owner only). Cascades items + bindings.
func (s *server) handleDeleteStore(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	st, ok := s.resolveStoreOrDeny(w, r, cid, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.callerOwnsStore(r, st, caller) {
		s.silentDeny(w)
		return
	}
	if err := s.stores.DeleteStore(r.Context(), cid, st.ID); err != nil {
		s.logger.Error("delete store failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- items ------------------------------------------------------------------

type createLinkRequest struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// POST /v1/stores/{id}/items — upload a file (multipart) or create a link (JSON).
// Owner only. github-repo stores are read/reference: writes are rejected.
func (s *server) handleCreateItem(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	st, ok := s.resolveStoreOrDeny(w, r, cid, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.callerOwnsStore(r, st, caller) {
		s.silentDeny(w)
		return
	}

	// A write to a read-only backend (github-repo at rung 1) is refused up front via
	// the capability flags — never discovered at the adapter. native is handled
	// inline (backendFor); s3 is an external writable backend constructed per-call.
	if !s.backendCanWrite(st.Backend) {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "denied",
			"reason": "this store's backend is read/reference only — items live in the backing system",
		})
		return
	}

	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		s.createFileItem(w, r, cid, st, caller)
		return
	}
	s.createLinkItem(w, r, cid, st, caller)
}

// backendCanWrite reports whether a store's backend accepts item writes (file
// upload / link create). native (inline) and s3 (external) do; github-repo does not.
func (s *server) backendCanWrite(slug string) bool {
	if backend, ok := backendFor(slug); ok {
		return backend.Caps().CanWrite
	}
	return externalWritable(slug)
}

func (s *server) createFileItem(w http.ResponseWriter, r *http.Request, cid string, st storeRow, caller string) {
	// Cap the request body at the per-item ceiling + slack for multipart framing.
	r.Body = http.MaxBytesReader(w, r.Body, maxItemBytes+(1<<20))
	if err := r.ParseMultipartForm(maxItemBytes + (1 << 20)); err != nil {
		respondJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"status": "error", "reason": "file too large or malformed (cap 25MB)"})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "file field required"})
		return
	}
	defer func() { _ = file.Close() }()
	content, err := io.ReadAll(io.LimitReader(file, maxItemBytes+1))
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "read failed"})
		return
	}
	if len(content) > maxItemBytes {
		respondJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"status": "error", "reason": "file exceeds 25MB per-item cap"})
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = header.Filename
	}
	ct := header.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/octet-stream"
	}

	in := newItemInput{
		Kind: "file", Title: title, BackendKey: header.Filename, ContentType: ct,
		SizeBytes: int64(len(content)), Content: content,
	}
	// s3 is an external backend: the bytes go THROUGH Collective INTO the partner's
	// bucket (Put), and the DB row records only the object key + size — no
	// content_encrypted (bytes live in the bucket, not here). native keeps the bytes
	// inline (Content carried to the encrypting store layer).
	if st.Backend == "s3" {
		backend, ref, err := s.s3BackendFor(r, cid, st)
		if err != nil {
			s.logger.Error("s3 creds resolve failed", "err", err)
			respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "backend unavailable"})
			return
		}
		if _, err := backend.Put(r.Context(), ref, header.Filename, bytes.NewReader(content), BackendItem{ContentType: ct}); err != nil {
			s.logger.Error("s3 put failed", "err", err)
			respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "upload to bucket failed"})
			return
		}
		in.Content = nil // bytes are in the bucket; the row holds metadata only
	}

	id, err := s.stores.CreateItem(r.Context(), cid, st.ID, st.WorkspaceID, caller, in, s.storeCrypto())
	if err != nil {
		s.logger.Error("file item create failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "item_id": id, "kind": "file", "title": title, "size_bytes": len(content)})
}

func (s *server) createLinkItem(w http.ResponseWriter, r *http.Request, cid string, st storeRow, caller string) {
	var req createLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "url required"})
		return
	}
	if req.Title == "" {
		req.Title = req.URL
	}
	id, err := s.stores.CreateItem(r.Context(), cid, st.ID, st.WorkspaceID, caller, newItemInput{
		Kind: "link", Title: req.Title, URL: req.URL,
	}, s.storeCrypto())
	if err != nil {
		s.logger.Error("link item create failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "item_id": id, "kind": "link", "title": req.Title})
}

// GET /v1/stores/{id}/items — list items (owner OR a party of a context the store
// is bound to). github-repo stores list through the backend (live repo contents).
func (s *server) handleListItems(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	st, ok := s.resolveStoreOrDeny(w, r, cid, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.callerOwnsStore(r, st, caller) && !s.callerIsBoundParty(r, cid, st.ID, "", caller) {
		s.silentDeny(w)
		return
	}
	// Backend rides a header, not the body (ADR-0139 wants a bare array) — no
	// consumer (web, CLI, concierge) reads it from this response's body; the
	// web store-detail page already gets a store's backend from GET
	// /v1/stores/{id} instead.
	w.Header().Set("X-Store-Backend", st.Backend)
	if st.Backend == "github-repo" {
		// Live external listing (the GitHub tree API), not a local paginated
		// table — no ADR-0139 Link-header pagination here. A repo tree is
		// already bounded by what GitHub itself returns for one ref.
		items, err := s.listGithubItems(r, cid, st)
		if err != nil {
			s.logger.Error("github list failed", "err", err)
			respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "backend list failed"})
			return
		}
		respondJSON(w, http.StatusOK, items)
		return
	}
	if st.Backend == "s3" {
		// Same as github-repo above: a live bucket listing, not a local table.
		items, err := s.listS3Items(r, cid, st)
		if err != nil {
			s.logger.Error("s3 list failed", "err", err)
			respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "backend list failed"})
			return
		}
		respondJSON(w, http.StatusOK, items)
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.stores.ListItems(r.Context(), cid, st.ID, limit+1, offset)
	if err != nil {
		s.logger.Error("list items failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	respondJSON(w, http.StatusOK, out)
}

// GET /v1/items/{id} — item metadata (owner OR bound party).
func (s *server) handleGetItem(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	item, storeID, ok := s.resolveItemOrDeny(w, r, cid, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.itemReadable(w, r, cid, storeID, item.ID, caller) {
		return
	}
	respondJSON(w, http.StatusOK, item)
}

// GET /v1/items/{id}/content — stream item content through the adapter.
// file kind: native decrypts the bytes; github-repo streams from the repo.
// link kind: returns the url (no bytes to stream).
func (s *server) handleGetItemContent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	item, storeID, ok := s.resolveItemOrDeny(w, r, cid, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.itemReadable(w, r, cid, storeID, item.ID, caller) {
		return
	}
	if item.Kind == "link" {
		respondJSON(w, http.StatusOK, map[string]string{"kind": "link", "url": item.URL})
		return
	}
	st, ok := s.resolveStoreOrDeny(w, r, cid, storeID)
	if !ok {
		return
	}
	if st.Backend == "github-repo" {
		s.streamGithubContent(w, r, cid, st, item)
		return
	}
	if st.Backend == "s3" {
		s.streamS3Content(w, r, cid, st, item)
		return
	}
	plain, meta, err := s.stores.NativeContent(r.Context(), cid, item.ID, st.WorkspaceID, s.storeCrypto())
	if err != nil {
		s.logger.Error("native content fetch failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "content fetch failed"})
		return
	}
	ct := meta.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(plain)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(plain)
}

// DELETE /v1/items/{id} — remove an item (owner only). Delete is a remove, but it
// must not silently strand a bound context: if the item is referenced into any
// conversation (item-grain binding), the bindings cascade with it (FK ON DELETE
// CASCADE) and we report how many references were removed, so the action is never
// silent. (A future rung may add a tombstone; rung 1 removes + reports.)
func (s *server) handleDeleteItem(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	item, storeID, ok := s.resolveItemOrDeny(w, r, cid, r.PathValue("id"))
	if !ok {
		return
	}
	st, ok := s.resolveStoreOrDeny(w, r, cid, storeID)
	if !ok {
		return
	}
	if !s.callerOwnsStore(r, st, caller) {
		s.silentDeny(w)
		return
	}
	// Surface the strand-impact rather than deleting silently.
	refs, err := s.stores.ContextsBoundToItem(r.Context(), cid, item.ID)
	if err != nil {
		s.logger.Error("delete impact check failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	// For an s3 file item the bytes live in the partner's bucket — remove the object
	// there before dropping the Collective row, so a delete is honoured end to end.
	if st.Backend == "s3" && item.Kind == "file" {
		if err := s.deleteS3Object(r, cid, st, item); err != nil {
			s.logger.Error("s3 object delete failed", "err", err)
			respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "backend delete failed"})
			return
		}
	}
	if err := s.stores.DeleteItem(r.Context(), cid, item.ID); err != nil {
		s.logger.Error("delete item failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "removed_references": len(refs)})
}

// resolveItemOrDeny loads an item, silent-denying on miss.
func (s *server) resolveItemOrDeny(w http.ResponseWriter, r *http.Request, cid, itemID string) (storeItemRow, string, bool) {
	item, storeID, err := s.stores.ItemByID(r.Context(), cid, itemID)
	if errors.Is(err, pgx.ErrNoRows) {
		s.silentDeny(w)
		return storeItemRow{}, "", false
	}
	if err != nil {
		s.logger.Error("item load failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "load failed"})
		return storeItemRow{}, "", false
	}
	return item, storeID, true
}

// itemReadable enforces owner-or-bound-party read, silent-denying otherwise.
func (s *server) itemReadable(w http.ResponseWriter, r *http.Request, cid, storeID, itemID, caller string) bool {
	st, ok := s.resolveStoreOrDeny(w, r, cid, storeID)
	if !ok {
		return false
	}
	if s.callerOwnsStore(r, st, caller) || s.callerIsBoundParty(r, cid, storeID, itemID, caller) {
		return true
	}
	s.silentDeny(w)
	return false
}

// --- bindings ---------------------------------------------------------------

type createBindingRequest struct {
	Grain       string `json:"grain"`        // store | item
	ItemID      string `json:"item_id"`      // required for grain=item
	ContextKind string `json:"context_kind"` // collaboration | project
	ContextID   string `json:"context_id"`
}

// POST /v1/stores/{id}/bindings — bind a store to a context (grain=store) or
// reference one item into a conversation (grain=item). Owner only.
func (s *server) handleCreateBinding(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	st, ok := s.resolveStoreOrDeny(w, r, cid, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.callerOwnsStore(r, st, caller) {
		s.silentDeny(w)
		return
	}
	var req createBindingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.Grain = strings.TrimSpace(req.Grain)
	req.ContextKind = strings.TrimSpace(req.ContextKind)
	req.ContextID = strings.TrimSpace(req.ContextID)
	if req.Grain != "store" && req.Grain != "item" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "grain must be store or item"})
		return
	}
	if !validBindContextKind(req.ContextKind) {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "context_kind must be collaboration, project, review, consultancy, agent or skill"})
		return
	}
	if req.ContextID == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "context_id required"})
		return
	}
	// An agent binding (ADR-0082) is curation, not sharing: the store grounds the
	// agent and travels in the agent's YNH bundle. Only the store grain is meaningful
	// (a whole store grounds the agent — there is no item->agent rung), and the guard
	// is DOUBLE ownership: the caller already owns the store (checked above); they
	// must ALSO own the agent (agents.owner_partner). A non-owner — even a workspace
	// admin — is silently denied so an agent's grounding set is not enumerable.
	if req.ContextKind == "agent" {
		if req.Grain != "store" {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "an agent binding must be store-grain (a store grounds the agent)"})
			return
		}
		owner, _, err := s.acl.AgentMeta(r.Context(), cid, req.ContextID)
		if errors.Is(err, pgx.ErrNoRows) {
			s.silentDeny(w)
			return
		}
		if err != nil {
			s.logger.Error("agent meta load failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "agent lookup failed"})
			return
		}
		if owner != caller {
			s.silentDeny(w)
			return
		}
	}
	// A skill binding (ADR-0085) is the PACKAGING grain: the store's items ship in
	// every YNH bundle that carries the skill, under skills/<name>/references/. Only
	// the store grain is meaningful (a whole store packages with the skill — there is
	// no item->skill rung). Ownership flows through the store's WORKSPACE: the caller
	// already owns the store (checked above), so they own its workspace; the skill must
	// live in that SAME workspace. An absent skill or a cross-workspace one is silently
	// denied so a workspace's skills are not enumerable through the binding endpoint.
	if req.ContextKind == "skill" {
		if req.Grain != "store" {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "a skill binding must be store-grain (a store packages with the skill)"})
			return
		}
		skillWS, err := s.plugins.GetPluginWorkspaceIDForSkill(r.Context(), req.ContextID)
		if errors.Is(err, pgx.ErrNoRows) {
			s.silentDeny(w)
			return
		}
		if err != nil {
			s.logger.Error("skill workspace load failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "skill lookup failed"})
			return
		}
		if skillWS != st.WorkspaceID {
			s.silentDeny(w)
			return
		}
	}
	if req.Grain == "item" {
		if strings.TrimSpace(req.ItemID) == "" {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "item_id required for an item reference"})
			return
		}
		// The item must belong to this store.
		_, itemStore, ok := s.resolveItemOrDeny(w, r, cid, req.ItemID)
		if !ok {
			return
		}
		if itemStore != st.ID {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "item does not belong to this store"})
			return
		}
	}
	id, err := s.stores.CreateBinding(r.Context(), cid, st.ID, req.ItemID, req.Grain, req.ContextKind, req.ContextID, caller)
	if err != nil {
		if strings.Contains(err.Error(), "idx_store_bindings") || strings.Contains(err.Error(), "duplicate") {
			respondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "already bound to that context"})
			return
		}
		s.logger.Error("binding create failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "bind failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "binding_id": id})
}

// GET /v1/stores/{id}/bindings — list a store's bindings (owner only).
func (s *server) handleListBindings(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	st, ok := s.resolveStoreOrDeny(w, r, cid, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.callerOwnsStore(r, st, caller) {
		s.silentDeny(w)
		return
	}
	out, err := s.stores.ListBindingsForStore(r.Context(), cid, st.ID)
	if err != nil {
		s.logger.Error("list bindings failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"bindings": out})
}

// DELETE /v1/bindings/{id} — remove a binding (owner of the binding's store only).
func (s *server) handleDeleteBinding(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	bindingID := r.PathValue("id")
	// Authorise via the binding's store ownership; silent-deny if the binding or
	// store is not the caller's. We resolve the store through the binding row.
	storeID, err := s.bindingStoreID(r, cid, bindingID)
	if err != nil || storeID == "" {
		s.silentDeny(w)
		return
	}
	st, ok := s.resolveStoreOrDeny(w, r, cid, storeID)
	if !ok {
		return
	}
	if !s.callerOwnsStore(r, st, caller) {
		s.silentDeny(w)
		return
	}
	if err := s.stores.DeleteBinding(r.Context(), cid, bindingID); err != nil {
		s.logger.Error("delete binding failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// agentGroundingStore is one store bound to an agent (ADR-0082, narrowed by ADR-0085
// to the RUNTIME grain), with the binding id so the owner can unbind it by store NAME.
type agentGroundingStore struct {
	BindingID string `json:"binding_id"`
	StoreID   string `json:"store_id"`
	Name      string `json:"name"`
	Backend   string `json:"backend"`
	ItemCount int    `json:"item_count"`
}

// GET /v1/agents/{id}/stores — the stores bound to an agent. OWNER ONLY: this is the
// RUNTIME grain (ADR-0085) — material available to the agent live at runtime, not in the
// bundle download (consumption lands with scripts-execution work). The set stays owner-
// private (the read mirrors the bind guard — caller owns the agent); a non-owner is
// silently denied so the set is not enumerable.
func (s *server) handleAgentStores(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")
	owner, _, err := s.acl.AgentMeta(r.Context(), cid, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		s.silentDeny(w)
		return
	}
	if err != nil {
		s.logger.Error("agent meta load failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "agent lookup failed"})
		return
	}
	if owner != caller {
		s.silentDeny(w)
		return
	}
	bindings, err := s.stores.BindingsForContext(r.Context(), cid, "agent", agentID)
	if err != nil {
		s.logger.Error("agent bindings load failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	out := []agentGroundingStore{}
	for _, b := range bindings {
		if b.Grain != "store" {
			continue
		}
		g := agentGroundingStore{BindingID: b.ID, StoreID: b.StoreID}
		if st, err := s.stores.StoreByID(r.Context(), cid, b.StoreID); err == nil {
			g.Name = st.Name
			g.Backend = st.Backend
		}
		if items, err := s.stores.ListItems(r.Context(), cid, b.StoreID, storeItemsInternalLimit, 0); err == nil {
			g.ItemCount = len(items)
		}
		out = append(out, g)
	}
	respondJSON(w, http.StatusOK, map[string]any{"stores": out})
}

// skillPackagingStore is one store bound to a skill (ADR-0085), with the binding id
// so the owner can unbind it by store NAME in the web/CLI.
type skillPackagingStore struct {
	BindingID string `json:"binding_id"`
	StoreID   string `json:"store_id"`
	Name      string `json:"name"`
	Backend   string `json:"backend"`
	ItemCount int    `json:"item_count"`
}

// GET /v1/skills/{id}/stores — the stores packaged with a skill (ADR-0085). OWNER ONLY:
// a skill's store set is curation, mirroring the agent-grain read. Ownership flows through
// the skill's workspace; a non-owner is silently denied so the set is not enumerable.
func (s *server) handleSkillStores(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	skillID := r.PathValue("id")
	skillWS, err := s.plugins.GetPluginWorkspaceIDForSkill(r.Context(), skillID)
	if errors.Is(err, pgx.ErrNoRows) {
		s.silentDeny(w)
		return
	}
	if err != nil {
		s.logger.Error("skill workspace load failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "skill lookup failed"})
		return
	}
	if !s.callerOwnsStore(r, storeRow{WorkspaceID: skillWS}, caller) {
		s.silentDeny(w)
		return
	}
	bindings, err := s.stores.BindingsForContext(r.Context(), cid, "skill", skillID)
	if err != nil {
		s.logger.Error("skill bindings load failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	out := []skillPackagingStore{}
	for _, b := range bindings {
		if b.Grain != "store" {
			continue
		}
		g := skillPackagingStore{BindingID: b.ID, StoreID: b.StoreID}
		if st, err := s.stores.StoreByID(r.Context(), cid, b.StoreID); err == nil {
			g.Name = st.Name
			g.Backend = st.Backend
		}
		if items, err := s.stores.ListItems(r.Context(), cid, b.StoreID, storeItemsInternalLimit, 0); err == nil {
			g.ItemCount = len(items)
		}
		out = append(out, g)
	}
	respondJSON(w, http.StatusOK, map[string]any{"stores": out})
}

// bindingStoreID returns the store id a binding belongs to (empty if absent).
func (s *server) bindingStoreID(r *http.Request, cid, bindingID string) (string, error) {
	var storeID string
	err := s.db.QueryRow(r.Context(),
		`SELECT store_id::text FROM store_bindings WHERE collective_id=$1 AND id=$2`, cid, bindingID).Scan(&storeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return storeID, err
}

// --- github-repo content helpers --------------------------------------------

// githubBackendFor resolves a github-repo store's creds and returns a ready backend.
func (s *server) githubBackendFor(r *http.Request, cid string, st storeRow) (githubRepoBackend, StoreRef, error) {
	token, repo, err := s.stores.GithubRepoCreds(r.Context(), cid, st.ID, st.WorkspaceID, s.storeCrypto())
	if err != nil {
		return githubRepoBackend{}, StoreRef{}, err
	}
	client := newGithubHTTPContents(s.githubAPIBase, token, nil)
	return githubRepoBackend{client: client}, StoreRef{StoreID: st.ID, WorkspaceID: st.WorkspaceID, Repo: repo}, nil
}

func (s *server) listGithubItems(r *http.Request, cid string, st storeRow) ([]storeItemRow, error) {
	backend, ref, err := s.githubBackendFor(r, cid, st)
	if err != nil {
		return nil, err
	}
	items, err := backend.List(r.Context(), ref)
	if err != nil {
		return nil, err
	}
	out := make([]storeItemRow, 0, len(items))
	for _, it := range items {
		out = append(out, storeItemRow{
			StoreID: st.ID, Kind: "file", Title: it.Title, BackendKey: it.Key, SizeBytes: it.SizeBytes,
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		})
	}
	return out, nil
}

func (s *server) streamGithubContent(w http.ResponseWriter, r *http.Request, cid string, st storeRow, item storeItemRow) {
	backend, ref, err := s.githubBackendFor(r, cid, st)
	if err != nil {
		s.logger.Error("github creds resolve failed", "err", err)
		respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "backend unavailable"})
		return
	}
	rc, _, err := backend.Get(r.Context(), ref, item.BackendKey)
	if err != nil {
		s.logger.Error("github content fetch failed", "err", err)
		respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "content fetch failed"})
		return
	}
	defer func() { _ = rc.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

// --- s3 content helpers ------------------------------------------------------

// s3BackendFor resolves an s3 store's creds and returns a ready backend. Bytes for
// an s3 store live in the partner's bucket; the backend brokers list/get/put/delete.
func (s *server) s3BackendFor(r *http.Request, cid string, st storeRow) (s3Backend, StoreRef, error) {
	creds, err := s.stores.S3Creds(r.Context(), cid, st.ID, st.WorkspaceID, s.storeCrypto())
	if err != nil {
		return s3Backend{}, StoreRef{}, err
	}
	return newS3Backend(creds, nil), StoreRef{StoreID: st.ID, WorkspaceID: st.WorkspaceID}, nil
}

func (s *server) listS3Items(r *http.Request, cid string, st storeRow) ([]storeItemRow, error) {
	backend, ref, err := s.s3BackendFor(r, cid, st)
	if err != nil {
		return nil, err
	}
	items, err := backend.List(r.Context(), ref)
	if err != nil {
		return nil, err
	}
	out := make([]storeItemRow, 0, len(items))
	for _, it := range items {
		out = append(out, storeItemRow{
			StoreID: st.ID, Kind: "file", Title: it.Title, BackendKey: it.Key, SizeBytes: it.SizeBytes,
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		})
	}
	return out, nil
}

func (s *server) streamS3Content(w http.ResponseWriter, r *http.Request, cid string, st storeRow, item storeItemRow) {
	backend, ref, err := s.s3BackendFor(r, cid, st)
	if err != nil {
		s.logger.Error("s3 creds resolve failed", "err", err)
		respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "backend unavailable"})
		return
	}
	rc, meta, err := backend.Get(r.Context(), ref, item.BackendKey)
	if err != nil {
		s.logger.Error("s3 content fetch failed", "err", err)
		respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "content fetch failed"})
		return
	}
	defer func() { _ = rc.Close() }()
	ct := item.ContentType
	if ct == "" {
		ct = meta.ContentType
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

// deleteS3Object removes an s3 item's object from the bucket (CanWrite). Failure is
// surfaced to the caller — an s3 item delete must not silently leave the object.
func (s *server) deleteS3Object(r *http.Request, cid string, st storeRow, item storeItemRow) error {
	backend, ref, err := s.s3BackendFor(r, cid, st)
	if err != nil {
		return err
	}
	return backend.Delete(r.Context(), ref, item.BackendKey)
}

// storeCrypto returns the keyEncryptor bound to the server's key store.
func (s *server) storeCrypto() keyEncryptor { return skillsEncryptor{ks: s.keyStore} }
