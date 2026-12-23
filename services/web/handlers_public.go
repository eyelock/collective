// FR71 — public collective profile page (unauthenticated).
// Proxies GET /v1/public/collective from the registry and renders a
// standalone showcase page (no base.html nav/auth required).
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/eyelock/collective/libs/svcclient"
)

// PublicProfilePage is the template data for /public.
type PublicProfilePage struct {
	CollectiveName string
	Tagline        string
	Agents         []map[string]any
	Error          string
	// FR72/ADR-0069 — invite activation. When InviteToken is set (the visitor
	// arrived via /public?invite=<token>), the showcase also renders an
	// "Accept & activate" panel where the invitee names themselves.
	InviteToken   string
	ActivateError string
}

// activateErrMsg maps the ?err= codes set by handlePublicActivate's PRG
// redirects to a human message shown in the activation panel.
func activateErrMsg(code string) string {
	switch code {
	case "invalid":
		return "This invitation is no longer valid — it may have been used, revoked, or expired."
	case "notfound":
		return "We couldn't find this invitation. The link may be incomplete — open the full invite link (it's long), or ask whoever invited you to send a fresh one."
	case "server":
		return "Something on our end stopped your account from being created — this isn't a problem with your link. Please try again in a minute, and tell whoever invited you if it keeps happening."
	case "taken":
		return "That username or email is already in use in this collective. Try another."
	case "username":
		return "Enter a username using lowercase letters, digits, _ or -."
	case "password":
		return "Choose a password of at least 8 characters."
	case "password_mismatch":
		return "The two passwords don't match. Please re-enter them."
	case "unreachable":
		return "Could not reach the collective. Please try again."
	default:
		return ""
	}
}

// handlePublicCollectivePage — GET /public.
// Unauthenticated: reads the registry public profile endpoint and renders a
// standalone branded showcase of the collective's public capabilities.
func (s *server) handlePublicCollectivePage(w http.ResponseWriter, r *http.Request) {
	// The collective is the request host's, resolved by resolveCollective — never a
	// client-supplied ?collective_id, which would let a visitor view another tenant
	// on this host (the c0-on-c1 host-leak family, #216/#274). Web resolves the slug
	// and passes it on; the registry's own default would otherwise serve c0.
	slug := ""
	if cfg := collectiveCfgFrom(r.Context()); cfg != nil {
		slug = cfg.Slug
	}
	regPath := "/v1/public/collective"
	if slug != "" {
		regPath += "?" + url.QueryEscape("collective_id") + "=" + url.QueryEscape(slug)
	}
	// Anonymous call — the registry endpoint is public (no bearer needed).
	body, status, err := s.registry.Call(r.Context(), http.MethodGet, regPath, nil, svcclient.Identity{})
	if err != nil {
		s.renderPublic(w, PublicProfilePage{Error: "Could not reach the collective. Please try again later."})
		return
	}
	if status == http.StatusNotFound {
		s.renderPublic(w, PublicProfilePage{Error: "This collective does not have a public profile."})
		return
	}
	if status != http.StatusOK {
		s.renderPublic(w, PublicProfilePage{Error: "Unexpected error loading profile."})
		return
	}
	var resp struct {
		Name    string           `json:"name"`
		Tagline string           `json:"tagline"`
		Agents  []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		s.renderPublic(w, PublicProfilePage{Error: "Unexpected response from server."})
		return
	}
	s.renderPublic(w, PublicProfilePage{
		CollectiveName: resp.Name,
		Tagline:        resp.Tagline,
		Agents:         resp.Agents,
		InviteToken:    r.URL.Query().Get("invite"),
		ActivateError:  activateErrMsg(r.URL.Query().Get("err")),
	})
}

// handlePublicActivate — POST /public/activate. Anonymous: the invite token is
// the credential (ADR-0045). The invitee supplies their own username + display
// name (ADR-0069). On success the gateway mints a member session token, which
// becomes the web session, and the new member is logged in. On failure we PRG
// back to /public?invite=<token>&err=<code> so the showcase shows the reason.
func (s *server) handlePublicActivate(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	token := strings.TrimSpace(r.FormValue("invite"))
	username := strings.TrimSpace(r.FormValue("username"))
	display := strings.TrimSpace(r.FormValue("display_name"))
	password := r.FormValue("password")
	confirm := r.FormValue("password_confirm")
	back := "/public?invite=" + url.QueryEscape(token)
	if token == "" {
		http.Redirect(w, r, "/public?err=invalid", http.StatusSeeOther)
		return
	}
	if username == "" {
		http.Redirect(w, r, back+"&err=username", http.StatusSeeOther)
		return
	}
	// Password sets up the real Keycloak login (ADR-0120) — required, confirmed,
	// min 8. Activation creates the account; the invitee then signs in normally.
	if len(password) < 8 {
		http.Redirect(w, r, back+"&err=password", http.StatusSeeOther)
		return
	}
	if password != confirm {
		http.Redirect(w, r, back+"&err=password_mismatch", http.StatusSeeOther)
		return
	}
	body, _ := json.Marshal(map[string]string{
		"token":        token,
		"username":     username,
		"display_name": display,
		"password":     password,
	})
	resp, status, err := s.gateway.Call(r.Context(), http.MethodPost, "/v1/invitations/accept", body, svcclient.Identity{})
	if err != nil {
		http.Redirect(w, r, back+"&err=unreachable", http.StatusSeeOther)
		return
	}
	if status == http.StatusConflict {
		// 409 is the only genuinely "can't be accepted" case — used / revoked /
		// expired, or a username/email already in this collective. The gateway
		// splits the taken-vs-spent halves via its reason text.
		code := "invalid"
		if l := strings.ToLower(string(resp)); strings.Contains(l, "username") || strings.Contains(l, "email") || strings.Contains(l, "use") {
			code = "taken"
		}
		http.Redirect(w, r, back+"&err="+code, http.StatusSeeOther)
		return
	}
	if status == http.StatusBadRequest {
		http.Redirect(w, r, back+"&err=username", http.StatusSeeOther)
		return
	}
	if status == http.StatusNotFound {
		// No matching invitation — almost always a truncated/altered link, not a
		// spent one. Don't report it as expired (sends the invitee chasing a ghost).
		http.Redirect(w, r, back+"&err=notfound", http.StatusSeeOther)
		return
	}
	if status != http.StatusOK {
		// 5xx (provisioning unavailable / Keycloak create / accept failed). The
		// invite itself is still valid, so never report it as used or expired —
		// that flattening is what hid a backend outage behind "no longer valid".
		http.Redirect(w, r, back+"&err=server", http.StatusSeeOther)
		return
	}
	// The account now exists in Keycloak (ADR-0120) — no member session here.
	// Send the invitee to sign in with the credentials they just set; a normal
	// OIDC login follows, and the tier-aware home routes them correctly.
	http.Redirect(w, r, "/login?notice=activated", http.StatusSeeOther)
}

// renderPublic renders the standalone public_profile.html template directly —
// it does not use base.html so it has no nav or auth chrome.
func (s *server) renderPublic(w http.ResponseWriter, data PublicProfilePage) {
	tpl, ok := s.templates["public_profile.html"]
	if !ok {
		s.logger.Error("public_profile.html template not found")
		http.Error(w, "template not found", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if data.Error != "" {
		w.WriteHeader(http.StatusNotFound)
	}
	if err := tpl.ExecuteTemplate(w, "public_profile.html", data); err != nil {
		s.logger.Error("public_profile.html execute failed", "err", err)
	}
}
