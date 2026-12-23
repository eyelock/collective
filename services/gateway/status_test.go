package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// fakeIdentityTryer satisfies identityTryer for handleStatus tests.
type fakeIdentityTryer struct {
	partnerID, slug string
	ok              bool
}

func (f fakeIdentityTryer) TryIdentify(_ *http.Request) (string, string, bool) {
	return f.partnerID, f.slug, f.ok
}

// statusServer wires a minimal server for GET /v1/status tests: a fake
// upstream health server backs every peer URL, so every service reads OK
// unless a test overrides one. dbPing is stubbed (not a real pgxpool.Pool)
// since checkPostgres goes through that seam rather than s.db directly.
func statusServer(t *testing.T, authn identityTryer, permsAllow bool) (*server, *httptest.Server) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(up.Close)
	return &server{
		logger:           discardLogger(),
		collectives:      happyResolver(),
		perms:            &fakePerms{allow: permsAllow},
		authn:            authn,
		registryURL:      up.URL,
		meterURL:         up.URL,
		notifierURL:      up.URL,
		conciergeURL:     up.URL,
		collectiveMCPURL: up.URL,
		webURL:           up.URL,
		keycloakURL:      up.URL,
		// securityScanner left nil deliberately — exercises the "not configured" path.
		dbPing: func(context.Context) error { return nil },
	}, up
}

func TestHandleStatus_Anonymous_NoAuth(t *testing.T) {
	srv, _ := statusServer(t, fakeIdentityTryer{ok: false}, true)
	rec := httptest.NewRecorder()
	srv.handleStatus(rec, httptest.NewRequest(http.MethodGet, "/v1/status", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, name := range []string{"registry", "meter", "notifier", "concierge", "collective-mcp", "web", "keycloak", "postgres"} {
		if body[name] != "OK" {
			t.Errorf("service %q = %q, want OK", name, body[name])
		}
	}
	if body["security-scanner"] != "Bad" {
		t.Errorf("security-scanner = %q, want Bad (unconfigured)", body["security-scanner"])
	}
	// Anonymous tier must never leak detail keys.
	raw := rec.Body.String()
	for _, leak := range []string{"latency_ms", "http_status", "\"error\"", "reachable"} {
		if strings.Contains(raw, leak) {
			t.Errorf("anonymous response leaked detail key %q: %s", leak, raw)
		}
	}
}

func TestHandleStatus_NonAdmin_StillAnonymous(t *testing.T) {
	srv, _ := statusServer(t, fakeIdentityTryer{partnerID: "p1", slug: "c0", ok: true}, false /* not admin */)
	rec := httptest.NewRecorder()
	srv.handleStatus(rec, httptest.NewRequest(http.MethodGet, "/v1/status", nil))

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["registry"] != "OK" {
		t.Errorf("expected anonymous shape for a non-admin authenticated caller")
	}
}

func TestHandleStatus_Admin_FullDetail(t *testing.T) {
	srv, _ := statusServer(t, fakeIdentityTryer{partnerID: "p1", slug: "c0", ok: true}, true)
	rec := httptest.NewRecorder()
	srv.handleStatus(rec, httptest.NewRequest(http.MethodGet, "/v1/status", nil))

	var body []struct {
		Service    string `json:"service"`
		Status     string `json:"status"`
		Reachable  bool   `json:"reachable"`
		HTTPStatus int    `json:"http_status"`
		LatencyMS  int64  `json:"latency_ms"`
		Error      string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v\nbody=%s", err, rec.Body.String())
	}
	if len(body) != 9 {
		t.Fatalf("len = %d, want 9 services", len(body))
	}
	var sawScanner, sawRegistry bool
	for _, s := range body {
		switch s.Service {
		case "security-scanner":
			sawScanner = true
			if s.Reachable || s.Error == "" {
				t.Errorf("security-scanner detail = %+v, want unreachable with error", s)
			}
		case "registry":
			sawRegistry = true
			if !s.Reachable || s.Status != "OK" || s.HTTPStatus != 200 {
				t.Errorf("registry detail = %+v, want reachable OK 200", s)
			}
		}
	}
	if !sawScanner || !sawRegistry {
		t.Fatalf("missing expected services in detail: %+v", body)
	}
}

func TestHandleStatus_AuthErrorFailsClosed(t *testing.T) {
	// A permission-check error must never default to admin.
	srv, _ := statusServer(t, fakeIdentityTryer{partnerID: "p1", slug: "c0", ok: true}, true)
	srv.perms = erroringPerms{}
	rec := httptest.NewRecorder()
	srv.handleStatus(rec, httptest.NewRequest(http.MethodGet, "/v1/status", nil))

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["registry"] != "OK" {
		t.Fatalf("expected anonymous (fail-closed) shape on a perms-check error")
	}
}

type erroringPerms struct{}

func (erroringPerms) HasPermission(context.Context, string, string, string, string, string) (bool, error) {
	return true, errStatusTest("perm check exploded")
}

type errStatusTest string

func (e errStatusTest) Error() string { return string(e) }

func TestCheckHTTPHealth_UnconfiguredURL(t *testing.T) {
	srv := &server{}
	check := srv.checkHTTPHealth("", "meter")(context.Background())
	if check.Reachable {
		t.Fatalf("expected unreachable for empty URL")
	}
	if check.Error == "" {
		t.Fatalf("expected an error message for unconfigured URL")
	}
}

func TestCheckHTTPHealth_UnreachableHost(t *testing.T) {
	srv := &server{}
	check := srv.checkHTTPHealth("http://127.0.0.1:1", "meter")(context.Background())
	if check.Reachable {
		t.Fatalf("expected unreachable for a closed port")
	}
}

func TestCheckSecurityScanner_NotConfigured(t *testing.T) {
	srv := &server{}
	check := srv.checkSecurityScanner(context.Background())
	if check.Reachable {
		t.Fatalf("expected unreachable when securityScanner is nil")
	}
	if check.Error != "security_scanner_url not configured" {
		t.Fatalf("error = %q", check.Error)
	}
}

func TestCheckKeycloak_NotConfigured(t *testing.T) {
	srv := &server{}
	check := srv.checkKeycloak(context.Background())
	if check.Reachable {
		t.Fatalf("expected unreachable when keycloakURL is empty")
	}
}

func TestCheckPostgres_NotConfigured(t *testing.T) {
	srv := &server{}
	check := srv.checkPostgres(context.Background())
	if check.Reachable {
		t.Fatalf("expected unreachable when dbPing is nil")
	}
}

func TestCallerIsCollectiveAdmin_NilAuthn(t *testing.T) {
	srv := &server{}
	if srv.callerIsCollectiveAdmin(httptest.NewRequest(http.MethodGet, "/v1/status", nil)) {
		t.Fatalf("nil authn must never resolve to admin")
	}
}

func TestCallerIsCollectiveAdmin_UnresolvedCollective(t *testing.T) {
	srv := &server{
		authn:       fakeIdentityTryer{partnerID: "p1", slug: "c0", ok: true},
		collectives: fakeResolver{err: errStatusTest("resolve failed")},
		perms:       &fakePerms{allow: true},
	}
	if srv.callerIsCollectiveAdmin(httptest.NewRequest(http.MethodGet, "/v1/status", nil)) {
		t.Fatalf("an unresolved collective must fail closed, not admin")
	}
}

func TestCallerIsCollectiveAdmin_NoBearer(t *testing.T) {
	srv := &server{authn: fakeIdentityTryer{ok: false}}
	if srv.callerIsCollectiveAdmin(httptest.NewRequest(http.MethodGet, "/v1/status", nil)) {
		t.Fatalf("no bearer token must never resolve to admin")
	}
}

// tokenCapturingPerms records what bearer token (via authctx.Token) reached the
// permission check — the registry client authenticates its /v1/permissions/check
// call with exactly this context value.
type tokenCapturingPerms struct{ gotToken string }

func (p *tokenCapturingPerms) HasPermission(ctx context.Context, _, _, _, _, _ string) (bool, error) {
	p.gotToken = authctx.Token(ctx)
	return true, nil
}

// Regression for the live 401 found on first stack run: /v1/status is
// registered outside authn.Middleware, so nothing stamps the token —
// callerIsCollectiveAdmin must stamp the verified bearer itself or the
// registry permission check goes out unauthenticated and every real admin
// fail-closes to the anonymous shape.
func TestCallerIsCollectiveAdmin_ForwardsBearerToPermsCheck(t *testing.T) {
	perms := &tokenCapturingPerms{}
	srv, _ := statusServer(t, fakeIdentityTryer{partnerID: "p1", slug: "c0", ok: true}, true)
	srv.perms = perms

	req := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
	req.Header.Set("Authorization", "Bearer live-admin-token")
	if !srv.callerIsCollectiveAdmin(req) {
		t.Fatal("expected admin=true from allowing perms fake")
	}
	if perms.gotToken != "live-admin-token" {
		t.Fatalf("perms check saw token %q, want the caller's bearer forwarded", perms.gotToken)
	}
}
