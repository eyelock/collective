package main

import "context"

// identityProvider is the ADR-0163 boundary seam: the gateway's entire
// dependency on Keycloak-as-identity-backend, narrowed to the four operations
// the accept and offboard handlers need. *kcClient (keycloak.go) is the sole
// implementation; fakeIdP (invitations_test.go) stands in for unit tests. The
// gateway is the only consumer — this stays unexported.
//
// This interface is a boundary marker, not a promise of a second
// implementation. A future IdP swap (S2+) would need to also account for
// everything Keycloak-specific that lives OUTSIDE this interface:
//
//   - Realm and client bootstrap is out-of-band shell, not gateway code:
//     infra/prod/gen-realms.sh creates the per-collective realm, and
//     infra/prod/provision.sh creates the collective-provisioner
//     service-account client within it (realm-management:manage-users only,
//     no master-admin credential). Swapping the backend means replacing these
//     scripts too, not just this Go interface.
//   - splitName/sanitizeName (keycloak.go) encode Keycloak's person-name
//     validator rules (rejects punctuation, requires a non-empty lastName).
//     They stay with the Keycloak implementation, not on the interface,
//     because a different IdP would have its own validator shape.
//   - Configured()'s fail-honest contract: an empty provisioner secret means
//     Configured() reports false, and the accept path returns 503 rather than
//     minting a platform row with no matching login. Any replacement
//     implementation MUST preserve "unconfigured → fail closed, never
//     silently create an orphaned account."
//   - Config env names are part of the contract and stay byte-identical
//     across an IdP swap: KEYCLOAK_URL, COLLECTIVE_PROVISIONER_CLIENT_ID,
//     COLLECTIVE_PROVISIONER_SECRET (main.go). Renaming these is a separate,
//     explicit migration — not bundled into a swap.
//   - Token validation (libs/auth, services/web/auth_oidc.go, JWKS fetch/
//     cache) is already vendor-neutral OIDC and does NOT depend on this
//     interface at all — it validates whatever issuer is configured. It is
//     out of bounds for any change made behind this seam.
type identityProvider interface {
	Configured() bool
	CreateUser(ctx context.Context, realm, username, email, firstName, lastName, password string) (kcCreateResult, error)
	DeleteUser(ctx context.Context, realm, userID string) error
	DisableUser(ctx context.Context, realm, userID string) error
	EnableUser(ctx context.Context, realm, userID string) error
}
