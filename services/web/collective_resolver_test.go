package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// stampCollective returns r with a *collectiveOIDC carrying the given public
// base URL in context, exactly as resolveCollective would for a mapped host.
func stampCollective(r *http.Request, publicBaseURL string) *http.Request {
	cfg := &collectiveOIDC{Slug: "c1", PublicBaseURL: publicBaseURL}
	return r.WithContext(context.WithValue(r.Context(), collectiveCtxKey{}, cfg))
}

func TestPublicBaseFor(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	s.publicBaseURL = "http://localhost:7500"

	t.Run("stamped c1 cfg wins", func(t *testing.T) {
		r := stampCollective(httptest.NewRequest(http.MethodGet, "/", nil), "https://c1.collectives.eyelock.net")
		if got := s.publicBaseFor(r); got != "https://c1.collectives.eyelock.net" {
			t.Fatalf("publicBaseFor = %q, want c1 host", got)
		}
	})

	t.Run("no cfg falls back to server default", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if got := s.publicBaseFor(r); got != "http://localhost:7500" {
			t.Fatalf("publicBaseFor = %q, want fallback", got)
		}
	})

	t.Run("cfg with empty base falls back", func(t *testing.T) {
		r := stampCollective(httptest.NewRequest(http.MethodGet, "/", nil), "")
		if got := s.publicBaseFor(r); got != "http://localhost:7500" {
			t.Fatalf("publicBaseFor = %q, want fallback", got)
		}
	})
}

func TestGatewayBaseFor(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	s.gatewayPublicURL = "https://c0.collectives.eyelock.net"

	t.Run("stamped c1 cfg swaps the hostname only", func(t *testing.T) {
		r := stampCollective(httptest.NewRequest(http.MethodGet, "/", nil), "https://c1.collectives.eyelock.net")
		if got := s.gatewayBaseFor(r); got != "https://c1.collectives.eyelock.net" {
			t.Fatalf("gatewayBaseFor = %q, want c1 host", got)
		}
	})

	t.Run("no cfg keeps the gateway public URL (dev fallback / unmapped host)", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if got := s.gatewayBaseFor(r); got != "https://c0.collectives.eyelock.net" {
			t.Fatalf("gatewayBaseFor = %q, want gateway public URL unchanged", got)
		}
	})

	t.Run("cfg with empty base keeps the gateway public URL", func(t *testing.T) {
		r := stampCollective(httptest.NewRequest(http.MethodGet, "/", nil), "")
		if got := s.gatewayBaseFor(r); got != "https://c0.collectives.eyelock.net" {
			t.Fatalf("gatewayBaseFor = %q, want unchanged", got)
		}
	})

	t.Run("gateway scheme and port survive the host swap", func(t *testing.T) {
		// Host swaps to c1, but the gateway's scheme + port are preserved.
		s2 := newTestServer(t, nil, nil, nil)
		s2.gatewayPublicURL = "https://gw.example.com:8443/"
		r := stampCollective(httptest.NewRequest(http.MethodGet, "/", nil), "https://c1.collectives.eyelock.net")
		if got := s2.gatewayBaseFor(r); got != "https://c1.collectives.eyelock.net:8443" {
			t.Fatalf("gatewayBaseFor = %q, want host-swapped with scheme+port preserved", got)
		}
	})

	t.Run("empty GATEWAY_PUBLIC_URL stays empty even with a stamped cfg (dev)", func(t *testing.T) {
		s3 := newTestServer(t, nil, nil, nil)
		s3.gatewayPublicURL = ""
		r := stampCollective(httptest.NewRequest(http.MethodGet, "/", nil), "https://c1.collectives.eyelock.net")
		if got := s3.gatewayBaseFor(r); got != "" {
			t.Fatalf("gatewayBaseFor = %q, want empty (template shows the placeholder)", got)
		}
	})
}

func TestIssuerFor(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	s.issuer = "https://c0.collectives.eyelock.net/auth/realms/c0"

	t.Run("stamped per-collective issuer wins", func(t *testing.T) {
		cfg := &collectiveOIDC{Slug: "c1", Issuer: "https://c1.collectives.eyelock.net/auth/realms/c1"}
		r := httptest.NewRequest(http.MethodGet, "/", nil).
			WithContext(context.WithValue(context.Background(), collectiveCtxKey{}, cfg))
		if got := s.issuerFor(r); got != cfg.Issuer {
			t.Fatalf("issuerFor = %q, want c1 realm issuer", got)
		}
	})

	t.Run("no cfg falls back to the server default issuer", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if got := s.issuerFor(r); got != s.issuer {
			t.Fatalf("issuerFor = %q, want default issuer", got)
		}
	})

	t.Run("cfg with empty issuer falls back", func(t *testing.T) {
		r := stampCollective(httptest.NewRequest(http.MethodGet, "/", nil), "https://c1.collectives.eyelock.net")
		if got := s.issuerFor(r); got != s.issuer {
			t.Fatalf("issuerFor = %q, want fallback (cfg had no issuer)", got)
		}
	})
}

// Per-collective-host webhook URL coverage (TestAdminInboundWebhook_PerCollectiveHost
// / TestSettingsInboundWebhook_PerCollectiveHost) was retired along with the legacy
// Integrations tab's Inbound-setup disclosure (see the comment above
// TestHandleAdminLiveUpdatesSave in handlers_admin_test.go). The host-swap
// behavior itself (gatewayBaseFor) is unaffected; it has no caller to test
// against until Inbound setup lands on the Discuss/Tasks binding Manage screens.

// invitePath is the registry route both invite handlers post to.
const invitePath = "/v1/workspaces/" + tUser + "/invitations"

// TestInvitationCreate_PerCollectiveHost covers handleInvitationCreate
// (the Network "bring on board" flow): the once-shown activation link must be
// built on the request's collective host, not the server-wide WEB_PUBLIC_URL.
func TestInvitationCreate_PerCollectiveHost(t *testing.T) {
	reg := newFake().on(http.MethodPost, invitePath, http.StatusOK, `{"token":"TOK123"}`)

	t.Run("c1 host stamped", func(t *testing.T) {
		s := newTestServer(t, reg, nil, nil)
		s.publicBaseURL = "https://c0.collectives.eyelock.net"
		r := stampCollective(ctxReq(http.MethodPost, "/invitations", "card_id=card-1", nil), "https://c1.collectives.eyelock.net")
		w := httptest.NewRecorder()
		s.handleInvitationCreate(w, r)

		body := w.Body.String()
		if !strings.Contains(body, "https://c1.collectives.eyelock.net/public?invite=TOK123") {
			t.Fatalf("activation link not on c1 host; body:\n%s", body)
		}
		if strings.Contains(body, "https://c0.collectives.eyelock.net/public?invite=") {
			t.Fatalf("activation link leaked the c0 server-wide host")
		}
	})

	t.Run("no cfg dev fallback", func(t *testing.T) {
		s := newTestServer(t, reg, nil, nil)
		s.publicBaseURL = "http://localhost:7500"
		r := ctxReq(http.MethodPost, "/invitations", "card_id=card-1", nil)
		w := httptest.NewRecorder()
		s.handleInvitationCreate(w, r)

		if body := w.Body.String(); !strings.Contains(body, "http://localhost:7500/public?invite=TOK123") {
			t.Fatalf("activation link not on dev fallback host; body:\n%s", body)
		}
	})
}

// TestAdminInvite_PerCollectiveHost covers handleAdminInvite (the /admin/invite
// console flow): same per-collective-host requirement for the shown link. The
// admin lane posts to the collective-scoped endpoint (ADR-0120), not the
// workspace one.
func TestAdminInvite_PerCollectiveHost(t *testing.T) {
	reg := newFake().on(http.MethodPost, "/v1/admin/invitations", http.StatusOK, `{"token":"TOK456"}`)

	t.Run("c1 host stamped", func(t *testing.T) {
		s := newTestServer(t, reg, nil, nil)
		s.publicBaseURL = "https://c0.collectives.eyelock.net"
		r := stampCollective(ctxReq(http.MethodPost, "/admin/invite", "email=new@example.com", nil), "https://c1.collectives.eyelock.net")
		w := httptest.NewRecorder()
		s.handleAdminInvite(w, r)

		body := w.Body.String()
		if !strings.Contains(body, "https://c1.collectives.eyelock.net/public?invite=TOK456") {
			t.Fatalf("admin invite link not on c1 host; body:\n%s", body)
		}
		if strings.Contains(body, "https://c0.collectives.eyelock.net/public?invite=") {
			t.Fatalf("admin invite link leaked the c0 server-wide host")
		}
	})

	t.Run("no cfg dev fallback", func(t *testing.T) {
		s := newTestServer(t, reg, nil, nil)
		s.publicBaseURL = "http://localhost:7500"
		r := ctxReq(http.MethodPost, "/admin/invite", "email=new@example.com", nil)
		w := httptest.NewRecorder()
		s.handleAdminInvite(w, r)

		if body := w.Body.String(); !strings.Contains(body, "http://localhost:7500/public?invite=TOK456") {
			t.Fatalf("admin invite link not on dev fallback host; body:\n%s", body)
		}
	})
}
