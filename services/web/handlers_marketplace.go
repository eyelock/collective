// Internal collective marketplace web handlers (ADR-0133 §4, S8, #349) —
// browse other Partners' listed skills, request an install, and (as an
// owner) review incoming requests. All calls proxy to the registry, which
// owns the listing/request bookkeeping and the actual copy-on-approve.
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
)

// POST /workspaces/{slug}/skills/{id}/list-toggle
func (s *server) handleSkillListToggle(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	// The marketplace listing is a singleton sub-resource: POST creates it,
	// DELETE removes it (ADR-0157 wave 4 — no list/unlist verb pair).
	method := http.MethodPost
	if r.FormValue("listed") != "true" {
		method = http.MethodDelete
	}
	_, _, _ = s.registryCall(r.Context(), sess, method,
		"/v1/skills/"+url.PathEscape(skillID)+"/listing", nil)
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/skills", http.StatusSeeOther)
}

// MarketplaceBrowsePage holds data for the "browse other Partners' skills" page.
type MarketplaceBrowsePage struct {
	basePage
	Slug    string
	Skills  []map[string]any
	Plugins []map[string]any // the caller's own plugins — the "install into" picker
	Error   string
}

// GET /workspaces/{slug}/marketplace
func (s *server) handleMarketplaceBrowse(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := MarketplaceBrowsePage{
		basePage: basePage{Title: slug + " — marketplace", Me: sess, Section: "skills"},
		Slug:     slug,
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/marketplace/skills"); err == nil {
		page.Skills = listFromMap(resp, "skills")
	} else {
		page.Error = "Couldn't reach the marketplace. Try again in a moment."
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/plugins"); err == nil {
		if rows, ok := resp["plugins"].([]any); ok {
			for _, row := range rows {
				if m, ok := row.(map[string]any); ok {
					page.Plugins = append(page.Plugins, m)
				}
			}
		}
	}
	s.render(w, "marketplace_browse.html", page)
}

// POST /workspaces/{slug}/marketplace/skills/{id}/install-requests
func (s *server) handleMarketplaceInstallRequest(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	body, err := json.Marshal(map[string]string{"dest_plugin_id": r.FormValue("dest_plugin_id")})
	if err == nil {
		_, _, _ = s.registryCall(r.Context(), sess, http.MethodPost,
			"/v1/marketplace/skills/"+url.PathEscape(skillID)+"/install-requests", body)
	}
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/marketplace", http.StatusSeeOther)
}

// MarketplaceRequestsPage holds the owner's incoming-request review queue,
// gathered across every listed skill in the workspace.
type MarketplaceRequestsPage struct {
	basePage
	Slug     string
	Requests []map[string]any
	Error    string
}

// GET /workspaces/{slug}/marketplace/requests
func (s *server) handleMarketplaceRequests(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := MarketplaceRequestsPage{
		basePage: basePage{Title: slug + " — marketplace requests", Me: sess, Section: "skills"},
		Slug:     slug,
	}
	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/skills")
	if err != nil {
		page.Error = "Couldn't load your skills."
		s.render(w, "marketplace_requests.html", page)
		return
	}
	rows, _ := resp["skills"].([]any)
	for _, row := range rows {
		m, ok := row.(map[string]any)
		if !ok || m["listed"] != true {
			continue
		}
		skillID, _ := m["id"].(string)
		skillName, _ := m["name"].(string)
		// /v1/skills/{id}/install-requests IS paginated server-side
		// (httpx.ParseLimitOffset) — registryListAll follows Link: rel="next"
		// to exhaustion so a skill with more than one page of pending requests
		// never silently loses rows off the bottom (the single-fetch call this
		// replaced did exactly that with no error or indication).
		reqRows, err := s.registryListAll(r.Context(), sess, "/v1/skills/"+url.PathEscape(skillID)+"/install-requests?status=pending")
		if err != nil {
			continue
		}
		for _, rm := range reqRows {
			rm["skill_name"] = skillName
			page.Requests = append(page.Requests, rm)
		}
	}
	s.render(w, "marketplace_requests.html", page)
}

// POST /workspaces/{slug}/marketplace/requests/{id}/approve
func (s *server) handleMarketplaceRequestApprove(w http.ResponseWriter, r *http.Request) {
	s.decideMarketplaceRequest(w, r, "approve")
}

// POST /workspaces/{slug}/marketplace/requests/{id}/decline
func (s *server) handleMarketplaceRequestDecline(w http.ResponseWriter, r *http.Request) {
	s.decideMarketplaceRequest(w, r, "decline")
}

func (s *server) decideMarketplaceRequest(w http.ResponseWriter, r *http.Request, verb string) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	reqID := r.PathValue("id")
	_, _, _ = s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/install-requests/"+url.PathEscape(reqID)+"/"+verb, nil)
	http.Redirect(w, r, "/workspaces/"+url.PathEscape(slug)+"/marketplace/requests", http.StatusSeeOther)
}
