// Service-health status surface (ADR-0174, #555) — GET /v1/status fans out to
// every key internal service's own GET /health (plus a direct Postgres ping
// and a Keycloak liveness probe) and shapes the response by caller identity:
// an anonymous or non-admin caller gets bare OK/Bad per service, from a recent
// result shared between such callers; a collective:admin caller (ADR-0015
// permission slug) gets full detail from a live check.
package main

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// statusCheckTimeout bounds each individual service check so one dead/hung
// dependency can't stall the whole endpoint — checks run in parallel, so the
// endpoint's worst case is one timeout, not the sum of all of them.
const statusCheckTimeout = 2 * time.Second

// statusShareFor is how long one round of checks answers callers who are not
// collective admins before the next such call starts a new round.
const statusShareFor = 5 * time.Second

// sharedStatus holds the latest round of checks run for callers who are not
// collective admins. The zero value is ready to use.
type sharedStatus struct {
	mu        sync.Mutex
	results   []serviceCheck
	checkedAt time.Time
}

// serviceCheck is one key service's health-check result. Every field is
// populated regardless of tier; handleStatus decides at render time which
// fields the caller is allowed to see (never a separate, divergent code path
// per tier — see ADR-0174 §1).
type serviceCheck struct {
	Name       string
	Reachable  bool
	HTTPStatus int
	LatencyMS  int64
	Error      string // service-reported or transport error; admin-only
}

func (c serviceCheck) okBad() string {
	if c.Reachable {
		return "OK"
	}
	return "Bad"
}

// checkAllServices runs every key-service health check concurrently and
// returns them in the fixed order the issue specifies, so both response
// shapes are deterministic.
func (s *server) checkAllServices(ctx context.Context) []serviceCheck {
	type named struct {
		name string
		fn   func(context.Context) serviceCheck
	}
	checks := []named{
		{"registry", s.checkHTTPHealth(s.registryURL, "registry")},
		{"meter", s.checkHTTPHealth(s.meterURL, "meter")},
		{"notifier", s.checkHTTPHealth(s.notifierURL, "notifier")},
		{"concierge", s.checkHTTPHealth(s.conciergeURL, "concierge")},
		{"collective-mcp", s.checkHTTPHealth(s.collectiveMCPURL, "collective-mcp")},
		{"web", s.checkHTTPHealth(s.webURL, "web")},
		{"security-scanner", s.checkSecurityScanner},
		{"postgres", s.checkPostgres},
		{"keycloak", s.checkKeycloak},
	}

	results := make([]serviceCheck, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Add(1)
		go func(i int, c named) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, statusCheckTimeout)
			defer cancel()
			results[i] = c.fn(cctx)
			results[i].Name = c.name
		}(i, c)
	}
	wg.Wait()
	return results
}

// sharedChecks returns the shared result, running a new round first when it is
// older than statusShareFor. The lock is held for the round, so calls arriving
// together wait for it rather than each starting one. The round does not stop
// when the call that started it is cancelled, because other callers read its
// result; each check still has its own statusCheckTimeout.
func (s *server) sharedChecks(ctx context.Context) []serviceCheck {
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if s.shared.results == nil || time.Since(s.shared.checkedAt) >= statusShareFor {
		s.shared.results = s.checkAllServices(context.WithoutCancel(ctx))
		s.shared.checkedAt = time.Now()
	}
	return s.shared.results
}

// httpProbe GETs url and reports reachability by 2xx status, discarding the
// body beyond a small cap (the per-service status code is the signal here,
// not the body's shape — services are free to vary their own /health JSON).
func httpProbe(ctx context.Context, url string) serviceCheck {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return serviceCheck{Reachable: false, Error: err.Error()}
	}
	client := &http.Client{Timeout: statusCheckTimeout}
	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return serviceCheck{Reachable: false, LatencyMS: latency, Error: err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	check := serviceCheck{Reachable: ok, HTTPStatus: resp.StatusCode, LatencyMS: latency}
	if !ok {
		check.Error = "unhealthy response"
	}
	return check
}

// checkHTTPHealth returns a check func that GETs baseURL+"/health" — every
// key Go/TS service already exposes this (this ADR adds zero new health
// endpoints, only a caller).
func (s *server) checkHTTPHealth(baseURL, name string) func(context.Context) serviceCheck {
	return func(ctx context.Context) serviceCheck {
		if baseURL == "" {
			return serviceCheck{Reachable: false, Error: name + "_url not configured"}
		}
		return httpProbe(ctx, baseURL+"/health")
	}
}

// checkSecurityScanner special-cases the one adapter that's nil rather than
// URL-less when unconfigured (see skillspectorAdapter / #554's fix) so the
// admin detail reads "not configured" instead of a raw transport error.
func (s *server) checkSecurityScanner(ctx context.Context) serviceCheck {
	if s.securityScanner == nil {
		return serviceCheck{Reachable: false, Error: "security_scanner_url not configured"}
	}
	return s.checkHTTPHealth(s.securityScanner.baseURL, "security-scanner")(ctx)
}

// checkPostgres reuses the gateway's own live pool rather than opening a
// second connection — the gateway is already always connected to Postgres
// (main() exits at boot if it isn't), so this is the cheapest possible check.
// Goes through s.dbPing (a thin func seam over pool.Ping) rather than calling
// s.db directly, so unit tests can fake it without a real pgxpool.Pool.
func (s *server) checkPostgres(ctx context.Context) serviceCheck {
	start := time.Now()
	if s.dbPing == nil {
		return serviceCheck{Reachable: false, Error: "db not configured"}
	}
	if err := s.dbPing(ctx); err != nil {
		return serviceCheck{Reachable: false, LatencyMS: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	return serviceCheck{Reachable: true, LatencyMS: time.Since(start).Milliseconds()}
}

// checkKeycloak hits the standard, unauthenticated realm-info liveness
// endpoint (GET {base}/realms/master) — no admin token needed, keeping this
// check as cheap and dependency-free as every other one here. Not a /health
// suffix like the Go/TS services: Keycloak's own liveness surface is
// realm-info, not a "/health" path.
func (s *server) checkKeycloak(ctx context.Context) serviceCheck {
	if s.keycloakURL == "" {
		return serviceCheck{Reachable: false, Error: "keycloak_url not configured"}
	}
	return httpProbe(ctx, s.keycloakURL+"/realms/master")
}

// handleStatus serves GET /v1/status (ADR-0174). Auth is optional — an
// anonymous or non-admin caller gets bare OK/Bad from the shared result; a
// collective:admin caller gets full detail from a check run for that call. Both
// tiers run the same fan-out check.
func (s *server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !s.callerIsCollectiveAdmin(r) {
		results := s.sharedChecks(r.Context())
		anon := make(map[string]string, len(results))
		for _, c := range results {
			anon[c.Name] = c.okBad()
		}
		httpx.RespondJSON(w, http.StatusOK, anon)
		return
	}

	results := s.checkAllServices(r.Context())
	type detail struct {
		Service    string `json:"service"`
		Status     string `json:"status"`
		Reachable  bool   `json:"reachable"`
		HTTPStatus int    `json:"http_status,omitempty"`
		LatencyMS  int64  `json:"latency_ms"`
		Error      string `json:"error,omitempty"`
	}
	full := make([]detail, len(results))
	for i, c := range results {
		full[i] = detail{
			Service:    c.Name,
			Status:     c.okBad(),
			Reachable:  c.Reachable,
			HTTPStatus: c.HTTPStatus,
			LatencyMS:  c.LatencyMS,
			Error:      c.Error,
		}
	}
	httpx.RespondJSON(w, http.StatusOK, full)
}

// callerIsCollectiveAdmin resolves the (optional) bearer token via
// TryIdentify and checks the collective:admin permission slug (ADR-0015).
// Fail-closed on every branch: no token, an unverifiable token, an unresolved
// collective, or a permission-check error all read as "not admin" — never
// admin-by-default.
func (s *server) callerIsCollectiveAdmin(r *http.Request) bool {
	if s.authn == nil {
		return false
	}
	partnerID, slug, ok := s.authn.TryIdentify(r)
	if !ok || partnerID == "" || slug == "" {
		return false
	}
	// The registry client forwards the caller's bearer via authctx.Token, which
	// authn.Middleware normally stamps — but /v1/status is registered unwrapped
	// (anonymous is a legitimate tier), so stamp the just-verified token here or
	// the permission check goes out unauthenticated and 401s (fail-closing every
	// real admin to the anonymous shape — caught live, invisible to the faked
	// perms seam in unit tests).
	ctx := r.Context()
	if raw, errMsg := auth.ExtractBearer(r.Header.Get("Authorization")); errMsg == "" {
		ctx = authctx.WithToken(ctx, raw)
	}
	collectiveID, err := s.collectives.Resolve(ctx, slug)
	if err != nil || collectiveID == "" {
		return false
	}
	allowed, err := s.perms.HasPermission(ctx, slug, partnerID, "collective:admin", "collective", collectiveID)
	if err != nil {
		return false
	}
	return allowed
}
