// handlers_channels.go — notification routing UI (ADR-0122). Two surfaces under
// workspace settings:
//
//   - Delivery (outbound): delivery routes = adapter + carrier integration +
//     address. Proxies the registry's /v1/partners/{username}/delivery-routes.
//   - Identity (inbound): identity links = adapter + address. Proxies the
//     registry's /v1/partners/{username}/identity-links, and the gateway's
//     /v1/identity-links/{id}/proof to prove one.
//
// All routes proxy to the registry; only the calling Partner's own rows are
// visible. No UUIDs reach the user — a carrier is chosen by name (its <option>
// value encodes "adapter:integration_id" so no separate adapter field or
// client-side lookup is needed).
package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func (s *server) handleAddRoute(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	adapter, carrierID, _ := strings.Cut(strings.TrimSpace(r.FormValue("carrier")), ":")
	body, _ := json.Marshal(map[string]string{
		"adapter":    adapter,
		"carrier_id": carrierID,
		"address":    strings.TrimSpace(r.FormValue("address")),
	})
	_, _, _ = s.registryCall(r.Context(), sess, "POST",
		"/v1/partners/"+url.PathEscape(sess.Username)+"/delivery-routes", body)
	http.Redirect(w, r, "/workspace/settings?tab=delivery", http.StatusSeeOther)
}

func (s *server) handleDeleteRoute(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_, _, _ = s.registryCall(r.Context(), sess, "DELETE",
		"/v1/delivery-routes/"+url.PathEscape(r.PathValue("route_id")), nil)
	http.Redirect(w, r, "/workspace/settings?tab=delivery", http.StatusSeeOther)
}

func (s *server) handleTestRoute(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_, _, _ = s.registryCall(r.Context(), sess, "POST",
		"/v1/delivery-routes/"+url.PathEscape(r.PathValue("route_id"))+"/test", nil)
	http.Redirect(w, r, "/workspace/settings?tab=delivery&flash=test_queued", http.StatusSeeOther)
}

// identityTab is where a member's handle links are listed.
const identityTab = "/profile?tab=integration-identities"

// proofCookie carries the line to post for one link across the redirect, and
// across reloads until it expires. The line is not stored anywhere else.
const proofCookie = "col_proof_"

func (s *server) handleAddIdentity(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	// The "integration" option is "email", or adapter:integration_id (like a
	// delivery carrier): a Slack, GitHub or JIRA handle is tied to the
	// integration it lives in (ADR-0135).
	adapter, integrationID, _ := strings.Cut(strings.TrimSpace(r.FormValue("integration")), ":")
	body, _ := json.Marshal(map[string]string{
		"adapter":        adapter,
		"integration_id": integrationID,
		"address":        strings.TrimSpace(r.FormValue("address")),
	})
	resp, status, err := s.registryCall(r.Context(), sess, "POST",
		"/v1/partners/"+url.PathEscape(sess.Username)+"/identity-links", body)
	if err != nil || status != http.StatusOK {
		s.identityRefused(w, r, resp, err, "Couldn't link that handle.")
		return
	}
	s.identityDone(w, r, "identity_linked")
}

func (s *server) handleDeleteIdentity(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("identity_id")
	resp, status, err := s.registryCall(r.Context(), sess, "DELETE",
		"/v1/identity-links/"+url.PathEscape(id), nil)
	if err != nil || status != http.StatusOK {
		s.identityRefused(w, r, resp, err, "Couldn't remove that handle.")
		return
	}
	s.identityDone(w, r, "identity_removed")
}

// handleProveIdentity asks for a code to be sent to the handle, or for a line
// to post there.
func (s *server) handleProveIdentity(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("identity_id")
	resp, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/identity-links/"+url.PathEscape(id)+"/proof", nil)
	if err != nil || status != http.StatusOK {
		s.identityRefused(w, r, resp, err, "Couldn't start proving that handle.")
		return
	}
	var answer struct {
		Method    string    `json:"method"`
		Line      string    `json:"line"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(resp, &answer); err != nil {
		s.identityRefused(w, r, nil, err, "Couldn't start proving that handle.")
		return
	}
	if answer.Method != "comment" {
		s.identityDone(w, r, "identity_code_sent")
		return
	}
	if maxAge := int(time.Until(answer.ExpiresAt).Seconds()); maxAge > 0 {
		s.setCookie(w, r, proofCookie+id, base64.RawURLEncoding.EncodeToString([]byte(answer.Line)), maxAge)
	}
	s.identityDone(w, r, "identity_line_ready")
}

// handleConfirmIdentity takes the code that was sent to the handle.
func (s *server) handleConfirmIdentity(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]string{"code": strings.TrimSpace(r.FormValue("code"))})
	resp, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/identity-links/"+url.PathEscape(r.PathValue("identity_id"))+"/proof/confirm", body)
	if err != nil || status != http.StatusOK {
		s.identityRefused(w, r, resp, err, "Couldn't check that code.")
		return
	}
	s.identityDone(w, r, "identity_proven")
}

func (s *server) identityDone(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, identityTab+"&notice="+code, http.StatusSeeOther)
}

// identityRefused returns the member to their links with the reason the
// registry or gateway gave, or fallback when it gave none.
func (s *server) identityRefused(w http.ResponseWriter, r *http.Request, body []byte, err error, fallback string) {
	reason := fallback
	if err == nil {
		reason = sentence(aclErrorReason(body, fallback))
	}
	http.Redirect(w, r, s.messageURL(w, r, identityTab, "identity_error", reason), http.StatusSeeOther)
}

// sentence writes a service's reason as one: a capital first and a full stop.
func sentence(reason string) string {
	first, size := utf8.DecodeRuneInString(reason)
	if size == 0 {
		return reason
	}
	reason = string(unicode.ToUpper(first)) + reason[size:]
	if !strings.HasSuffix(reason, ".") {
		reason += "."
	}
	return reason
}

// describeIdentities adds what the profile page needs beyond the registry's
// row: whether an old link has to be made again, and the line waiting to be
// posted for it.
func describeIdentities(r *http.Request, identities []map[string]any) {
	for _, id := range identities {
		adapter, _ := id["adapter"].(string)
		state, _ := id["state"].(string)
		integration, _ := id["integration_id"].(string)
		id["relink"] = adapter != "email" && integration == "" && state != "proven"
		id["by_comment"] = adapter == "github" || adapter == "jira"
		identityID, _ := id["identity_id"].(string)
		if state != "waiting" || id["by_comment"] != true {
			continue
		}
		if c, err := r.Cookie(proofCookie + identityID); err == nil {
			if line, err := base64.RawURLEncoding.DecodeString(c.Value); err == nil {
				id["line"] = string(line)
			}
		}
	}
}
