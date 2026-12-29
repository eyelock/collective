// Network web UI — the Partner's rolodex + durable Associates (ADR-0077,
// FR6/FR8/FR78).
//
//	GET  /network                       — rolodex (cards) + My Associates
//	POST /network/cards                 — add a contact card
//	POST /network/cards/{id}            — edit a card
//	POST /network/cards/{id}/archive    — archive a card
//	POST /network/cards/{id}/onboard    — bring a card on board (invite → Associate)
//	POST /network/edges/{edge_id}/annotate    — update the private note on an associate
//	POST /network/{edge_id}/remove      — remove the durable relationship (cascade)
//	GET  /network/{edge_id}/messages    — the edge message thread (FR78)
//	POST /network/{edge_id}/messages    — post a message
//
// web stays a thin proxy (ADR-0023/0030): every action is a registry call with
// the partner's forwarded token; RBAC + validation are the registry's job.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/eyelock/collective/libs/svcclient"
)

type NetworkPage struct {
	basePage
	Slug string
	// Cards is ONE PAGE of the rolodex (FR6/FR8, #600) — contact references,
	// not users. Each row's SharedAgents/Projects are folded in for the
	// converted ones via Associates. CardsCount is the exact total
	// (X-Total-Count); CardsPager navigates it.
	Cards      []map[string]any
	CardsCount int
	CardsPager Pager
	// Associates is ONE PAGE of the Partner's durable Associate edges (#600),
	// each enriched with the projects they're a member of + the agents
	// currently shared with them. AssociatesCount/AssociatesPager mirror Cards.
	Associates      []map[string]any
	AssociatesCount int
	AssociatesPager Pager
	Invitations     []map[string]any // pending/past bring-on-board invitations
	JoinURL         string
	Error           string
	Notice          string
}

func (s *server) handleNetwork(w http.ResponseWriter, r *http.Request) {
	s.renderNetwork(w, r, sessionFrom(r.Context()), "", "")
}

// renderNetwork loads ONE PAGE of the rolodex (cards) + ONE PAGE of the
// durable Associates (#600, CONTRIBUTING.md's bounded/offset-list pattern —
// each is a small, hand-curated list, same shape as #598's Admin Members) and
// renders the unified Network page. Cards and Associates page independently
// via namespaced query params (cards_limit/cards_offset vs
// assoc_limit/assoc_offset, see pager.go's paramPrefix) so paging one never
// resets the other. An optional inline error banner / freshly-minted
// activation link keep a failed action or a created invitation on the styled
// page (ADR-0023). joinURL is non-empty only right after a
// bring-on-board.
func (s *server) renderNetwork(w http.ResponseWriter, r *http.Request, sess *session, errMsg, joinURL string) {
	slug := sess.Username
	page := NetworkPage{
		basePage: basePage{Title: "Network", Me: sess, Section: "network"},
		Slug:     slug,
		Notice:   s.pageMessage(w, r, "notice"),
		Error:    errMsg,
		JoinURL:  joinURL,
	}

	assocExtra := carryOverParams(r, "assoc_limit", "assoc_offset")
	cardsExtra := carryOverParams(r, "cards_limit", "cards_offset")

	cardsPath := "/v1/workspaces/" + url.PathEscape(slug) + "/cards" + prefixedCursor(r, "cards_")
	if resp, err := s.registry.CallResp(r.Context(), http.MethodGet, cardsPath, nil, registryIdentity(sess)); err == nil && resp.Status == http.StatusOK {
		// ADR-0139 (#709): bare array, not a {"cards": …} envelope (#752 — the
		// envelope parse rendered an empty rolodex under a non-zero count).
		var rows []map[string]any
		_ = json.Unmarshal(resp.Body, &rows)
		page.Cards = rows
		page.CardsCount = countOr(svcclient.TotalCount(resp.Header), len(page.Cards))
		page.CardsPager = buildPager(r, "/network", assocExtra, "cards_", page.CardsCount, s.effectivePageSize(r.Context(), sess))
		// FR8 migration seam (ADR-0162 §7): a card brought on board has a real
		// partner identity, so render its structured weekly windows instead of
		// the retired freetext availability field. Best-effort per card.
		for _, c := range page.Cards {
			if pid := str(c["member_partner_id"]); pid != "" {
				c["schedule_summary"] = s.cardScheduleSummary(r.Context(), sess, pid)
			}
		}
	} else if errMsg == "" {
		if err == nil {
			err = fmt.Errorf("HTTP %d", resp.Status)
		}
		page.Error = "rolodex fetch failed: " + err.Error()
	}

	assocRows, assocTotal := s.associateRows(r, sess)
	page.Associates = assocRows
	page.AssociatesCount = assocTotal
	page.AssociatesPager = buildPager(r, "/network", cardsExtra, "assoc_", assocTotal, s.effectivePageSize(r.Context(), sess))

	if rows, err := s.registryListAll(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/invitations"); err == nil {
		// The registry returns every invitation ever struck from this
		// workspace (pending/accepted/revoked/expired) — filter to pending
		// here so the "Pending invitations" heading and its Resend/Revoke
		// actions stay true to what's shown (#328: a settled invitation was
		// surfacing here with a stale label and no actionable path).
		// ADR-0139 bare array; ListAll so a pending invite can't hide past page 1.
		for _, inv := range rows {
			if str(inv["status"]) == "pending" {
				page.Invitations = append(page.Invitations, inv)
			}
		}
	}
	s.render(w, "network.html", page)
}

// carryOverParams reads the named query params off r (when present) into a
// fresh url.Values — used to hand one section's own pagination state to the
// OTHER section's buildPager call as "extra", so paging Cards doesn't reset
// Associates' page and vice versa (#600).
func carryOverParams(r *http.Request, names ...string) url.Values {
	extra := url.Values{}
	for _, n := range names {
		if v := r.URL.Query().Get(n); v != "" {
			extra.Set(n, v)
		}
	}
	return extra
}

// prefixedCursor forwards the request's namespaced limit/offset (e.g.
// cards_limit/cards_offset) to the registry as plain ?limit=/?offset=,
// returning "" when neither is set.
func prefixedCursor(r *http.Request, prefix string) string {
	q := url.Values{}
	if v := r.URL.Query().Get(prefix + "limit"); v != "" {
		q.Set("limit", v)
	}
	if v := r.URL.Query().Get(prefix + "offset"); v != "" {
		q.Set("offset", v)
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

// associateRows fetches ONE PAGE of the Partner's durable Associates (#600),
// each enriched with the projects they're a member of and the agents
// currently shared with them (aggregated across that person's
// project_shares). The introducer's own projects are the source of truth: we
// walk the Partner's projects once and fold in each project's members +
// shares, so an Associate's row shows exactly where they help and what they
// can reach — by NAME, never an id. Returns the page's rows and the
// collection's exact total (X-Total-Count, falling back to the page length).
func (s *server) associateRows(r *http.Request, sess *session) ([]map[string]any, int) {
	rows := []map[string]any{}
	path := "/v1/workspaces/" + url.PathEscape(sess.Username) + "/network" + prefixedCursor(r, "assoc_")
	resp, err := s.registry.CallResp(r.Context(), http.MethodGet, path, nil, registryIdentity(sess))
	if err != nil || resp.Status != http.StatusOK {
		return rows, 0
	}
	// ADR-0139 (#709): bare array, not a {"network": …} envelope (#752).
	var edges []map[string]any
	_ = json.Unmarshal(resp.Body, &edges)
	// Walk my projects once; build username → (projects, shared agents).
	projectsBy, sharesBy := s.memberFootprint(r, sess)
	for _, e := range edges {
		if str(e["status"]) != "active" {
			continue
		}
		u := str(e["member_username"])
		e["projects"] = projectsBy[u]
		e["shared_agents"] = sharesBy[u]
		rows = append(rows, e)
	}
	return rows, countOr(svcclient.TotalCount(resp.Header), len(rows))
}

// memberFootprint walks the caller's projects and returns, per member username,
// the projects they're on and the distinct agents shared with them — the
// read-side the My-Associates rows hang off. Best-effort: a failed read yields
// empty maps (the rows render with no projects/shares rather than erroring).
func (s *server) memberFootprint(r *http.Request, sess *session) (projectsBy, sharesBy map[string][]map[string]any) {
	projectsBy = map[string][]map[string]any{}
	sharesBy = map[string][]map[string]any{}
	seenShare := map[string]bool{} // username|agent_id — dedupe across projects
	presp, err := s.registryGetJSON(r.Context(), sess, "/v1/projects")
	if err != nil {
		return projectsBy, sharesBy
	}
	for _, p := range listFromMap(presp, "projects") {
		slug := str(p["slug"])
		if slug == "" {
			continue
		}
		over, err := s.registryGetJSON(r.Context(), sess, "/v1/projects/"+url.PathEscape(slug))
		if err != nil {
			continue
		}
		for _, m := range listFromMap(over, "partner_members") {
			u := str(m["username"])
			projectsBy[u] = append(projectsBy[u], p)
		}
		if sresp, err := s.registryGetJSON(r.Context(), sess, "/v1/projects/"+url.PathEscape(slug)+"/shares"); err == nil {
			for _, sh := range listFromMap(sresp, "shares") {
				u := str(sh["member_username"])
				key := u + "|" + str(sh["agent_id"])
				if u == "" || seenShare[key] {
					continue
				}
				seenShare[key] = true
				sharesBy[u] = append(sharesBy[u], sh)
			}
		}
	}
	return projectsBy, sharesBy
}

// ---- Contractor cards (FR6/FR8) — the rolodex ------------------------------

func (s *server) handleCardCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	body := cardBody(r)
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(sess.Username)+"/cards", body)
	if err != nil {
		s.renderNetwork(w, r, sess, "Couldn't reach the collective — the card wasn't saved.", "")
		return
	}
	if status != http.StatusOK {
		s.renderNetwork(w, r, sess, aclErrorReason(resp, "The collective refused the card."), "")
		return
	}
	http.Redirect(w, r, "/network?notice=card_added", http.StatusSeeOther)
}

func (s *server) handleCardUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	body := cardBody(r)
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPatch,
		"/v1/cards/"+url.PathEscape(r.PathValue("id")), body)
	if err != nil {
		s.renderNetwork(w, r, sess, "Couldn't reach the collective — the card wasn't saved.", "")
		return
	}
	if status != http.StatusOK {
		s.renderNetwork(w, r, sess, aclErrorReason(resp, "The collective refused the change."), "")
		return
	}
	http.Redirect(w, r, "/network?notice=card_updated", http.StatusSeeOther)
}

// handleCardArchive deletes the card from the rolodex (DELETE /v1/cards/{id}).
// "Archive" is the Partner-facing verb — a card carries nothing, so removing it
// frees nothing; it just tidies the rolodex.
func (s *server) handleCardArchive(w http.ResponseWriter, r *http.Request) {
	s.proxyAndRedirect(w, r, http.MethodDelete,
		"/v1/cards/"+url.PathEscape(r.PathValue("id")), nil, "/network?notice=card_removed")
}

// cardBody marshals the rolodex form into the registry's card shape. Skills are
// a comma list; annotation is the FR6 private markdown note.
func cardBody(r *http.Request) []byte {
	_ = r.ParseForm()
	skills := []string{}
	for _, sk := range strings.Split(r.FormValue("skills"), ",") {
		if t := strings.TrimSpace(sk); t != "" {
			skills = append(skills, t)
		}
	}
	body, _ := json.Marshal(map[string]any{
		"name":       strings.TrimSpace(r.FormValue("name")),
		"skills":     skills,
		"contact":    strings.TrimSpace(r.FormValue("contact")),
		"annotation": r.FormValue("annotation"),
	})
	return body
}

// returnTo resolves the optional return_to form value — local paths only, so a
// form can land the user back where it lives (the person page's relationship
// panel posts these). Anything else falls back to the handler's default.
func returnTo(r *http.Request, fallback string) string {
	return localPathOr(r.FormValue("return_to"), fallback)
}

func (s *server) handleNetworkAnnotate(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	body, _ := json.Marshal(map[string]string{"annotation": r.FormValue("annotation")})
	s.proxyAndRedirect(w, r, http.MethodPatch,
		"/v1/network/"+url.PathEscape(r.PathValue("edge_id")), body, returnTo(r, "/network"))
}

func (s *server) handleNetworkRemove(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	s.proxyAndRedirect(w, r, http.MethodDelete,
		"/v1/network/"+url.PathEscape(r.PathValue("edge_id")), nil, returnTo(r, "/network"))
}

type MessagesPage struct {
	basePage
	EdgeID   string
	Messages []map[string]any
	Error    string
}

func (s *server) handleNetworkMessages(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	edgeID := r.PathValue("edge_id")
	page := MessagesPage{
		basePage: basePage{Title: "Messages", Me: sess, Section: "network"},
		EdgeID:   edgeID,
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/network/"+url.PathEscape(edgeID)+"/messages"); err == nil {
		page.Messages = listFromMap(resp, "messages")
	} else {
		page.Error = "messages fetch failed: " + err.Error()
	}
	s.render(w, "messages.html", page)
}

func (s *server) handleNetworkMessagePost(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	edgeID := r.PathValue("edge_id")
	body, _ := json.Marshal(map[string]string{"body": r.FormValue("body")})
	s.proxyAndRedirect(w, r, http.MethodPost,
		"/v1/network/"+url.PathEscape(edgeID)+"/messages", body,
		"/network/edges/"+url.PathEscape(edgeID)+"/messages")
}

type ProfilePage struct {
	basePage
	Profile           map[string]any
	Skills            string
	Slug              string           // workspace slug (= username) for token form actions
	Tokens            []map[string]any // PAT tab
	NewToken          string           // shown once, after token create
	Consent           map[string]any   // Data & Privacy tab
	Requests          []map[string]any // deletion requests
	ExportRequests    []map[string]any // data-portability export requests (#326)
	Identities        []map[string]any // Integration identities tab (ADR-0135)
	Carriers          []map[string]any // bound integrations to link an identity in (ADR-0135)
	ConciergeSettings map[string]any   // Concierge tab (ADR-0167)
	Tab               string           // initial tab from ?tab= query param
	Error             string
	Notice            string
	IdentityError     string // why the last change to a handle link was refused
	// OnboardingDismissed shows the "bring the welcome card back" control.
	OnboardingDismissed bool
}

func (s *server) handleProfile(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	page := ProfilePage{
		basePage:            basePage{Title: "My profile", Me: sess, Section: "profile"},
		Notice:              s.pageMessage(w, r, "notice"),
		Error:               s.pageMessage(w, r, "error"),
		IdentityError:       s.pageMessage(w, r, "identity_error"),
		Slug:                sess.Username,
		Tab:                 r.URL.Query().Get("tab"),
		NewToken:            s.takeSecret(w, &sess.NewToken),
		OnboardingDismissed: !s.showOnboarding(r.Context(), sess, r),
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/partners/"+url.PathEscape(sess.Username)+"/profile"); err == nil {
		page.Profile = resp
		page.Skills = joinSkills(resp["skills"])
	} else {
		page.Error = "profile fetch failed: " + err.Error()
	}
	// PAT tab — best-effort, empty list on failure.
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(sess.Username)+"/tokens"); err == nil {
		page.Tokens = listFromMap(resp, "tokens")
	}
	// Data & Privacy tab — best-effort.
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/me/consent"); err == nil {
		page.Consent = resp
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/partners/"+url.PathEscape(sess.Username)+"/deletion-requests"); err == nil {
		page.Requests = listFromMap(resp, "requests")
	}
	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/me/data-export"); err == nil {
		page.ExportRequests = listFromMap(resp, "requests")
	}
	// Integration identities tab (ADR-0135) — the member's linked external
	// accounts + the bound integrations they can link one in. Best-effort. Each
	// carrier option carries its adapter so the form needs no separate type field.
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/partners/"+url.PathEscape(sess.Username)+"/identity-links"); err == nil {
		page.Identities = listFromMap(resp, "identities")
		describeIdentities(r, page.Identities)
	}
	// An email address is linked in no integration.
	for _, adapter := range []string{"slack", "github", "jira"} {
		if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/partners/"+url.PathEscape(sess.Username)+"/carriers?adapter="+adapter); err == nil {
			for _, c := range listFromMap(resp, "carriers") {
				c["adapter"] = adapter
				page.Carriers = append(page.Carriers, c)
			}
		}
	}
	// Concierge tab (ADR-0167) — self-only, so no username in the path.
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/me/concierge-settings"); err == nil {
		page.ConciergeSettings = resp
	}
	s.render(w, "profile.html", page)
}

func (s *server) handleProfileUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	skills := []string{}
	for _, sk := range strings.Split(r.FormValue("skills"), ",") {
		if t := strings.TrimSpace(sk); t != "" {
			skills = append(skills, t)
		}
	}
	// Update contractor profile fields (availability, skills, contact, bio).
	body, _ := json.Marshal(map[string]any{
		"availability": r.FormValue("availability"),
		"skills":       skills,
		"contact":      r.FormValue("contact"),
		"bio":          r.FormValue("bio"),
	})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPut,
		"/v1/partners/"+url.PathEscape(sess.Username)+"/profile", body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if status != http.StatusOK {
		http.Error(w, strings.TrimSpace(string(resp)), status)
		return
	}
	// FR69: also PATCH display_name + visibility (separate table, separate endpoint).
	displayName := strings.TrimSpace(r.FormValue("display_name"))
	vis := r.FormValue("profile_visibility")
	if displayName != "" || vis != "" {
		patchBody, _ := json.Marshal(map[string]any{
			"display_name":       displayName,
			"profile_visibility": vis,
		})
		if _, _, err := s.registryCall(r.Context(), sess, http.MethodPatch,
			"/v1/partners/"+url.PathEscape(sess.Username), patchBody); err != nil {
			// Best-effort: the profile fields already saved; a failed
			// PATCH shouldn't block the redirect, but log it.
			s.logger.Warn("display_name/profile_visibility patch failed", "user", sess.Username, "err", err)
		}
	}
	http.Redirect(w, r, "/profile?notice=saved", http.StatusSeeOther)
}

// joinSkills renders a JSON skills array (from the registry) as a comma list
// for the edit field.
func joinSkills(v any) string {
	arr, ok := v.([]any)
	if !ok {
		return ""
	}
	parts := make([]string, 0, len(arr))
	for _, s := range arr {
		if str, ok := s.(string); ok {
			parts = append(parts, str)
		}
	}
	return strings.Join(parts, ", ")
}

// proxyAndRedirect forwards a body-carrying registry call and 303-redirects on
// success, or surfaces the upstream status/error. The shared shape for every
// contractor-network form post (web is a proxy — ADR-0023).
func (s *server) proxyAndRedirect(w http.ResponseWriter, r *http.Request, method, path string, body []byte, redirectTo string) {
	sess := sessionFrom(r.Context())
	resp, status, err := s.registryCall(r.Context(), sess, method, path, body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if status != http.StatusOK {
		http.Error(w, strings.TrimSpace(string(resp)), status)
		return
	}
	http.Redirect(w, r, redirectTo, http.StatusSeeOther)
}
