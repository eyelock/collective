// Store spine — the library surfaces (ADR-0079 slice 2). "Stores" in the YOUR
// EXPERTISE nav: my workspace's stores (stores), their items, and the bind/
// reference controls live on collaboration pages (collab_store.go).
//
// Routes (registered under both /workspaces/{slug}/... and the /workspace/...
// session alias, like plugins/skills):
//
//	GET    /workspaces/{slug}/stores                       list my stores
//	POST   /workspaces/{slug}/stores                       create (native | github-repo)
//	GET    /workspaces/{slug}/stores/{id}                  one store + its items
//	POST   /workspaces/{slug}/stores/{id}/rename           rename
//	POST   /workspaces/{slug}/stores/{id}/delete           delete (cascades bindings)
//	POST   /workspaces/{slug}/stores/{id}/items            upload file / add link
//	POST   /workspaces/{slug}/stores/{id}/items/{item}/delete  remove item
//	GET    /workspaces/{slug}/stores/{id}/items/{item}/download stream content
//
// Everything is owner-only at the registry; the web just proxies the caller's
// session identity. No UUIDs are shown — stores/items/integrations are picked by
// NAME (the standing rule).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"html/template"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// StoreLibraryPage backs templates/stores.html — the list of my stores.
type StoreLibraryPage struct {
	basePage
	Slug           string
	Stores         []map[string]any
	Integrations   []NameOption // my github integration instances (name → id), for the github-repo form
	S3Integrations []NameOption // my s3 integration instances (name → id), for the s3 form
	// IntegrationRepos is a parallel array to Integrations (same order): each entry
	// is that integration's repos as [{value:"owner/name",label:"name"}], embedded
	// so the repo <select> repopulates client-side without a browser→gateway fetch
	// (the browser has no gateway auth — web brokers it). Always valid JSON.
	IntegrationRepos template.JS
	Error            string
	Flash            string
}

// StoreDetailPage backs templates/store_detail.html — one store, opened.
type StoreDetailPage struct {
	basePage
	Slug     string
	StoreID  string
	Store    map[string]any
	Items    []map[string]any
	IsGithub bool
	// AgentBindings: the agents this store grounds (ADR-0082), by NAME (never a UUID).
	AgentBindings []NameOption
	Error         string
	Flash         string
}

// GET /workspaces/{slug}/stores — list my stores.
func (s *server) handleStoreList(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := StoreLibraryPage{
		basePage:         basePage{Title: slug + " — stores", Me: sess, Section: "stores"},
		Slug:             slug,
		Flash:            flashFromQuery(r),
		IntegrationRepos: template.JS("[]"), // valid JS even on the early error return
	}
	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/stores")
	if err != nil {
		page.Error = "Could not load stores: " + err.Error()
		s.render(w, "stores.html", page)
		return
	}
	page.Stores = listFromMap(resp, "stores")
	// github-repo create needs a partner-integration picked BY NAME, never a UUID —
	// and the repo itself is picked from that integration's repo list (embedded).
	page.Integrations = s.githubIntegrationOptions(r.Context(), sess)
	page.IntegrationRepos = s.githubRepoOptions(r.Context(), sess, page.Integrations)
	page.S3Integrations = s.s3IntegrationOptions(r.Context(), sess)
	s.render(w, "stores.html", page)
}

// POST /workspaces/{slug}/stores — create a native or github-repo store.
func (s *server) handleStoreCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	backend := strings.TrimSpace(r.FormValue("backend"))
	if backend == "" {
		backend = "native"
	}
	req := map[string]any{"name": name, "backend": backend}
	if backend == "github-repo" {
		req["repo"] = strings.TrimSpace(r.FormValue("repo"))
		req["partner_integration_id"] = strings.TrimSpace(r.FormValue("partner_integration_id"))
	}
	if backend == "s3" {
		// The store's "repo" field carries the s3 container as "bucket[/prefix]" — a
		// per-store override of the integration's default bucket. The integration
		// (picked by name) supplies the endpoint + keys.
		req["repo"] = s3Container(r.FormValue("bucket"), r.FormValue("prefix"))
		req["partner_integration_id"] = strings.TrimSpace(r.FormValue("partner_integration_id"))
	}
	body, _ := json.Marshal(req)
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/stores", body)
	if err != nil || status >= 400 {
		page := StoreLibraryPage{
			basePage: basePage{Title: slug + " — stores", Me: sess, Section: "stores"},
			Slug:     slug,
			Error:    registryError(respBody, status, err, "create store failed"),
		}
		resp, _ := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/stores")
		page.Stores = listFromMap(resp, "stores")
		page.Integrations = s.githubIntegrationOptions(r.Context(), sess)
		page.IntegrationRepos = s.githubRepoOptions(r.Context(), sess, page.Integrations)
		page.S3Integrations = s.s3IntegrationOptions(r.Context(), sess)
		s.render(w, "stores.html", page)
		return
	}
	http.Redirect(w, r, storeBase(slug)+"?ok=Store+created", http.StatusSeeOther)
}

// GET /workspaces/{slug}/stores/{id} — one store + its items.
func (s *server) handleStoreDetail(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	storeID := r.PathValue("id")
	page := StoreDetailPage{
		basePage: basePage{Title: slug + " — store", Me: sess, Section: "stores"},
		Slug:     slug,
		StoreID:  storeID,
		Flash:    flashFromQuery(r),
	}
	// The store header comes from the list (the registry has no single-store GET);
	// find it by id among my stores so the page shows name/backend/default.
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/stores"); err == nil {
		for _, st := range listFromMap(resp, "stores") {
			if str(st["store_id"]) == storeID {
				page.Store = st
				page.IsGithub = str(st["backend"]) == "github-repo"
				break
			}
		}
	}
	itemsResp, err := s.registryGetJSON(r.Context(), sess, "/v1/stores/"+url.PathEscape(storeID)+"/items")
	if err != nil {
		page.Error = "Could not load items: " + err.Error()
		s.render(w, "store_detail.html", page)
		return
	}
	page.Items = listFromMap(itemsResp, "items")
	page.AgentBindings = s.storeAgentBindings(r.Context(), sess, slug, storeID)
	s.render(w, "store_detail.html", page)
}

// storeAgentBindings lists the agents a store grounds (ADR-0082), resolved to NAMES
// (the no-UUIDs rule). Reads the store's bindings, keeps the agent-kind store-grain
// ones, and maps each agent id to its name via the owner's agent list. Best-effort —
// a failed read just leaves the section empty.
func (s *server) storeAgentBindings(ctx context.Context, sess *session, slug, storeID string) []NameOption {
	resp, err := s.registryGetJSON(ctx, sess, "/v1/stores/"+url.PathEscape(storeID)+"/bindings")
	if err != nil {
		return nil
	}
	var agentIDs []string
	for _, b := range listFromMap(resp, "bindings") {
		if str(b["context_kind"]) == "agent" && str(b["grain"]) == "store" {
			if id := str(b["context_id"]); id != "" {
				agentIDs = append(agentIDs, id)
			}
		}
	}
	if len(agentIDs) == 0 {
		return nil
	}
	names := map[string]string{}
	if al, err := s.registryGetJSON(ctx, sess, "/v1/workspaces/"+url.PathEscape(slug)+"/agents"); err == nil {
		for _, a := range listFromMap(al, "agents") {
			names[str(a["agent_id"])] = str(a["name"])
		}
	}
	var out []NameOption
	for _, id := range agentIDs {
		label := firstNonEmpty(names[id], "an agent")
		out = append(out, NameOption{Label: label, Value: id})
	}
	sortOptions(out)
	return out
}

// POST /workspaces/{slug}/stores/{id}/rename — rename a store.
func (s *server) handleStoreRename(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	storeID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]string{"name": strings.TrimSpace(r.FormValue("name"))})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPatch,
		"/v1/stores/"+url.PathEscape(storeID), body)
	if err != nil || status >= 400 {
		http.Redirect(w, r, storeDetailBase(slug, storeID)+"?err="+url.QueryEscape(registryError(respBody, status, err, "rename failed")), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, storeDetailBase(slug, storeID)+"?ok=Renamed", http.StatusSeeOther)
}

// POST /workspaces/{slug}/stores/{id}/delete — delete a store. The registry has
// no bindings-impact count on store delete; the confirm dialog surfaces that a
// delete severs every binding the store carries (the API cascades).
func (s *server) handleStoreDelete(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	storeID := r.PathValue("id")
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodDelete,
		"/v1/stores/"+url.PathEscape(storeID), nil)
	if err != nil || status >= 400 {
		http.Redirect(w, r, storeBase(slug)+"?err="+url.QueryEscape(registryError(respBody, status, err, "delete failed")), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, storeBase(slug)+"?ok=Store+deleted", http.StatusSeeOther)
}

// POST /workspaces/{slug}/stores/{id}/items — upload a file (multipart) or add a
// link (kind=link). The 25MB cap is surfaced honestly in the form copy; a too-
// large file is reported by the registry (413) and shown back.
func (s *server) handleStoreItemCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	storeID := r.PathValue("id")
	kind := r.FormValue("kind") // parsed below for multipart; FormValue triggers parse

	if kind == "link" || r.FormValue("url") != "" {
		s.createStoreLink(w, r, sess, slug, storeID)
		return
	}
	s.uploadStoreFile(w, r, sess, slug, storeID)
}

func (s *server) createStoreLink(w http.ResponseWriter, r *http.Request, sess *session, slug, storeID string) {
	body, _ := json.Marshal(map[string]string{
		"title": strings.TrimSpace(r.FormValue("title")),
		"url":   strings.TrimSpace(r.FormValue("url")),
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/stores/"+url.PathEscape(storeID)+"/items", body)
	if err != nil || status >= 400 {
		http.Redirect(w, r, storeDetailBase(slug, storeID)+"?err="+url.QueryEscape(registryError(respBody, status, err, "add link failed")), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, storeDetailBase(slug, storeID)+"?ok=Link+added", http.StatusSeeOther)
}

// uploadStoreFile re-encodes the browser's multipart upload into a fresh
// multipart body for the registry (the registry reads form field "file" + an
// optional "title"). Capped at the per-item ceiling + slack so an over-cap
// upload is rejected here as well as at the registry.
func (s *server) uploadStoreFile(w http.ResponseWriter, r *http.Request, sess *session, slug, storeID string) {
	if err := r.ParseMultipartForm(storeMaxUpload + (1 << 20)); err != nil {
		http.Redirect(w, r, storeDetailBase(slug, storeID)+"?err="+url.QueryEscape("file too large or malformed (cap 25MB)"), http.StatusSeeOther)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Redirect(w, r, storeDetailBase(slug, storeID)+"?err="+url.QueryEscape("choose a file to upload"), http.StatusSeeOther)
		return
	}
	defer func() { _ = file.Close() }()

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if title := strings.TrimSpace(r.FormValue("title")); title != "" {
		_ = mw.WriteField("title", title)
	}
	part, err := mw.CreateFormFile("file", header.Filename)
	if err != nil {
		http.Redirect(w, r, storeDetailBase(slug, storeID)+"?err="+url.QueryEscape("upload failed"), http.StatusSeeOther)
		return
	}
	if _, err := io.Copy(part, io.LimitReader(file, storeMaxUpload+1)); err != nil {
		http.Redirect(w, r, storeDetailBase(slug, storeID)+"?err="+url.QueryEscape("upload read failed"), http.StatusSeeOther)
		return
	}
	_ = mw.Close()

	respBody, status, err := s.registryCallContentType(r.Context(), sess, http.MethodPost,
		"/v1/stores/"+url.PathEscape(storeID)+"/items", buf.Bytes(), mw.FormDataContentType())
	if err != nil || status >= 400 {
		http.Redirect(w, r, storeDetailBase(slug, storeID)+"?err="+url.QueryEscape(registryError(respBody, status, err, "upload failed")), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, storeDetailBase(slug, storeID)+"?ok=File+uploaded", http.StatusSeeOther)
}

// POST /workspaces/{slug}/stores/{id}/items/{item}/delete — remove an item. The
// registry reports removed_references (item-grain bindings severed); we surface
// the count so the delete is never silent.
func (s *server) handleStoreItemDelete(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	storeID := r.PathValue("id")
	itemID := r.PathValue("item")
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodDelete,
		"/v1/items/"+url.PathEscape(itemID), nil)
	if err != nil || status >= 400 {
		http.Redirect(w, r, storeDetailBase(slug, storeID)+"?err="+url.QueryEscape(registryError(respBody, status, err, "delete item failed")), http.StatusSeeOther)
		return
	}
	msg := "Item deleted"
	var out map[string]any
	if json.Unmarshal(respBody, &out) == nil {
		if n, ok := out["removed_references"].(float64); ok && n > 0 {
			msg = "Item deleted — " + plural(int64(n), "reference") + " removed"
		}
	}
	http.Redirect(w, r, storeDetailBase(slug, storeID)+"?ok="+url.QueryEscape(msg), http.StatusSeeOther)
}

// GET /workspaces/{slug}/stores/{id}/items/{item}/download — stream a file item's
// content through the registry content endpoint, or redirect a link to its URL.
func (s *server) handleStoreItemDownload(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	itemID := r.PathValue("item")

	// Metadata first — to know kind (file/link), a filename, and the content type.
	meta, err := s.registryGetJSON(r.Context(), sess, "/v1/items/"+url.PathEscape(itemID))
	if err != nil {
		http.Error(w, "item unavailable", http.StatusNotFound)
		return
	}
	if str(meta["kind"]) == "link" {
		if u := str(meta["url"]); u != "" {
			http.Redirect(w, r, u, http.StatusSeeOther)
			return
		}
		http.Error(w, "no link url", http.StatusNotFound)
		return
	}
	body, status, err := s.registryCall(r.Context(), sess, http.MethodGet,
		"/v1/items/"+url.PathEscape(itemID)+"/content", nil)
	if err != nil || status >= 400 {
		http.Error(w, "content unavailable", http.StatusBadGateway)
		return
	}
	ct := str(meta["content_type"])
	if ct == "" {
		ct = "application/octet-stream"
	}
	name := firstNonEmpty(str(meta["backend_key"]), str(meta["title"]), "download")
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", "attachment; filename="+strconv.Quote(name))
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// --- helpers ----------------------------------------------------------------

// storeMaxUpload mirrors the registry's per-item cap (ADR-0079). Surfaced in the
// form copy and enforced here as a fast-fail before the bytes cross the wire.
const storeMaxUpload = 25 << 20

func storeBase(slug string) string {
	return "/workspaces/" + url.PathEscape(slug) + "/stores"
}

func storeDetailBase(slug, storeID string) string {
	return storeBase(slug) + "/" + url.PathEscape(storeID)
}

// flashFromQuery lifts a one-shot ?ok= success message (or ?err=) into the page.
func flashFromQuery(r *http.Request) string {
	if v := r.URL.Query().Get("ok"); v != "" {
		return v
	}
	return ""
}

// githubIntegrationOptions lists the caller's own github integration instances by NAME
// (display_name → id), so a github-repo store binds to one without a raw UUID.
// Only github-kind credentials are offered (the backend resolves a github token).
func (s *server) githubIntegrationOptions(ctx context.Context, sess *session) []NameOption {
	return s.integrationOptions(ctx, sess, func(kind string) bool { return kind == "github" })
}

// s3IntegrationOptions lists the caller's own s3 integration instances by NAME, so an
// s3 store picks its bucket credentials without a raw UUID (the standing rule).
//
// Buckets are NOT pre-listed the way github repos are: there is no s3 adapter in
// the gateway's listContainersForAdapter (the s3 case 404s), so the bucket field
// stays free-text. If an s3 ListContainers ever lands, mirror githubRepoOptions.
func (s *server) s3IntegrationOptions(ctx context.Context, sess *session) []NameOption {
	return s.integrationOptions(ctx, sess, func(kind string) bool { return kind == "s3" })
}

// githubRepoOptions fetches each github integration's repos server-side and returns
// a JSON array parallel to opts (same order): one [{value,label}] list per
// integration, where value is the container Ref ("owner/name" — exactly what the
// registry stores in a store's repo field) and label is the readable repo name.
// This follows the storeItemsJSON embed pattern: the browser has no gateway auth,
// so web brokers the list here and the page repopulates the repo <select> without
// a client-side /v1 fetch. Best-effort — a failed/empty fetch yields no options
// for that integration, and the form's free-text fallback covers the gap. Always
// returns valid JSON (at least "[]") so the embedded `var` never breaks.
func (s *server) githubRepoOptions(ctx context.Context, sess *session, opts []NameOption) template.JS {
	type repoOpt struct {
		Value string `json:"value"`
		Label string `json:"label"`
	}
	out := make([][]repoOpt, 0, len(opts))
	for _, in := range opts {
		row := make([]repoOpt, 0)
		if resp, err := s.gatewayGetJSON(ctx, sess, "/v1/integrations/"+url.PathEscape(in.Value)+"/containers"); err == nil {
			for _, c := range listFromMap(resp, "containers") {
				ref := str(c["Ref"])
				if ref == "" {
					continue
				}
				row = append(row, repoOpt{Value: ref, Label: firstNonEmpty(str(c["Name"]), ref)})
			}
		}
		out = append(out, row)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return template.JS("[]")
	}
	return template.JS(b)
}

// integrationOptions projects the caller's own integration instances to
// (name → id) options, keeping only the kinds the predicate admits. Stores
// ride the owner's personal credential, so collective rows are skipped.
func (s *server) integrationOptions(ctx context.Context, sess *session, keep func(kind string) bool) []NameOption {
	var out []NameOption
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/integrations")
	if err != nil {
		return out
	}
	for _, in := range listFromMap(resp, "integrations") {
		if scope := str(in["owner_scope"]); scope == "collective" {
			continue
		}
		kind := str(in["kind"])
		if !keep(kind) {
			continue
		}
		id := str(in["id"])
		label := firstNonEmpty(str(in["display_name"]), kind)
		if id != "" {
			out = append(out, NameOption{Label: label, Value: id})
		}
	}
	sortOptions(out)
	return out
}

// integrationOptionsForSpine is integrationOptions' strict-filter successor
// (ADR-0180 S4): a credential must match BOTH kind (the system it talks to)
// AND have this spine actually enabled — a github credential with Store
// unticked never appears here even though its kind can theoretically back
// Store. Collective rows are still excluded; stores only ever ride the
// owner's own personal credential (unchanged from integrationOptions).
func (s *server) integrationOptionsForSpine(ctx context.Context, sess *session, kind, spine string) []NameOption {
	var out []NameOption
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/integrations")
	if err != nil {
		return out
	}
	for _, in := range listFromMap(resp, "integrations") {
		if str(in["owner_scope"]) == "collective" {
			continue
		}
		if str(in["kind"]) != kind || !rowHasSpine(in, spine) {
			continue
		}
		id := str(in["id"])
		label := firstNonEmpty(str(in["display_name"]), kind)
		if id != "" {
			out = append(out, NameOption{Label: label, Value: id})
		}
	}
	sortOptions(out)
	return out
}

// s3Container joins a bucket + optional prefix into the "bucket[/prefix]" form the
// registry stores in a store's repo field (the per-store container override).
func s3Container(bucket, prefix string) string {
	bucket = strings.Trim(strings.TrimSpace(bucket), "/")
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if bucket == "" {
		return ""
	}
	if prefix == "" {
		return bucket
	}
	return bucket + "/" + prefix
}

// registryCallContentType is registryCall with an explicit upstream Content-Type
// (multipart upload). svcclient.Call sets application/json by default, which the
// registry's multipart parser would reject — so the file upload needs this seam.
func (s *server) registryCallContentType(ctx context.Context, sess *session, method, urlPath string, body []byte, contentType string) ([]byte, int, error) {
	return s.registry.CallWithContentType(ctx, method, urlPath, body, contentType, registryIdentity(sess))
}
