package main

import (
	"fmt"
	"os"
	"strings"
)

// config is the resolved environment the tool talks to. Every value has a dev
// default matching docs/runbooks/lifecycle/secrets-setup.md so the local happy path needs
// no flags; production runs override via env or flags. No secret is defaulted to
// a real value — admin creds and the owner token must be supplied explicitly.
type config struct {
	// Keycloak admin REST API (direct mode).
	keycloakBase string // e.g. http://localhost:8080
	realm        string // the collective realm
	adminUser    string // master-realm admin
	adminPass    string // master-realm admin password (never logged)
	clientID     string // public client carrying the attribute mappers
	oidcIssuer   string // {keycloakBase}/realms/{realm} — for verify-after token mint

	// Platform endpoints (invite mode).
	registryURL  string // gateway/web reach the registry here
	webPublicURL string // base for the activation link

	// Datastore (direct mode).
	databaseURL string

	// Tenancy.
	collectiveID   string // UUID of the collective the partner joins
	collectiveSlug string // slug form (the collective_id JWT claim — a slug in Phase 1)

	// Installation. The domain a tenant's hostname is derived from when the
	// manifest omits one: <slug>.<installationDomain>. Keeps a manifest portable
	// across installations/domains (declare slugs, not fully-qualified hosts).
	installationDomain string

	// channel is this box's release channel (ADR-0163): "prod", "edge", or ""
	// on a non-split, single-box install. Reconciled onto every collective this
	// converge run touches (ADR-0169), the same way hostname already is.
	channel string
}

// envOr returns the environment value for key, or def when unset/empty.
func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// loadConfig resolves the environment, applying secrets-setup.md dev defaults.
// It reads only non-secret defaults from the environment; the admin password and
// owner token are passed per-invocation (flags/env) and validated at use.
func loadConfig() config {
	keycloakBase := envOr("KEYCLOAK_BASE", "http://localhost:8080")
	realm := envOr("KEYCLOAK_REALM", "c0")
	return config{
		keycloakBase:       keycloakBase,
		realm:              realm,
		adminUser:          envOr("KEYCLOAK_ADMIN", "admin"),
		adminPass:          os.Getenv("KEYCLOAK_ADMIN_PASSWORD"), // no default — supply it
		clientID:           envOr("OIDC_CLIENT_ID", "collective-platform"),
		oidcIssuer:         envOr("OIDC_ISSUER_URL", strings.TrimRight(keycloakBase, "/")+"/realms/"+realm),
		registryURL:        envOr("REGISTRY_URL", "http://localhost:7101"),
		webPublicURL:       envOr("WEB_PUBLIC_URL", "http://localhost:7500"),
		databaseURL:        envOr("DATABASE_URL", "postgres://collective:dev@localhost:5432/collective?sslmode=disable"),
		collectiveID:       envOr("COLLECTIVE_ID", defaultCollectiveID),
		collectiveSlug:     envOr("COLLECTIVE_SLUG", defaultCollectiveSlug),
		installationDomain: envOr("INSTALLATION_DOMAIN", ""),
		channel:            envOr("COLLECTIVE_CHANNEL", ""),
	}
}

// Defaults for the single founding collective (baseline seed, 00001_baseline.sql).
const (
	defaultCollectiveID   = "0c000000-0000-0000-0000-000000000000"
	defaultCollectiveSlug = "c0"
)

// requireAdminPass fails with a clear message when the admin password is absent
// (direct mode needs it; we never invent one).
func (c config) requireAdminPass() error {
	if strings.TrimSpace(c.adminPass) == "" {
		return fmt.Errorf("KEYCLOAK_ADMIN_PASSWORD is required for direct mode (the Keycloak master-realm admin password)")
	}
	return nil
}
