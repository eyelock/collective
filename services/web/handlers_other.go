// Members, settings, inbox, reviews, notifications, activity, and the
// shared "coming soon" placeholder.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/eyelock/collective/libs/svcclient"
)

// buildNotifNext converts the gateway's opaque next-link URL into the query
// string for the web-tier /notifications?... Load-more URL, preserving the
// include_seen flag and copying the gateway's cursor params (after/offset).
func buildNotifNext(gatewayNext string, includeSeen bool) string {
	parsed, err := url.Parse(gatewayNext)
	q := url.Values{}
	if err == nil {
		for _, k := range []string{"after", "offset", "limit"} {
			if v := parsed.Query().Get(k); v != "" {
				q.Set(k, v)
			}
		}
	}
	if includeSeen {
		q.Set("include_seen", "true")
	}
	return q.Encode()
}

// gatewayListAll follows Link-header pages from a gateway list endpoint (ADR-0139)
// and returns all rows combined. Used by home-stream assemblers that need the full
// set to merge and sort across sources.
func (s *server) gatewayListAll(ctx context.Context, sess *session, urlPath string) ([]map[string]any, error) {
	var all []map[string]any
	next := urlPath
	for next != "" {
		rows, hdr, err := s.gatewayGetArray(ctx, sess, next)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
		next = svcclient.NextLink(hdr)
	}
	return all, nil
}

// ---- Members --------------------------------------------------------------

func (s *server) handleMembers(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := MembersPage{
		basePage: basePage{Title: slug + " — members", Me: sess, Section: "members"},
		Slug:     slug,
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/members"); err == nil {
		page.Members = listFromMap(resp, "members")
	} else {
		page.Error = "members fetch failed: " + err.Error()
	}
	s.render(w, "members.html", page)
}

func (s *server) handleMembersAdd(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	_ = r.ParseForm()
	username := strings.TrimSpace(r.FormValue("username"))
	role := r.FormValue("role_slug")
	if role == "" {
		role = "workspace.co_admin"
	}
	body, _ := json.Marshal(map[string]string{"username": username, "role_slug": role})
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/members", body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if status != http.StatusOK {
		http.Error(w, fmt.Sprintf("member add failed (status %d)", status), status)
		return
	}
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/members", http.StatusSeeOther)
}

func (s *server) handleMembersRemove(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	username := r.PathValue("username")
	_, status, err := s.registryCall(r.Context(), sess, http.MethodDelete,
		"/v1/workspaces/"+url.PathEscape(slug)+"/members/"+url.PathEscape(username), nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if status != http.StatusOK {
		http.Error(w, fmt.Sprintf("member remove failed (status %d)", status), status)
		return
	}
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/members", http.StatusSeeOther)
}

// ---- Notifications --------------------------------------------------------

func (s *server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	includeSeen := r.URL.Query().Get("include_seen") == "true"
	page := NotificationsPage{
		basePage:    basePage{Title: "Notifications", Me: sess, Section: "notifications"},
		IncludeSeen: includeSeen,
	}
	q := r.URL.Query()
	path := "/v1/notifications"
	gq := url.Values{}
	if includeSeen {
		gq.Set("include_seen", "true")
	}
	if after := q.Get("after"); after != "" {
		gq.Set("after", after)
	}
	if len(gq) > 0 {
		path += "?" + gq.Encode()
	}
	if rows, hdr, err := s.gatewayGetArray(r.Context(), sess, path); err == nil {
		page.Notifications = rows
		if next := svcclient.NextLink(hdr); next != "" {
			page.NextURL = "/notifications?" + buildNotifNext(next, includeSeen)
		}
	} else {
		page.Error = "notifications fetch failed: " + err.Error()
	}
	s.render(w, "notifications.html", page)
}

// unseenBadgeCap bounds the bell badge. The gateway's /v1/notifications returns
// at most `limit` rows plus a has_more flag (default limit 50); we ask for that
// page of UNSEEN-only rows and display its length, or "50+" when there are more.
const unseenBadgeCap = 50

// unseenCount returns the caller's unseen-notification count for the top-bar bell
// badge, plus a capped flag. It is best-effort: any read failure yields (0,false)
// (the badge just hides) and never errors the page. One cheap gateway read per
// call — the unseen list is capped at unseenBadgeCap, and the count is reported
// as that cap with capped=true when the gateway advertises a next page (ADR-0139;
// the template renders "50+").
func (s *server) unseenCount(ctx context.Context, sess *session) (count int, capped bool, pollSeconds int) {
	pollSeconds = 5
	if sess == nil {
		return 0, false, pollSeconds
	}
	// Default (no include_seen) is unseen-only; cap the page at the badge ceiling.
	rows, hdr, err := s.gatewayGetArray(ctx, sess, fmt.Sprintf("/v1/notifications?limit=%d", unseenBadgeCap))
	if err != nil {
		return 0, false, pollSeconds
	}
	// The collective's live-update cadence rides a response header (ADR-0141) so the
	// self-polling bell gets it without an extra round-trip — the body is the bare
	// array the Link-header pagination contract requires (ADR-0139).
	if v, err := strconv.Atoi(hdr.Get("X-Live-Poll-Seconds")); err == nil && v >= 2 {
		pollSeconds = v
	}
	// A rel="next" link means there are more unseen than the cap (ADR-0139).
	if svcclient.NextLink(hdr) != "" {
		return unseenBadgeCap, true, pollSeconds
	}
	return len(rows), false, pollSeconds
}

// handleNotificationBadge re-renders just the self-polling bell (ADR-0141), so
// the unseen count updates live without a page refresh. Swaps itself outerHTML
// and re-arms the poll at the collective's cadence.
func (s *server) handleNotificationBadge(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	count, capped, poll := s.unseenCount(r.Context(), sess)
	s.renderFragment(w, "bell", bellData{UnseenCount: count, UnseenCountCapped: capped, PollSeconds: poll})
}

// bellData is the minimal shape the bell template needs — the same fields it
// reads off basePage on a full-page render.
type bellData struct {
	UnseenCount       int
	UnseenCountCapped bool
	PollSeconds       int
}

func (s *server) handleNotificationSeen(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	if _, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/notifications/"+url.PathEscape(id)+"/seen", nil); err != nil || status >= 400 {
		http.Error(w, fmt.Sprintf("mark seen failed (status %d): %v", status, err), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/notifications", http.StatusSeeOther)
}

// handleNotificationsMarkSelected marks the checkbox-selected notifications seen
// (bulk "Mark selected as seen"). The gateway has no batch endpoint, so this
// loops its per-id seen call; each is best-effort so one bad id doesn't sink the
// rest. PRG back to the list, preserving the unseen/all view.
func (s *server) handleNotificationsMarkSelected(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	for _, id := range r.Form["ids"] {
		if id == "" {
			continue
		}
		_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/notifications/"+url.PathEscape(id)+"/seen", nil)
	}
	http.Redirect(w, r, notificationsReturn(r), http.StatusSeeOther)
}

// handleNotificationsMarkAll marks every unseen notification seen via the
// gateway's bulk endpoint ("Mark all as seen"). PRG back to the list.
func (s *server) handleNotificationsMarkAll(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if _, status, err := s.gatewayCall(r.Context(), sess, http.MethodPut, "/v1/notifications/seen", nil); err != nil || status >= 400 {
		http.Error(w, fmt.Sprintf("mark all seen failed (status %d): %v", status, err), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, notificationsReturn(r), http.StatusSeeOther)
}

// notificationsReturn keeps the "show all" vs "unseen only" view across the PRG
// redirect after a bulk action (the form carries include_seen as a hidden field).
func notificationsReturn(r *http.Request) string {
	if r.FormValue("include_seen") == "true" {
		return "/notifications?include_seen=true"
	}
	return "/notifications"
}

// ---- Settings -------------------------------------------------------------

func (s *server) handleSettings(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := SettingsPage{
		basePage: basePage{Title: slug + " — settings", Me: sess, Section: "settings"},
		Slug:     slug,
		Flash:    s.pageMessage(w, r, "flash"),
		Error:    s.pageMessage(w, r, "err"),
		Tab:      r.URL.Query().Get("tab"),
	}
	// Slack manifest event Request URL: prefer the public gateway URL (host-swapped
	// to the caller's collective, like the webhook URL); fall back to the internal
	// gateway URL so the manifest is always structurally complete (the dev URL just
	// isn't reachable by Slack — flagged in the UI).
	if gw := s.gatewayBaseFor(r); gw != "" {
		page.ManifestGwURL = gw
		page.HasPublicGwURL = true
	} else if gw := strings.TrimRight(s.gatewayURL, "/"); gw != "" {
		page.ManifestGwURL = gw
	} else {
		page.ManifestGwURL = defaultGateway
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)); err == nil {
		page.Workspace = resp
	} else {
		page.Error = "workspace fetch failed: " + err.Error()
		s.render(w, "settings.html", page)
		return
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/members"); err == nil {
		page.Members = listFromMap(resp, "members")
	}
	// Delivery routes (outbound, ADR-0122). Best-effort. Inbound identity links
	// moved to the My-profile "Integration identities" tab (ADR-0135).
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/partners/"+url.PathEscape(sess.Username)+"/delivery-routes"); err == nil {
		page.Routes = listFromMap(resp, "routes")
	}
	// Carrier choices for the add-route form, across the deliverable adapters.
	// Each option carries its adapter so the form needs no separate adapter field.
	for _, adapter := range []string{"email", "slack"} {
		resp, err := s.registryGetJSON(r.Context(), sess, "/v1/partners/"+url.PathEscape(sess.Username)+"/carriers?adapter="+adapter)
		if err != nil {
			continue
		}
		for _, c := range listFromMap(resp, "carriers") {
			c["adapter"] = adapter
			page.Carriers = append(page.Carriers, c)
		}
	}
	// The caller's own integration instances (ADR-0097 unified resource; rows
	// carry owner_scope — this page shows the partner-owned ones). Best-effort.
	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/integrations"); err == nil {
		partnerInts := filterByOwnerScope(listFromMap(resp, "integrations"), "partner")
		// LLM keys (BYOK) surface on the Models tab; channels on Integrations.
		page.LLMKeys, page.Integrations = splitLLMKeys(partnerInts)
		sortIntegrationsForDisplay(page.Integrations)
		sortIntegrationsForDisplay(page.LLMKeys)
	}
	// Models tab (ADR-0119): the catalogue + rates, and the partner's own default.
	// Best-effort — a gateway hiccup leaves the tab on "use the collective default".
	page.Models = s.fetchLLMModels(r.Context(), sess)
	page.PartnerDefVendor, page.PartnerDefModel = s.partnerLLMDefault(r.Context(), sess)
	page.DefaultVendorNoKey = partnerLacksKeyForVendor(page.PartnerDefVendor, page.LLMKeys)
	// Full catalogue (incl. retired) for the rate-card table + collapsed
	// "Retired models" section (ADR-0149). Read-only here.
	page.ActiveModels, page.RetiredModels = splitModelsByRetired(s.fetchLLMModelsAll(r.Context(), sess))
	// Inbound webhook URL parts — identical to the admin console (ADR-0093):
	// personal instances receive events through the same per-collective endpoint.
	// Host-swapped to the caller's collective so the shown URL matches their own
	// host, not the c0 host baked into GATEWAY_PUBLIC_URL (events route by
	// ?collective_id, not host).
	page.WebhookBase = s.gatewayBaseFor(r)
	page.CollectiveSlug = sess.CollectiveID
	// Skills runtime-mode default (ADR-0138) — best-effort.
	page.SkillsDefaultMode = s.skillsDefaultRuntimeMode(r.Context(), sess)
	page.SkillsNativeAllow = s.collectiveNativeAllowed(r.Context(), sess)
	s.render(w, "settings.html", page)
}

func (s *server) handleSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	_ = r.ParseForm()
	body := map[string]any{
		"display_name": strings.TrimSpace(r.FormValue("display_name")),
		"description":  r.FormValue("description"),
		"public":       r.FormValue("public") == "on",
	}
	payload, _ := json.Marshal(body)
	if _, status, err := s.registryCall(r.Context(), sess, http.MethodPatch,
		"/v1/workspaces/"+url.PathEscape(slug), payload); err != nil || status >= 400 {
		http.Error(w, fmt.Sprintf("update failed (status %d): %v", status, err), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/workspace/settings?flash=details_saved&tab=details", http.StatusSeeOther)
}

func (s *server) handleSettingsTransfer(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	_ = r.ParseForm()
	newOwner := strings.TrimSpace(r.FormValue("new_owner_username"))
	if newOwner == "" {
		http.Error(w, "new_owner_username required", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]string{"new_owner_username": newOwner})
	if _, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/transfer", body); err != nil || status >= 400 {
		http.Error(w, fmt.Sprintf("transfer failed (status %d): %v", status, err), http.StatusBadGateway)
		return
	}
	// After transfer, caller may no longer own this workspace — bounce to their own.
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(sess.Username), http.StatusSeeOther)
}

func (s *server) handleSettingsDelete(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	_ = r.ParseForm()
	confirm := strings.TrimSpace(r.FormValue("confirm_slug"))
	force := r.FormValue("force") == "on"
	if confirm != slug {
		http.Error(w, "confirmation text did not match workspace slug", http.StatusBadRequest)
		return
	}
	// svcclient merges the collective_id/caller identity into whatever query
	// the path already carries, so the optional ?force=true just rides along.
	path := "/v1/workspaces/" + url.PathEscape(slug)
	if force {
		path += "?force=true"
	}
	body, status, err := s.registry.Call(r.Context(), http.MethodDelete, path, nil, registryIdentity(sess))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if status == http.StatusConflict {
		http.Redirect(w, r, s.messageURL(w, r, "/workspaces/"+url.PathEscape(slug)+"/settings", "flash", "Refused: "+string(body)), http.StatusSeeOther)
		return
	}
	if status >= 400 {
		http.Error(w, fmt.Sprintf("delete failed (status %d): %s", status, body), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---- Activity -------------------------------------------------------------

// gatherActivity reads the caller's usage rollup + recent errors from the meter.
// Both reads are best-effort and caller-scoped (only what this Partner has
// triggered); a failed read just yields a nil slice, so the panel shows its
// empty state rather than erroring the page. Extracted from the old standalone
// /activity handler so /me's Activity tab reuses the exact same read (ADR self
// view fold-in). Names not UUIDs: the meter rows already carry agent_name, which
// the template renders directly (no raw-id fallback).
func (s *server) gatherActivity(r *http.Request, sess *session) (usage, recentErrors []map[string]any) {
	q := url.Values{"partner": []string{sess.PartnerID}, "collective_id": []string{sess.CollectiveID}}
	if body, _, err := s.meterCall(r.Context(), http.MethodGet, "/v1/usage?"+q.Encode(), nil, svcclient.Identity{Bearer: sess.AccessToken}); err == nil {
		var parsed map[string]any
		_ = json.Unmarshal(body, &parsed)
		usage = listFromMap(parsed, "results")
	}

	// The meter scopes recent errors to the bearer token's Partner.
	if body, _, err := s.meterCall(r.Context(), http.MethodGet, "/v1/errors/recent", nil, svcclient.Identity{Bearer: sess.AccessToken}); err == nil {
		var parsed map[string]any
		_ = json.Unmarshal(body, &parsed)
		recentErrors = listFromMap(parsed, "results")
	}
	return usage, recentErrors
}

// ---- Gateway HTTP helpers -------------------------------------------------

// markSubjectSeen clears the viewer's unseen notifications for a subject —
// opening the thread IS seeing them. Best-effort: never blocks the page.
func (s *server) markSubjectSeen(ctx context.Context, sess *session, subjectID string) {
	if subjectID == "" {
		return
	}
	_, _, _ = s.gatewayCall(ctx, sess, http.MethodPost,
		"/v1/notifications/subject/"+url.PathEscape(subjectID)+"/seen", nil)
}

func (s *server) gatewayGetJSON(ctx context.Context, sess *session, urlPath string) (map[string]any, error) {
	body, status, err := s.gatewayCall(ctx, sess, http.MethodGet, urlPath, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, &svcclient.StatusError{Status: status, Body: string(body)}
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// gatewayCall panics upstream401{} on a 401 — see requireAuth, which recovers
// it (same rationale as registryCall).
func (s *server) gatewayCall(ctx context.Context, sess *session, method, urlPath string, body []byte) ([]byte, int, error) {
	if method != http.MethodGet { // a write may run a model before it answers
		awaitSlowReply(ctx)
	}
	resp, status, err := s.gateway.Call(ctx, method, urlPath, body, svcclient.Identity{Bearer: sess.AccessToken})
	if status == http.StatusUnauthorized {
		panic(upstream401{})
	}
	return resp, status, err
}

// meterCall/conciergeCall wrap the peer client's raw Call with the same
// upstream401{} panic as registryCall/gatewayCall, same signature as
// svcclient.Caller.Call so existing s.meter.Call(...)/s.concierge.Call(...)
// call sites become s.meterCall(...)/s.conciergeCall(...) with no argument
// reordering. meter/concierge reads are mostly best-effort page-data fillers
// that degrade silently on most failures, but a 401 specifically means the
// session itself is dead, not "this one widget is unavailable" — it must
// still redirect, not degrade.
func (s *server) meterCall(ctx context.Context, method, urlPath string, body []byte, id svcclient.Identity) ([]byte, int, error) {
	resp, status, err := s.meter.Call(ctx, method, urlPath, body, id)
	if status == http.StatusUnauthorized {
		panic(upstream401{})
	}
	return resp, status, err
}

func (s *server) conciergeCall(ctx context.Context, method, urlPath string, body []byte, id svcclient.Identity) ([]byte, int, error) {
	resp, status, err := s.concierge.Call(ctx, method, urlPath, body, id)
	if status == http.StatusUnauthorized {
		panic(upstream401{})
	}
	return resp, status, err
}

// gatewayGetArray GETs a bare-array list endpoint (ADR-0139) and returns the
// rows together with the response header, whose Link: rel="next" carries the
// next page (svcclient.NextLink reads it). Replaces gatewayGetJSON for endpoints
// migrated off the wrapped {rows, has_more} body shape.
func (s *server) gatewayGetArray(ctx context.Context, sess *session, urlPath string) ([]map[string]any, http.Header, error) {
	resp, err := s.gateway.CallResp(ctx, http.MethodGet, urlPath, nil, svcclient.Identity{Bearer: sess.AccessToken})
	if err != nil {
		return nil, nil, err
	}
	if resp.Status == http.StatusUnauthorized {
		panic(upstream401{})
	}
	if resp.Status != http.StatusOK {
		return nil, nil, &svcclient.StatusError{Status: resp.Status, Body: string(resp.Body)}
	}
	var rows []map[string]any
	if err := json.Unmarshal(resp.Body, &rows); err != nil {
		return nil, nil, err
	}
	return rows, resp.Header, nil
}
