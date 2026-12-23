package main

import (
	"net/http"
	"strings"
	"testing"
)

// TestHandleSettings_DeliveryTab renders the settings page with delivery routes
// + carriers populated and asserts the Delivery tab shows the route, its carrier,
// the by-name carrier choices, and the add-route form (ADR-0122). Covers the
// carrier-fan-out in handleSettings + the settings.html Delivery panel.
func TestHandleSettings_DeliveryTab(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"w1","slug":"alice"}`).
		on(http.MethodGet, "/v1/workspaces/alice/members", http.StatusOK, `{"members":[]}`).
		on(http.MethodGet, "/v1/partners/alice/delivery-routes", http.StatusOK,
			`{"routes":[{"route_id":"r1","adapter":"email","address":"alice@x.io","carrier_name":"c0 mailer","enabled":true}]}`).
		on(http.MethodGet, "/v1/partners/alice/identity-links", http.StatusOK, `{"identities":[]}`).
		on(http.MethodGet, "/v1/partners/alice/carriers", http.StatusOK,
			`{"carriers":[{"id":"i1","name":"Acme Mailer","scope":"collective"}]}`)
	gw := newFake().on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[]}`)
	s := newTestServer(t, reg, gw, nil)

	rec := run(t, s.handleSettings, ctxReq(http.MethodGet, "/workspace/settings?tab=delivery", "", map[string]string{"slug": "alice"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`aria-controls="delivery"`,            // the Delivery tab exists in the nav
		"alice@x.io",                          // the route renders
		"c0 mailer",                           // its resolved carrier name
		"Acme Mailer",                         // a carrier choice in the add-route dropdown (by name)
		`action="/workspace/delivery-routes"`, // the add-route form posts to the new endpoint
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Delivery tab missing %q", want)
		}
	}
}

// The Slack app-manifest walkthrough (request_url wired to GATEWAY_PUBLIC_URL)
// lived in the legacy Integrations add form and was retired with it — see the
// comment above TestHandleAdminLiveUpdatesSave in handlers_admin_test.go. It
// belongs on the Discuss binding "Manage" screen once that's built, alongside
// Inbound setup generally, not the Credentials tab.

// ---- delivery route + identity link handlers (ADR-0122) --------------------

func TestHandleAddRoute(t *testing.T) {
	t.Run("splits carrier value and redirects to delivery tab", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/partners/alice/delivery-routes", http.StatusOK, `{}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleAddRoute,
			ctxReq(http.MethodPost, "/workspace/delivery-routes",
				"carrier=slack:i-1&address=C12345678", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		if loc := rec.Header().Get("Location"); !strings.Contains(loc, "tab=delivery") {
			t.Errorf("Location = %q; want delivery tab", loc)
		}
	})
}

func TestHandleDeleteAndTestRoute(t *testing.T) {
	t.Run("delete redirects to delivery tab", func(t *testing.T) {
		reg := newFake().on(http.MethodDelete, "/v1/delivery-routes/r-1", http.StatusOK, `{}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleDeleteRoute,
			ctxReq(http.MethodPost, "/workspace/delivery-routes/r-1/delete", "", map[string]string{"route_id": "r-1"}))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "tab=delivery") {
			t.Errorf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
	})
	t.Run("test redirects to delivery tab with flash", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/delivery-routes/r-1/test", http.StatusOK, `{}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleTestRoute,
			ctxReq(http.MethodPost, "/workspace/delivery-routes/r-1/test", "", map[string]string{"route_id": "r-1"}))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "flash=") {
			t.Errorf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
	})
}

func TestHandleIdentityLinkHandlers(t *testing.T) {
	t.Run("add ties the identity to the chosen integration, then redirects", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/partners/alice/identity-links", http.StatusOK, `{}`)
		s := newTestServer(t, reg, nil, nil)
		// The picker posts integration=adapter:integration_id (+ address).
		rec := run(t, s.handleAddIdentity,
			ctxReq(http.MethodPost, "/workspace/identity-links", "integration=slack:i1&address=U12345678", nil))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "/profile?tab=integration-identities") {
			t.Errorf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		// The whole chain must hold: the registry call carries the adapter +
		// integration parsed from the picker (this is what was silently broken).
		var body string
		for _, req := range reg.seen {
			if req.method == http.MethodPost && strings.Contains(req.path, "/identity-links") {
				body = string(req.body)
			}
		}
		if !strings.Contains(body, `"adapter":"slack"`) || !strings.Contains(body, `"integration_id":"i1"`) || !strings.Contains(body, `"address":"U12345678"`) {
			t.Errorf("registry body = %q, want adapter+integration_id+address from the picker", body)
		}
	})
	t.Run("delete redirects to the profile Integration-identities tab", func(t *testing.T) {
		reg := newFake().on(http.MethodDelete, "/v1/identity-links/id-1", http.StatusOK, `{}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleDeleteIdentity,
			ctxReq(http.MethodPost, "/workspace/identity-links/id-1/delete", "", map[string]string{"identity_id": "id-1"}))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "/profile?tab=integration-identities") {
			t.Errorf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
	})
}

// Partner integration create/delete (ADR-0070) now lives on the Spines page's
// Credentials tab — see handleCredentialCreatePartner/handleCredentialDeletePartner
// in handlers_spines_test.go.
