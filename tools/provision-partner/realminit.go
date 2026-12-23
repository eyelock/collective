package main

import (
	"context"
	"flag"
	"fmt"
	"strings"
)

// runRealmInit applies the one realm-correctness fix that a realm IMPORT cannot
// carry: unmanagedAttributePolicy=ADMIN_EDIT on the realm's user-profile config.
//
// Why this is its own mode (B4): the hardened prod realm
// (infra/prod/keycloak/realm-collective-prod.json) ships everything the JWT
// pipeline needs — the three attribute mappers, both clients — IN the import.
// But unmanagedAttributePolicy lives on the /admin/realms/{realm}/users/profile
// endpoint, NOT the realm representation; setting it on the realm rep 400s
// (B5's hard-won lesson, encoded in keycloak.go). So a freshly-imported prod
// realm has the mappers but still silently drops admin-API attribute writes
// until this runs. direct mode already calls EnableUnmanagedAttributes inline,
// but the cohort path (invite) and any other admin-API attribute write need it
// set ONCE after first boot — before the first partner is provisioned. One tool
// owns Keycloak correctness; this is the post-import step, not a runbook curl.
//
// Idempotent: a no-op (and says so) if the policy is already ADMIN_EDIT. Verifies
// its own result by re-reading the profile config.
func runRealmInit(ctx context.Context, args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("realm-init", flag.ContinueOnError)
	keycloakFlag := fs.String("keycloak-base", cfg.keycloakBase, "Keycloak base URL")
	realmFlag := fs.String("realm", cfg.realm, "the realm to initialise")
	// ADR-0121: the gateway's provisioner-client secret. When supplied, realm-init
	// reconciles the collective-provisioner client + the hardcoded collective_id
	// mapper on the RUNNING realm (import is boot-only). Read from env so the
	// secret never lands in a command line / process list.
	provisionerSecret := envOr("COLLECTIVE_PROVISIONER_SECRET", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg.keycloakBase = *keycloakFlag
	cfg.realm = strings.TrimSpace(*realmFlag)
	if cfg.realm == "" {
		return fmt.Errorf("--realm must not be empty")
	}
	if err := cfg.requireAdminPass(); err != nil {
		return err
	}

	kc, err := newKeycloakClient(ctx, cfg)
	if err != nil {
		return err
	}

	changed, err := kc.EnableUnmanagedAttributes(ctx)
	if err != nil {
		return err
	}
	if changed {
		fmt.Printf("• realm %q unmanagedAttributePolicy → ADMIN_EDIT\n", cfg.realm)
	} else {
		fmt.Printf("• realm %q unmanagedAttributePolicy already ADMIN_EDIT\n", cfg.realm)
	}

	// Verify-after: re-read the profile and confirm the policy stuck. A botched
	// init must be impossible to miss — this is the realm equivalent of direct
	// mode's mint-and-check.
	if err := kc.VerifyUnmanagedAttributes(ctx); err != nil {
		return fmt.Errorf("verify-after: %w", err)
	}
	fmt.Printf("• verify: realm %q lets administrators, not members, write custom attributes\n", cfg.realm)

	// ADR-0121 realm migration (idempotent). The collective_id mapper flip is
	// always safe to reconcile; the provisioner client needs the secret.
	if n, err := kc.EnsureHardcodedCollectiveMapper(ctx); err != nil {
		return fmt.Errorf("collective_id mapper migration: %w", err)
	} else if n > 0 {
		fmt.Printf("• collective_id mapper → hardcoded constant %q on %d client(s)\n", cfg.realm, n)
	} else {
		fmt.Printf("• collective_id mapper already hardcoded (or absent)\n")
	}

	if provisionerSecret == "" {
		fmt.Printf("• provisioner client: SKIPPED (set COLLECTIVE_PROVISIONER_SECRET to reconcile it)\n")
	} else if created, err := kc.EnsureProvisionerClient(ctx, provisionerSecret); err != nil {
		return fmt.Errorf("provisioner client migration: %w", err)
	} else if created {
		fmt.Printf("• collective-provisioner client → CREATED with manage-users\n")
	} else {
		fmt.Printf("• collective-provisioner client already present\n")
	}

	fmt.Printf("\n✓ Realm %q is initialised for partner provisioning.\n", cfg.realm)
	return nil
}
