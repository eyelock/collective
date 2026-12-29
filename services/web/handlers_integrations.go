// Shared helpers for the credential/binding web layer (ADR-0097, ADR-0180).
// The legacy Integrations tab (Workspace settings + Collective admin Comms)
// was retired once the Spines page's Credentials tab (handlers_spines.go)
// took over create/edit/delete/validate for the same unified /v1/integrations
// resource — these three helpers are what's left, still shared by the
// Credentials tab and the forum/ticket binding pickers.
package main

import (
	"net/http"
	"sort"
	"strings"
)

// credFormKeys is every credential field an adapter add/edit form can carry
// (s3 per ADR-0079 brings the bucket coords). Secrets are write-only — never
// re-displayed once saved; the gateway's edit merge keeps blank fields.
var credFormKeys = []string{
	"bot_token", "signing_secret", "token", "webhook_secret", "org", "api_base", "site_url", "account_email",
	"endpoint_url", "access_key", "secret_key", "bucket", "prefix", "region",
	"smtp_host", "smtp_port", "smtp_security", "smtp_username", "smtp_password",
	"from_address", "from_name", "reply_to", "tls_skip_verify",
	"inbound_mode", "imap_host", "imap_port", "imap_username", "imap_password",
	"api_key",         // LLM BYOK keys (ADR-0119) — anthropic / openai
	"feed_url",        // ical (ADR-0162 §6) — the secret calendar URL itself
	"caldav_url",      // caldav — the calendar collection's URL (not secret)
	"caldav_username", // caldav — account username (not secret)
	"app_password",    // caldav — app-specific password (secret)
}

// credsFromForm collects the non-empty credential fields of an add/edit form.
// The add form renders an input PER KIND for shared names (token, org — and
// hidden divs still submit), so take each name's first NON-EMPTY value:
// FormValue's first-value rule returned a hidden twin's empty string and
// silently dropped the typed credential for every kind whose div renders
// after another that shares the field name.
func credsFromForm(r *http.Request) map[string]string {
	creds := map[string]string{}
	for _, key := range credFormKeys {
		for _, v := range r.PostForm[key] {
			if v = strings.TrimSpace(v); v != "" {
				creds[key] = v
				break
			}
		}
	}
	return creds
}

// filterByOwnerScope keeps the rows of one owner scope — each page shows its
// own scope of the unified list (rows carry owner_scope per ADR-0097).
func filterByOwnerScope(ints []map[string]any, scope string) []map[string]any {
	out := make([]map[string]any, 0, len(ints))
	for _, in := range ints {
		if s, _ := in["owner_scope"].(string); s == scope {
			out = append(out, in)
		}
	}
	return out
}

// sortIntegrationsForDisplay orders instances by kind, then display name —
// the Credentials list groups visually on each kind change.
func sortIntegrationsForDisplay(ints []map[string]any) {
	key := func(m map[string]any) (string, string) {
		a, _ := m["kind"].(string)
		n, _ := m["display_name"].(string)
		return a, n
	}
	sort.SliceStable(ints, func(i, j int) bool {
		ai, ni := key(ints[i])
		aj, nj := key(ints[j])
		if ai != aj {
			return ai < aj
		}
		return ni < nj
	})
}
