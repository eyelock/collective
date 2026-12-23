// Host→collective resolver (ADR-0104 Phase 3).
//
// At startup, loadCollectives primes a hostname→collectiveOIDC map from the
// collectives table. resolveCollective middleware stamps the per-collective
// config into every request context; OIDC handlers and requireAuth read it
// from there instead of using the server-wide scalar fields.
//
// Dev fallback: if no collectives have a hostname set (hostname IS NULL in dev)
// the middleware falls through to the server's default OIDC config so dev needs
// no additional env or DB rows.
package main

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// collectiveOIDC holds the per-collective OIDC configuration resolved from the
// collectives table + OIDC_ISSUER_URLS at startup.
type collectiveOIDC struct {
	Slug          string
	Issuer        string
	ClientID      string
	Audience      string
	PublicBaseURL string
}

type collectiveCtxKey struct{}

// collectiveCfgFrom returns the per-collective OIDC config stamped into the
// context by resolveCollective, or nil if the middleware did not run.
func collectiveCfgFrom(ctx context.Context) *collectiveOIDC {
	if v, ok := ctx.Value(collectiveCtxKey{}).(*collectiveOIDC); ok {
		return v
	}
	return nil
}

// loadCollectives queries `SELECT slug, hostname FROM collectives WHERE
// hostname IS NOT NULL` and builds a host→collectiveOIDC map. Each
// collective's issuer is matched from issuers by slug (the last path segment
// of the issuer URL, e.g. ".../realms/c0" → "c0"). clientID and audience are
// installation-wide. scheme is "https" in production, "http" in dev/acceptance.
//
// Returns an empty map (no error) when no rows have a hostname set — dev runs
// with the server-default OIDC config in that case.
func loadCollectives(ctx context.Context, pool *pgxpool.Pool, issuers []string, clientID, audience, scheme string) (map[string]*collectiveOIDC, error) {
	slugToIssuer := make(map[string]string, len(issuers))
	for _, iss := range issuers {
		slug := path.Base(strings.TrimRight(iss, "/"))
		slugToIssuer[slug] = iss
	}

	rows, err := pool.Query(ctx, `SELECT slug, hostname FROM collectives WHERE hostname IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]*collectiveOIDC)
	for rows.Next() {
		var slug, hostname string
		if err := rows.Scan(&slug, &hostname); err != nil {
			return nil, err
		}
		iss, ok := slugToIssuer[slug]
		if !ok {
			// Collective has a hostname but no matching entry in OIDC_ISSUER_URLS.
			// Skip rather than fail — a misconfigured tenant must not block others.
			continue
		}
		out[hostname] = &collectiveOIDC{
			Slug:          slug,
			Issuer:        iss,
			ClientID:      clientID,
			Audience:      audience,
			PublicBaseURL: scheme + "://" + hostname,
		}
	}
	return out, rows.Err()
}

// resolveCollective is middleware that maps r.Host to the per-collective OIDC
// config and stamps it into the context. Unknown hosts → 404. Dev (no
// collectives have hostnames configured) falls back to the server default.
func (s *server) resolveCollective(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := stripPort(r.Host)
		if cfg, ok := s.collectives[host]; ok {
			ctx := context.WithValue(r.Context(), collectiveCtxKey{}, cfg)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		// Dev: no hostname-mapped collectives or localhost → use server defaults.
		if len(s.collectives) == 0 || host == "localhost" || host == "127.0.0.1" || host == "" {
			cfg := &collectiveOIDC{
				Slug:          "c0",
				Issuer:        s.issuer,
				ClientID:      s.clientID,
				Audience:      defaultAudience,
				PublicBaseURL: s.publicBaseURL,
			}
			ctx := context.WithValue(r.Context(), collectiveCtxKey{}, cfg)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
	})
}

// publicBaseFor returns the per-collective public base URL for rendered output
// (links that leave the system). It reads the *collectiveOIDC stamped by
// resolveCollective and uses its PublicBaseURL when present, falling back to the
// server-wide default (dev). Centralised so callers building user-facing links
// can't recreate the c0-host-on-every-collective bug (#216).
func (s *server) publicBaseFor(r *http.Request) string {
	if cfg := collectiveCfgFrom(r.Context()); cfg != nil && cfg.PublicBaseURL != "" {
		return cfg.PublicBaseURL
	}
	return s.publicBaseURL
}

// gatewayBaseFor returns the base URL for the inbound-webhook URLs shown to the
// caller. The webhook endpoints live on the gateway, so the base derives from
// GATEWAY_PUBLIC_URL — which is never recomputed: it is the JWT issuer (the
// issuer invariant, ADR-0104). For multi-tenant display the HOSTNAME alone is
// swapped to the caller's collective host, so a c1 admin sees their own host
// instead of the primary (c0) host baked into GATEWAY_PUBLIC_URL. The gateway's
// scheme and port are preserved. Purely cosmetic — inbound events route by
// ?collective_id, not host (sibling of the #216 invite-link leak).
//
// Returns the gateway public URL unchanged when it is empty (dev), there is no
// per-collective host stamped (dev fallback / localhost), or either URL fails
// to parse.
func (s *server) gatewayBaseFor(r *http.Request) string {
	gw := strings.TrimRight(s.gatewayPublicURL, "/")
	if gw == "" {
		return ""
	}
	cfg := collectiveCfgFrom(r.Context())
	if cfg == nil || cfg.PublicBaseURL == "" {
		return gw
	}
	gwURL, err := url.Parse(gw)
	if err != nil {
		return gw
	}
	collURL, err := url.Parse(cfg.PublicBaseURL)
	if err != nil || collURL.Hostname() == "" {
		return gw
	}
	host := collURL.Hostname()
	if port := gwURL.Port(); port != "" {
		host = net.JoinHostPort(host, port)
	}
	gwURL.Host = host
	return strings.TrimRight(gwURL.String(), "/")
}

// issuerFor returns the per-collective OIDC issuer for rendered output. It reads
// the *collectiveOIDC stamped by resolveCollective and uses its Issuer when
// present, falling back to the server-wide default (dev). The sanctioned
// accessor for any surface that shows the issuer to a user — a c1 admin must see
// the c1 realm, not the primary (c0) issuer baked into the scalar field (sibling
// of the #216 / #274 host leaks). auth_oidc.go inlines the same override for the
// live login flow; this is its display-side twin.
func (s *server) issuerFor(r *http.Request) string {
	if cfg := collectiveCfgFrom(r.Context()); cfg != nil && cfg.Issuer != "" {
		return cfg.Issuer
	}
	return s.issuer
}

func stripPort(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}
