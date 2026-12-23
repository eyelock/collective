// About — version, commit SHA, deployment URLs, and live service health
// (ADR-0174, #555) for user and operator diagnostics.
//
//	GET /about — requires a session (wrapped in requireAuth; anon → /login)
//	GET /about/status — HTMX fragment, polled by /about (ADR-0174 §4)
package main

import (
	"encoding/json"
	"net/http"

	"github.com/eyelock/collective/libs/svcclient"
)

type AboutPage struct {
	basePage
	Version    string
	Commit     string
	Branch     string
	WebURL     string // this collective's public base (per-collective host)
	GatewayURL string // public URL; empty if GATEWAY_PUBLIC_URL not set
	// Populated when the session belongs to a Collective admin. RegistryURL,
	// ConciergeURL, and SecurityScannerURL are the internal mesh addresses of
	// shared single-instance services — not per-collective.
	IsAdmin            bool
	RegistryURL        string
	ConciergeURL       string
	SecurityScannerURL string
	IssuerURL          string // this collective's realm issuer (per-collective)
}

func (s *server) handleAbout(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	// Per-collective host/issuer — a c1 admin must see c1's URLs, not the primary
	// (c0) host baked into the scalar fields (the recurring #216/#274 host leak).
	page := AboutPage{
		basePage:   basePage{Title: "About", Me: sess, Section: "about"},
		Version:    s.version,
		Commit:     s.commit,
		Branch:     s.branch,
		WebURL:     s.publicBaseFor(r),
		GatewayURL: s.gatewayBaseFor(r),
	}
	if sess != nil && sess.IsCollectiveAdmin {
		page.IsAdmin = true
		page.RegistryURL = s.registryURL // shared infra, internal mesh address
		page.ConciergeURL = s.conciergeURL
		page.SecurityScannerURL = s.securityScannerURL
		page.IssuerURL = s.issuerFor(r)
	}
	s.render(w, "about.html", page)
}

// aboutStatusRow is the admin-detail shape the gateway's GET /v1/status
// returns for a collective:admin caller (ADR-0174). Kept local rather than a
// shared lib type since web only ever reads it, never constructs one.
type aboutStatusRow struct {
	Service    string `json:"service"`
	Status     string `json:"status"`
	Reachable  bool   `json:"reachable"`
	HTTPStatus int    `json:"http_status"`
	LatencyMS  int64  `json:"latency_ms"`
	Error      string `json:"error"`
}

// AboutStatusFragment is the data handed to partials/about_status.html.
// Exactly one of AnonRows/AdminRows is populated, matching whichever shape
// the gateway returned for this caller's tier — the fragment never decides
// the tier itself, it only renders whichever shape arrived (ADR-0174 §1: the
// gateway is the single source of truth for both tiers).
type AboutStatusFragment struct {
	OK        bool // overall — every service read OK/reachable
	Unknown   bool // the gateway call itself failed; render a neutral state, not a false "Bad"
	IsAdmin   bool
	AnonRows  []anonStatusRow
	AdminRows []aboutStatusRow
}

type anonStatusRow struct {
	Service string
	OK      bool
}

// keyServiceOrder mirrors the gateway's fixed check order (ADR-0174 §2) so
// the anonymous fragment renders services in the same, stable order the
// issue lists them in — encoding/json's map iteration is unordered, so this
// is the seam that pins it back down for display.
var keyServiceOrder = []string{
	"registry", "meter", "notifier", "concierge", "collective-mcp",
	"web", "security-scanner", "postgres", "keycloak",
}

// handleAboutStatus serves the polled fragment (hx-trigger="load, every 30s"
// on /about, ADR-0174 §4). Forwards the caller's own bearer token (if any) —
// the gateway alone decides anonymous vs. admin tier; web never re-derives
// that decision locally.
func (s *server) handleAboutStatus(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := svcclient.Identity{}
	isAdmin := false
	if sess != nil {
		id.Bearer = sess.AccessToken
		isAdmin = sess.IsCollectiveAdmin
	}

	body, status, err := s.gateway.Call(r.Context(), http.MethodGet, "/v1/status", nil, id)
	if err != nil || status != http.StatusOK {
		s.renderFragment(w, "about_status", AboutStatusFragment{Unknown: true, IsAdmin: isAdmin})
		return
	}

	frag := AboutStatusFragment{IsAdmin: isAdmin, OK: true}
	// sess.IsCollectiveAdmin is a login-time display hint; the gateway
	// re-derives admin per request and alone picks the response shape. If they
	// disagree (e.g. permission revoked mid-session) the decode below fails and
	// we render Unknown — intentional belt-and-suspenders; don't "fix" it by
	// trusting the local flag and skipping the shape check.
	if isAdmin {
		var rows []aboutStatusRow
		if err := json.Unmarshal(body, &rows); err != nil {
			s.renderFragment(w, "about_status", AboutStatusFragment{Unknown: true, IsAdmin: isAdmin})
			return
		}
		frag.AdminRows = rows
		for _, row := range rows {
			if !row.Reachable {
				frag.OK = false
			}
		}
	} else {
		var m map[string]string
		if err := json.Unmarshal(body, &m); err != nil {
			s.renderFragment(w, "about_status", AboutStatusFragment{Unknown: true, IsAdmin: isAdmin})
			return
		}
		for _, name := range keyServiceOrder {
			v, present := m[name]
			ok := present && v == "OK"
			if !ok {
				frag.OK = false
			}
			frag.AnonRows = append(frag.AnonRows, anonStatusRow{Service: name, OK: ok})
		}
	}
	s.renderFragment(w, "about_status", frag)
}
