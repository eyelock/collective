// Consent management web handlers (FR75, ADR-0056).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// ConsentPage is the data for the /consent page.
type ConsentPage struct {
	basePage
	Consent map[string]any
	Notice  string
	Error   string
}

// GET /consent
func (s *server) handleConsent(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	page := ConsentPage{
		basePage: basePage{Title: "Data & consent", Me: sess, Section: "consent"},
	}
	resp, err := s.registryGetJSON(r.Context(), sess,
		"/v1/me/consent")
	if err != nil {
		page.Error = "consent fetch failed: " + err.Error()
		s.render(w, "consent.html", page)
		return
	}
	page.Consent = resp
	page.Notice = r.URL.Query().Get("flash")
	s.render(w, "consent.html", page)
}

// POST /consent
func (s *server) handleConsentUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()

	type pref struct {
		Basis   string `json:"basis"`
		Granted bool   `json:"granted"`
	}
	bases := []string{"analytics", "training"}
	prefs := make([]pref, 0, len(bases))
	for _, b := range bases {
		granted := r.FormValue("basis_"+b) == "on"
		prefs = append(prefs, pref{Basis: b, Granted: granted})
	}

	body, _ := json.Marshal(map[string]any{"preferences": prefs})
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPut,
		"/v1/me/consent", body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if status != http.StatusOK {
		http.Error(w, fmt.Sprintf("consent update failed (status %d)", status), status)
		return
	}
	back := strings.TrimSpace(r.FormValue("back"))
	if !isLocalURL(back) {
		back = "/consent?flash=" + url.QueryEscape("Preferences saved.")
	} else {
		if strings.Contains(back, "?") {
			back += "&notice=" + url.QueryEscape("Preferences saved.")
		} else {
			back += "?notice=" + url.QueryEscape("Preferences saved.")
		}
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// consentBases returns the opt-out-able processing_bases from a consent map,
// skipping the mandatory service_delivery entry. Used by the template helper.
func consentBases(consent map[string]any) []map[string]any {
	raw, _ := consent["processing_bases"].([]any)
	var out []map[string]any
	for _, v := range raw {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if mandatory, _ := m["mandatory"].(bool); mandatory {
			continue
		}
		out = append(out, m)
	}
	return out
}

// consentMandatory returns the mandatory (service_delivery) processing_bases entry.
func consentMandatory(consent map[string]any) []map[string]any {
	raw, _ := consent["processing_bases"].([]any)
	var out []map[string]any
	for _, v := range raw {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if mandatory, _ := m["mandatory"].(bool); mandatory {
			out = append(out, m)
		}
	}
	return out
}

// fmtBasis converts a snake_case basis name to a readable label.
func fmtBasis(s string) string {
	return cases.Title(language.Und).String(strings.ReplaceAll(s, "_", " "))
}
