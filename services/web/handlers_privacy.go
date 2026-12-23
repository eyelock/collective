// Privacy / data management — FR76 (deletion) + #326 (portability export),
// ADR-0057.
//
// The standalone /privacy page (deletion-only) and the profile's Data &
// Privacy tab (deletion + consent + data-held summary) used to duplicate the
// same deletion action, which was confusing (#330). /privacy now just
// redirects into the superset tab, which also carries the data-export UI
// added here; it's kept as a route (not removed) so old bookmarks and the
// footer's historical link don't 404.
//
//	GET  /privacy — redirects to /profile#data
//	POST /privacy/deletion-requests — submit a deletion request
//	POST /privacy/data-export — queue a data export (#326)
//	GET  /privacy/data-export/{token}/download — download a completed export
package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func (s *server) handlePrivacy(w http.ResponseWriter, r *http.Request) {
	target := "/profile?tab=data"
	if r.URL.RawQuery != "" {
		target += "&" + r.URL.RawQuery
	}
	http.Redirect(w, r, localPathOr(target+"#data", "/profile?tab=data#data"), http.StatusFound)
}

// handlePrivacyDataExport queues a data-portability export job (#326). The
// gateway derives the owner from the bearer token — this handler never sends
// a partner id of its own.
func (s *server) handlePrivacyDataExport(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/me/data-export", nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if status != http.StatusAccepted && status != http.StatusOK {
		http.Error(w, "data export request failed", status)
		return
	}
	notice := "Data export requested. You'll be notified when it's ready to download."
	back := strings.TrimSpace(r.FormValue("back"))
	if !isLocalURL(back) {
		back = "/profile?tab=data&notice=" + url.QueryEscape(notice)
	} else if strings.Contains(back, "?") {
		back += "&notice=" + url.QueryEscape(notice)
	} else {
		back += "?notice=" + url.QueryEscape(notice)
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// handlePrivacyDataExportDownload streams a completed export archive. Passes
// the opaque token straight through to the gateway, which re-verifies
// ownership against the bearer token on every request — this handler adds no
// trust of its own beyond forwarding the session's bearer.
func (s *server) handlePrivacyDataExportDownload(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	token := r.PathValue("token")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet,
		"/v1/me/data-export/"+url.PathEscape(token)+"/download", nil)
	if err != nil {
		http.Error(w, "gateway unreachable: "+err.Error(), http.StatusBadGateway)
		return
	}
	if status != http.StatusOK {
		http.Error(w, "export not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "collective-data-export.zip"))
	_, _ = w.Write(body)
}

func (s *server) handlePrivacyDeletionRequest(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	body := []byte(`{"scope":"interaction_history"}`)
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/partners/"+url.PathEscape(sess.Username)+"/deletion-requests", body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	// Registry returns 202 Accepted for a queued deletion request.
	if status != http.StatusAccepted && status != http.StatusOK {
		http.Error(w, "deletion request failed", status)
		return
	}
	notice := "Deletion request submitted. Your interaction history will be erased within minutes."
	back := strings.TrimSpace(r.FormValue("back"))
	if !isLocalURL(back) {
		back = "/profile?tab=data&notice=" + url.QueryEscape(notice)
	} else {
		if strings.Contains(back, "?") {
			back += "&notice=" + url.QueryEscape(notice)
		} else {
			back += "?notice=" + url.QueryEscape(notice)
		}
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
