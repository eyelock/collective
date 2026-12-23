// Context-scoped store read (ADR-0079 slice 2 — the web surfaces).
//
// The slice-1 API exposes a store's bindings only to its OWNER. The web's Store
// section on a collaboration/conversation, and the third stream chip, need the
// mirror read: given a context, what store payload may THIS viewer (a party) see?
//
//	GET /v1/contexts/{kind}/{id}/stores   bound stores (+ readable items) +
//	                                       referenced items — owner OR bound party
//
// Party resolution is the same guard the rest of the spine uses (contextAdmits,
// ADR-0074): a non-party is silently denied (404, never a 403 that confirms the
// context carries anything). {id} is the PUBLIC context id — for a collaboration
// that is the interaction's outbox_id (the same key bindings are written with).
package main

import (
	"net/http"
)

// contextStorePayload is the party-visible view of a context's store payload.
type contextStorePayload struct {
	Stores []contextBoundStore `json:"stores"` // store-grain bindings, each with its items
	Items  []storeItemRow      `json:"items"`  // item-grain references into this context
}

// contextBoundStore is one store bound to the context, plus the items the viewer
// may read through it.
type contextBoundStore struct {
	StoreID string         `json:"store_id"`
	Name    string         `json:"name"`
	Backend string         `json:"backend"`
	Items   []storeItemRow `json:"items"`
}

// GET /v1/contexts/{kind}/{id}/stores — a context's store payload, party-guarded.
func (s *server) handleContextStores(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	kind := r.PathValue("kind")
	id := r.PathValue("id")
	// The party kinds (ADR-0084). 'agent' is excluded: an agent's grounding set is
	// owner-private curation, not a party-readable context (ADR-0082 §3).
	if !isPartyKind(kind) {
		s.silentDeny(w)
		return
	}

	// Authorise on context membership via the central party resolver — the same
	// guard the per-store read uses. A non-party is silently denied (no existence
	// leak).
	if !s.contextAdmits(r, cid, kind, id, caller) {
		s.silentDeny(w)
		return
	}

	bindings, err := s.stores.BindingsForContext(r.Context(), cid, kind, id)
	if err != nil {
		s.logger.Error("context bindings load failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}

	payload := contextStorePayload{Stores: []contextBoundStore{}, Items: []storeItemRow{}}
	seenStore := map[string]bool{}
	for _, b := range bindings {
		switch b.Grain {
		case "store":
			if seenStore[b.StoreID] {
				continue
			}
			seenStore[b.StoreID] = true
			payload.Stores = append(payload.Stores, s.contextStoreWithItems(r, cid, b.StoreID))
		case "item":
			if it, _, err := s.stores.ItemByID(r.Context(), cid, b.ItemID); err == nil {
				payload.Items = append(payload.Items, it)
			}
		}
	}
	respondJSON(w, http.StatusOK, payload)
}

// GET /v1/me/store-contexts — the distinct (kind, context_id) contexts touched by
// the caller's OWN stores' bindings. The home stream's "store" medium chip reads
// this ONCE and marks matching rows, so the chip needs no per-row fanout (the
// approach mirrors talk/tasks, which set Media inline from the source read).
func (s *server) handleMyStoreContexts(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	refs, err := s.stores.ContextsForOwner(r.Context(), cid, caller)
	if err != nil {
		s.logger.Error("store contexts load failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	out := make([]map[string]string, 0, len(refs))
	for _, c := range refs {
		out = append(out, map[string]string{"context_kind": c.Kind, "context_id": c.ID})
	}
	respondJSON(w, http.StatusOK, map[string]any{"contexts": out})
}

// contextStoreWithItems loads a bound store's name/backend + its items. A
// github-repo store lists live through the backend; a load failure degrades to
// the store header with no items rather than failing the whole payload.
func (s *server) contextStoreWithItems(r *http.Request, cid, storeID string) contextBoundStore {
	out := contextBoundStore{StoreID: storeID, Items: []storeItemRow{}}
	st, err := s.stores.StoreByID(r.Context(), cid, storeID)
	if err != nil {
		return out
	}
	out.Name = st.Name
	out.Backend = st.Backend
	if st.Backend == "github-repo" {
		if items, err := s.listGithubItems(r, cid, st); err == nil {
			out.Items = items
		}
		return out
	}
	if items, err := s.stores.ListItems(r.Context(), cid, storeID, storeItemsInternalLimit, 0); err == nil {
		out.Items = items
	}
	return out
}
