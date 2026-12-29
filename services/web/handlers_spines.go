// handlers_spines.go — the Spines page (ADR-0180 S3): a Credentials tab that
// replaces the credential-management half of the old Integrations tab, plus
// one placeholder tab per spine (Discuss/Tasks/Store/Schedule — their binding
// UI ships in a later slice of the same workstream, issue #754). One shared
// partial (partials/spines.html) serves both the workspace page and the
// admin console's Spines group, matching the ADR-0092 discipline the old
// Integrations tab already follows: only copy/endpoint values differ per
// caller, never the markup.
package main

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// spineValidationRow is one spine's verdict, ready to render.
type spineValidationRow struct {
	Spine  string
	OK     bool
	Detail string
}

// validateResultHTML renders the /validate response as a small inline list —
// one pass/fail badge per spine — or a single error line when the request
// itself failed (results is nil, errMsg carries the reason). Same
// col-test-ok/col-test-fail classes the legacy Test button uses, so both
// read identically at a glance.
func validateResultHTML(results []spineValidationRow, errMsg string) string {
	if errMsg != "" {
		return `<span class="col-test-fail">` + html.EscapeString(errMsg) + `</span>`
	}
	var b strings.Builder
	for i, r := range results {
		if i > 0 {
			b.WriteString(" · ")
		}
		cls := "col-test-fail"
		if r.OK {
			cls = "col-test-ok"
		}
		detail := r.Detail
		if detail == "" {
			detail = "rejected"
		}
		b.WriteString(`<span class="` + cls + `">` + html.EscapeString(spineLabel(r.Spine)) + ": " + html.EscapeString(detail) + `</span>`)
	}
	return b.String()
}

// ---- GET /workspace/spines ------------------------------------------------------

func (s *server) handleSpinesWorkspace(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := SpinesPage{
		basePage: basePage{Title: "Spines", Me: sess, Section: "spines"},
		Slug:     slug,
		FlashErr: s.pageMessage(w, r, "err"),
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)); err == nil {
		if id, _ := resp["workspace_id"].(string); id != "" {
			page.WorkspaceID = id
		}
	} else {
		page.Error = "workspace fetch failed: " + err.Error()
		s.render(w, "spines.html", page)
		return
	}
	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/integrations"); err == nil {
		page.Integrations = filterByOwnerScope(listFromMap(resp, "integrations"), "partner")
		sortIntegrationsForDisplay(page.Integrations)
		// Discuss/Tasks/Schedule tabs' read-only "which of your credentials can
		// back this" view (ADR-0180 S4) — same rows, filtered by spine.
		page.DiscussCredentials = filterBySpine(page.Integrations, "discuss")
		page.TasksCredentials = filterBySpine(page.Integrations, "tasks")
		page.ScheduleCredentials = filterBySpine(page.Integrations, "schedule")
	} else if page.Error == "" {
		page.Error = "Could not load credentials: " + err.Error()
	}
	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/integration-kinds"); err == nil {
		page.KindOptions = listFromMap(resp, "kinds")
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/stores"); err == nil {
		page.Stores = listFromMap(resp, "stores")
	}
	// Store tab's create-form pickers (ADR-0180 S4) — strictly filtered to
	// (kind, Store-enabled), unlike the legacy stores.html pickers which only
	// checked the adapter-type prefix.
	page.StoreGithubIntegrations = s.integrationOptionsForSpine(r.Context(), sess, "github", "store")
	page.StoreIntegrationRepos = s.githubRepoOptions(r.Context(), sess, page.StoreGithubIntegrations)
	page.StoreS3Integrations = s.integrationOptionsForSpine(r.Context(), sess, "s3", "store")
	s.render(w, "spines.html", page)
}

// handleSpinesStoresRedirect replaces the old standalone Stores page in nav —
// the Store spine's read-only listing now lives on the Spines page's Store
// tab. Deep links to a specific store (/workspace/stores/{id}, rename,
// delete, items) are untouched; only the bare list route redirects.
func (s *server) handleSpinesStoresRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/workspace/spines#store", http.StatusMovedPermanently)
}

// ---- credential mutation handlers (shared by both scopes) ----------------------

// credentialEnabledSpines collects the "enabled_spines" checkbox/hidden-field
// values from a submitted form — the multi-spine kinds render checkboxes, the
// single-spine kinds a fixed hidden input, so this is always present for any
// kind that backs a spine at all (absent only for non-spine kinds like email/
// BYOK, which submit none — an intentional empty set, not "leave unchanged").
func credentialEnabledSpines(r *http.Request) []string {
	return r.Form["enabled_spines"]
}

// handleCredentialCreatePartner registers a partner-owned credential.
func (s *server) handleCredentialCreatePartner(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]any{
		"kind":           strings.TrimSpace(r.FormValue("kind")),
		"display_name":   strings.TrimSpace(r.FormValue("display_name")),
		"workspace_id":   strings.TrimSpace(r.FormValue("workspace_id")),
		"credentials":    credsFromForm(r),
		"enabled_spines": credentialEnabledSpines(r),
	})
	_, status, err := s.gatewayCall(r.Context(), sess, "POST", "/v1/integrations", body)
	switch {
	case err != nil:
		http.Redirect(w, r, "/workspace/spines?err=credential_unreachable#credentials", http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/workspace/spines?err=credential_failed#credentials", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/workspace/spines?flash=credential_saved#credentials", http.StatusSeeOther)
	}
}

// handleCredentialCreateAdmin registers a collective-owned credential.
func (s *server) handleCredentialCreateAdmin(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]any{
		"owner_scope":    "collective",
		"kind":           strings.TrimSpace(r.FormValue("kind")),
		"display_name":   strings.TrimSpace(r.FormValue("display_name")),
		"credentials":    credsFromForm(r),
		"enabled_spines": credentialEnabledSpines(r),
	})
	_, status, err := s.gatewayCall(r.Context(), sess, "POST", "/v1/integrations", body)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=credential_unreachable&tab=credentials", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=credential_forbidden&tab=credentials", http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/admin?err=credential_failed&tab=credentials", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=credential_saved&tab=credentials", http.StatusSeeOther)
	}
}

// patchCredential is the shared PATCH core for both scopes: the gateway
// authorizes per-row (owner_scope), so one function serves both edit routes,
// same pattern as the legacy Integrations tab's patchIntegration. Unlike that
// one, this also forwards enabled_spines — a non-nil (including empty) form
// value replaces the row's capability set, validated against the row's kind
// ceiling gateway-side.
func (s *server) patchCredential(r *http.Request, id string) (status int, reason string, err error) {
	sess := sessionFrom(r.Context())
	body, _ := json.Marshal(map[string]any{
		"display_name":   strings.TrimSpace(r.FormValue("display_name")),
		"credentials":    credsFromForm(r),
		"enabled_spines": credentialEnabledSpines(r),
	})
	resp, status, err := s.gatewayCall(r.Context(), sess, http.MethodPatch,
		"/v1/integrations/"+url.PathEscape(id), body)
	// A rejected value comes with a reason the member can act on.
	var out struct {
		Reason string `json:"reason"`
	}
	if status == http.StatusBadRequest && json.Unmarshal(resp, &out) == nil {
		reason = out.Reason
	}
	return status, reason, err
}

func (s *server) handleCredentialEditPartner(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	status, reason, err := s.patchCredential(r, id)
	switch {
	case err != nil:
		http.Redirect(w, r, "/workspace/spines?err=credential_unreachable#credentials", http.StatusSeeOther)
	case reason != "":
		http.Redirect(w, r, s.messageURL(w, r, "/workspace/spines#credentials", "err", reason), http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/workspace/spines?err=credential_failed#credentials", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/workspace/spines?flash=credential_updated#credentials", http.StatusSeeOther)
	}
}

func (s *server) handleCredentialEditAdmin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	status, reason, err := s.patchCredential(r, id)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=credential_unreachable&tab=credentials", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=credential_forbidden&tab=credentials", http.StatusSeeOther)
	case reason != "":
		http.Redirect(w, r, s.messageURL(w, r, "/admin?tab=credentials", "err", reason), http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/admin?err=credential_failed&tab=credentials", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=credential_updated&tab=credentials", http.StatusSeeOther)
	}
}

func (s *server) handleCredentialDeletePartner(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodDelete, "/v1/integrations/"+url.PathEscape(id), nil)
	switch {
	case err != nil:
		http.Redirect(w, r, "/workspace/spines?err=credential_unreachable#credentials", http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/workspace/spines?err=credential_failed#credentials", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/workspace/spines?flash=credential_removed#credentials", http.StatusSeeOther)
	}
}

func (s *server) handleCredentialDeleteAdmin(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodDelete, "/v1/integrations/"+url.PathEscape(id), nil)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=credential_unreachable&tab=credentials", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=credential_forbidden&tab=credentials", http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/admin?err=credential_failed&tab=credentials", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=credential_removed&tab=credentials", http.StatusSeeOther)
	}
}

// handleCredentialSetNotificationSender designates a collective-owned email
// credential as the platform's outbound notification sender (ADR-0102 §6).
// Admin-only — the gateway rejects a non-collective or non-email row.
func (s *server) handleCredentialSetNotificationSender(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/integrations/"+url.PathEscape(id)+"/set-notification-sender", nil)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=credential_unreachable&tab=credentials", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=credential_forbidden&tab=credentials", http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/admin?err=credential_failed&tab=credentials", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=credential_sender_set&tab=credentials", http.StatusSeeOther)
	}
}

// handleCredentialValidate asks the gateway to probe the credential once per
// enabled spine and renders the per-spine verdicts as an htmx-swapped inline
// fragment — never a redirect, so the caller keeps their place on the page.
// Shared by both scopes: the gateway authorizes per row.
func (s *server) handleCredentialValidate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/integrations/"+url.PathEscape(id)+"/validate", nil)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	switch {
	case err != nil:
		_, _ = fmt.Fprint(w, validateResultHTML(nil, "Gateway unreachable — couldn't validate."))
		return
	case status == http.StatusForbidden:
		_, _ = fmt.Fprint(w, validateResultHTML(nil, "Validating this credential requires Collective Admin."))
		return
	case status == http.StatusNotFound:
		_, _ = fmt.Fprint(w, validateResultHTML(nil, "Credential not found — save it first."))
		return
	case status != http.StatusOK:
		_, _ = fmt.Fprint(w, validateResultHTML(nil, "Validation failed."))
		return
	}

	var out struct {
		Results []struct {
			Spine          string `json:"spine"`
			Status         string `json:"status"`
			Detail         string `json:"detail"`
			ContainerCount *int   `json:"container_count"`
		} `json:"results"`
	}
	_ = json.Unmarshal(body, &out)
	if len(out.Results) == 0 {
		_, _ = fmt.Fprint(w, validateResultHTML(nil, "This credential isn't enabled for any spine yet."))
		return
	}
	results := make([]spineValidationRow, 0, len(out.Results))
	for _, r := range out.Results {
		detail := r.Detail
		if detail == "" && r.ContainerCount != nil {
			detail = fmt.Sprintf("%d container(s) visible.", *r.ContainerCount)
		}
		results = append(results, spineValidationRow{Spine: r.Spine, OK: r.Status == "ok", Detail: detail})
	}
	_, _ = fmt.Fprint(w, validateResultHTML(results, ""))
}
