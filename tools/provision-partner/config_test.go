package main

import (
	"testing"
)

// clearConfigEnv blanks every variable loadConfig reads so a test sees the
// documented dev defaults regardless of the invoking shell.
func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"KEYCLOAK_BASE", "KEYCLOAK_REALM", "KEYCLOAK_ADMIN", "KEYCLOAK_ADMIN_PASSWORD",
		"OIDC_CLIENT_ID", "OIDC_ISSUER_URL", "REGISTRY_URL", "WEB_PUBLIC_URL",
		"DATABASE_URL", "COLLECTIVE_ID", "COLLECTIVE_SLUG",
	} {
		t.Setenv(k, "")
	}
}

func TestLoadConfig_DevDefaults(t *testing.T) {
	clearConfigEnv(t)
	cfg := loadConfig()
	if cfg.keycloakBase != "http://localhost:8080" || cfg.realm != "c0" ||
		cfg.adminUser != "admin" || cfg.clientID != "collective-platform" {
		t.Fatalf("keycloak defaults wrong: %+v", cfg)
	}
	if cfg.oidcIssuer != "http://localhost:8080/realms/c0" {
		t.Fatalf("oidcIssuer = %q, want it derived from base+realm", cfg.oidcIssuer)
	}
	if cfg.registryURL != "http://localhost:7101" || cfg.webPublicURL != "http://localhost:7500" {
		t.Fatalf("platform defaults wrong: %+v", cfg)
	}
	if cfg.collectiveID != defaultCollectiveID || cfg.collectiveSlug != defaultCollectiveSlug {
		t.Fatalf("tenancy defaults wrong: %+v", cfg)
	}
	// No secret is ever defaulted.
	if cfg.adminPass != "" {
		t.Fatalf("adminPass must have no default, got %q", cfg.adminPass)
	}
}

func TestLoadConfig_EnvOverrides(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("KEYCLOAK_BASE", "https://kc.example/")
	t.Setenv("KEYCLOAK_REALM", "prod-realm")
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "s3cret")
	t.Setenv("REGISTRY_URL", "https://registry.example")

	cfg := loadConfig()
	if cfg.keycloakBase != "https://kc.example/" || cfg.realm != "prod-realm" ||
		cfg.adminPass != "s3cret" || cfg.registryURL != "https://registry.example" {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
	// The derived issuer trims the base's trailing slash.
	if cfg.oidcIssuer != "https://kc.example/realms/prod-realm" {
		t.Fatalf("oidcIssuer = %q", cfg.oidcIssuer)
	}
}

func TestEnvOr_WhitespaceIsUnset(t *testing.T) {
	t.Setenv("PP_TEST_KEY", "   ")
	if got := envOr("PP_TEST_KEY", "fallback"); got != "fallback" {
		t.Fatalf("envOr = %q, want the fallback for whitespace-only", got)
	}
	t.Setenv("PP_TEST_KEY", "value")
	if got := envOr("PP_TEST_KEY", "fallback"); got != "value" {
		t.Fatalf("envOr = %q, want value", got)
	}
}

func TestRequireAdminPass(t *testing.T) {
	if err := (config{adminPass: " "}).requireAdminPass(); err == nil {
		t.Fatalf("whitespace-only admin pass must be rejected")
	}
	if err := (config{adminPass: "pw"}).requireAdminPass(); err != nil {
		t.Fatalf("requireAdminPass: %v", err)
	}
}
