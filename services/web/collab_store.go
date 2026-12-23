// The Store section on a collaboration (ADR-0079 slice 2). Party-visible: a
// context's bound stores (with their readable items) and referenced items. For a
// context the viewer OWNS, the bind/reference controls — pick one of my stores
// (store-grain) or a single item (item-grain) by NAME.
//
// Binding keys off the PUBLIC context id: for a collaboration that is the
// interaction's outbox_id (the slice-1 CI lesson — never the internal pk). Only
// the kinds the registry binds in slice 1 expose write controls: an ask
// (collaboration / outbox_id) and a project (project / project_id). Other rungs
// render the read-only Store section when they carry payload, no controls.
//
// Reads are silent on denial: a non-party's context read 404s at the registry,
// which we treat as "no Store section" — no existence leak, matching the spine.
package main

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"strings"
)

// StorePayload is the party-visible Store section on a collaboration.
type StorePayload struct {
	Stores []StoreSectionStore // bound stores, each with its readable items
	Items  []StoreSectionItem  // single items referenced into this context
}

// StoreSectionStore is one bound store + the items the viewer may read in it.
type StoreSectionStore struct {
	Name    string
	Backend string
	Items   []StoreSectionItem
}

// StoreSectionItem is one item link in the section (download/open via the web's
// content proxy). StoreID + ItemID build the readable download URL.
type StoreSectionItem struct {
	Title   string
	Kind    string // file | link
	URL     string // link items: the destination; "" for files
	StoreID string
	ItemID  string
}

// StoreBindControls backs the owner-only bind/reference forms. ContextKind +
// ContextID are what the binding is written against (collaboration/outbox_id or
// project/project_id). MyStores and the per-store items are name-pickers.
type StoreBindControls struct {
	ContextKind string
	ContextID   string
	MyStores    []StoreBindStore
}

// StoreBindStore is one of my stores in the picker, with its items (for the
// item-grain reference picker).
type StoreBindStore struct {
	StoreID string
	Name    string
	Items   []NameOption // item name → item_id
}

// HasStore reports whether the Store section has anything to render. Exported for
// the template.
func (p *StorePayload) HasStore() bool {
	return p != nil && (len(p.Stores) > 0 || len(p.Items) > 0)
}

// contextStorePayload fetches a context's party-visible store payload via the
// registry's context-scoped read. Best-effort: a denied/failed read (a non-party,
// or an unbindable kind) yields nil, so the section simply doesn't render.
func (s *server) contextStorePayload(ctx context.Context, sess *session, kind, id string) *StorePayload {
	if kind == "" || id == "" {
		return nil
	}
	resp, err := s.registryGetJSON(ctx, sess,
		"/v1/contexts/"+url.PathEscape(kind)+"/"+url.PathEscape(id)+"/stores")
	if err != nil {
		return nil
	}
	out := &StorePayload{}
	for _, st := range listFromMap(resp, "stores") {
		sec := StoreSectionStore{Name: str(st["name"]), Backend: str(st["backend"])}
		for _, it := range listFromMap(st, "items") {
			sec.Items = append(sec.Items, storeSectionItem(it))
		}
		out.Stores = append(out.Stores, sec)
	}
	for _, it := range listFromMap(resp, "items") {
		out.Items = append(out.Items, storeSectionItem(it))
	}
	return out
}

func storeSectionItem(it map[string]any) StoreSectionItem {
	return StoreSectionItem{
		Title:   firstNonEmpty(str(it["title"]), "item"),
		Kind:    firstNonEmpty(str(it["kind"]), "file"),
		URL:     str(it["url"]),
		StoreID: str(it["store_id"]),
		ItemID:  str(it["item_id"]),
	}
}

// myStoreBindControls builds the owner-only bind picker for a context the viewer
// owns: every one of my stores (by name) and their items (by name), to bind
// store-grain or reference item-grain. Best-effort: a failed read yields nil
// controls (the read-only section still renders).
func (s *server) myStoreBindControls(ctx context.Context, sess *session, contextKind, contextID string) *StoreBindControls {
	if sess == nil || contextKind == "" || contextID == "" {
		return nil
	}
	resp, err := s.registryGetJSON(ctx, sess, "/v1/workspaces/"+url.PathEscape(sess.Username)+"/stores")
	if err != nil {
		return nil
	}
	ctrls := &StoreBindControls{ContextKind: contextKind, ContextID: contextID}
	for _, st := range listFromMap(resp, "stores") {
		storeID := str(st["store_id"])
		bs := StoreBindStore{StoreID: storeID, Name: str(st["name"])}
		// Items for the item-grain picker (native stores list cheaply; a github
		// store's live list is skipped here to keep the detail render snappy).
		if str(st["backend"]) != "github-repo" {
			if ir, err := s.registryGetJSON(ctx, sess, "/v1/stores/"+url.PathEscape(storeID)+"/items"); err == nil {
				for _, it := range listFromMap(ir, "items") {
					bs.Items = append(bs.Items, NameOption{Label: str(it["title"]), Value: str(it["item_id"])})
				}
			}
		}
		ctrls.MyStores = append(ctrls.MyStores, bs)
	}
	if len(ctrls.MyStores) == 0 {
		return nil
	}
	return ctrls
}

// markStoreMedium adds the "store" medium to every stream row whose context is
// touched by one of the viewer's store bindings (ADR-0079 — the third chip). It
// reads /v1/me/store-contexts ONCE and matches in memory, so the chip costs no
// per-row fetch — exactly how talk/tasks set their Media inline. Best-effort: a
// failed read leaves the chip simply matching nothing.
//
// Scope (stated honestly): this covers the viewer's OWN stores' bindings — my
// stores bound to my asks/projects, the dominant home-stream case. A store
// someone ELSE bound to a context I'm a party to lights its Store section on the
// detail page (the per-context read), but is not chip-filtered here; a viewer-
// wide party-side index is a future read if the chip needs it.
func (s *server) markStoreMedium(ctx context.Context, sess *session, rows []Collab) {
	resp, err := s.registryGetJSON(ctx, sess, "/v1/me/store-contexts")
	if err != nil {
		return
	}
	touched := map[string]bool{}
	for _, c := range listFromMap(resp, "contexts") {
		if id := str(c["context_id"]); id != "" {
			touched[id] = true
		}
	}
	if len(touched) == 0 {
		return
	}
	for i := range rows {
		if rows[i].HasMedium("store") {
			continue
		}
		for _, id := range rows[i].storeCtxIDs {
			if touched[id] {
				rows[i].Media = append(rows[i].Media, "store")
				break
			}
		}
	}
}

// storeItemsJSON serialises the bind-picker stores' items as a parallel array
// (one inner [{value,label}] per store, in store order) so the reference-an-item
// dropdown can repopulate when the store select changes. Returns "[]" on nil.
func storeItemsJSON(stores []StoreBindStore) template.JS {
	type opt struct {
		Value string `json:"value"`
		Label string `json:"label"`
	}
	out := make([][]opt, 0, len(stores))
	for _, st := range stores {
		row := make([]opt, 0, len(st.Items))
		for _, it := range st.Items {
			row = append(row, opt{Value: it.Value, Label: it.Label})
		}
		out = append(out, row)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return template.JS("[]")
	}
	return template.JS(b)
}

// --- bind / unbind write handlers -------------------------------------------
//
// The bind forms on a collaboration post here. The registry binding API keys on
// the STORE id (path) + a grain + context — POST /v1/stores/{store_id}/bindings.
// We carry context_kind + context_id from the hidden form fields (the readable
// kind/id the detail page was opened with, resolved to the registry's context
// vocabulary): an ask → collaboration / outbox_id; a project → project / id.

// handleCollabStoreBind — POST /collab/{kind}/{id}/store/bind. Binds a store
// (grain=store) or references one item (grain=item) into this context.
func (s *server) handleCollabStoreBind(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	back := collabBackURL(r.PathValue("kind"), r.PathValue("id"))
	storeID := strings.TrimSpace(r.FormValue("store_id"))
	if storeID == "" {
		http.Redirect(w, r, back+"?err="+url.QueryEscape("pick a store to bind"), http.StatusSeeOther)
		return
	}
	req := map[string]string{
		"grain":        firstNonEmpty(strings.TrimSpace(r.FormValue("grain")), "store"),
		"context_kind": strings.TrimSpace(r.FormValue("context_kind")),
		"context_id":   strings.TrimSpace(r.FormValue("context_id")),
	}
	if req["grain"] == "item" {
		req["item_id"] = strings.TrimSpace(r.FormValue("item_id"))
	}
	body, _ := json.Marshal(req)
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/stores/"+url.PathEscape(storeID)+"/bindings", body)
	if err != nil || status >= 400 {
		http.Redirect(w, r, back+"?err="+url.QueryEscape(registryError(respBody, status, err, "bind failed")), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
