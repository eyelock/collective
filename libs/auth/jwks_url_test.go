package auth

import "testing"

// jwksURLForIssuer must fetch JWKS via OIDC_JWKS_BASE_URL when set (the box's
// internal Keycloak address) while leaving the issuer URL — and therefore iss
// validation — untouched. Unset, the JWKS URL derives from the issuer as before.
func TestJWKSURLForIssuer(t *testing.T) {
	const c0 = "https://c0.collectives.eyelock.net/auth/realms/c0"
	const c1 = "https://c1.collectives.eyelock.net/auth/realms/c1"

	t.Run("unset: derives from the public issuer URL", func(t *testing.T) {
		t.Setenv("OIDC_JWKS_BASE_URL", "")
		got := jwksURLForIssuer(c0)
		want := c0 + "/protocol/openid-connect/certs"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("set: replaces scheme+host, keeps the realm path", func(t *testing.T) {
		t.Setenv("OIDC_JWKS_BASE_URL", "http://keycloak:8080")
		got := jwksURLForIssuer(c0)
		want := "http://keycloak:8080/auth/realms/c0/protocol/openid-connect/certs"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("set: each issuer keeps its own realm path", func(t *testing.T) {
		t.Setenv("OIDC_JWKS_BASE_URL", "http://keycloak:8080")
		got := jwksURLForIssuer(c1)
		want := "http://keycloak:8080/auth/realms/c1/protocol/openid-connect/certs"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}
