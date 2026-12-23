package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// runConverge reconciles the box's tenants to the declared manifest (ADR-0112).
//
// DRY by construction: it does NOT reimplement birth/harden/owner. It drives the
// existing modes — provision-collective, realm-init, direct — each already
// idempotent and verify-after. A present collective or owner is the success case
// (skipped); a missing one is created. So `converge` can run on EVERY deploy and
// self-heal missing tenants, the same way render-config.sh self-heals config.
//
// The manifest comes from --manifest <file> ("-" = stdin) or, by default, the
// COLLECTIVES_MANIFEST env var (provision.sh reads it from SSM and passes it in).
// Owner passwords come from OWNER_<SLUG>_PASSWORD env (provision.sh ensures them
// in SSM, so the manifest itself carries no secrets); a collective with no owner
// password declared is birthed + hardened only.
//
// Ordering note: SeedCollectiveAgents copies the template collective's (c0) agent
// set, so c0 must be reconciled before collectives that copy it — list c0 first
// in the manifest.
func runConverge(ctx context.Context, args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("converge", flag.ContinueOnError)
	manifestFlag := fs.String("manifest", "", `manifest file path ("-" for stdin); default: COLLECTIVES_MANIFEST env`)
	keycloakFlag := fs.String("keycloak-base", cfg.keycloakBase, "Keycloak base URL")
	dbFlag := fs.String("database-url", cfg.databaseURL, "Postgres DATABASE_URL")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg.keycloakBase = strings.TrimRight(*keycloakFlag, "/")
	cfg.databaseURL = *dbFlag

	raw, err := loadManifestBytes(*manifestFlag)
	if err != nil {
		return err
	}
	m, err := parseManifest(raw)
	if err != nil {
		return err
	}

	fmt.Printf("==> Converging %d collective(s) to the manifest\n", len(m.Collectives))
	for _, c := range m.Collectives {
		if err := convergeCollective(ctx, cfg, c); err != nil {
			return fmt.Errorf("collective %q: %w", c.Slug, err)
		}
	}
	fmt.Printf("\n✓ Converge complete — %d collective(s) reconciled.\n", len(m.Collectives))
	return nil
}

// loadManifestBytes resolves the manifest source: an explicit file, stdin ("-"),
// or the COLLECTIVES_MANIFEST env var.
func loadManifestBytes(path string) ([]byte, error) {
	switch path {
	case "":
		v := strings.TrimSpace(os.Getenv("COLLECTIVES_MANIFEST"))
		if v == "" {
			return nil, fmt.Errorf("no manifest: pass --manifest <file> or set COLLECTIVES_MANIFEST")
		}
		return []byte(v), nil
	case "-":
		return io.ReadAll(os.Stdin)
	default:
		return os.ReadFile(path)
	}
}

// convergeCollective reconciles one collective: birth → harden realm → ensure
// owner. Each step is idempotent; an already-present owner is skipped cleanly.
func convergeCollective(ctx context.Context, cfg config, c CollectiveSpec) error {
	hostname, err := resolveHostname(cfg, c)
	if err != nil {
		return err
	}
	fmt.Printf("\n── %s (%s) ──\n", c.Slug, hostname)

	// 1. Birth the collective (row + starter agents). Idempotent (ON CONFLICT).
	provisionArgs := []string{
		"--slug", c.Slug, "--name", c.Name, "--hostname", hostname,
		"--database-url", cfg.databaseURL,
	}
	if cfg.channel != "" {
		// This box's own COLLECTIVE_CHANNEL (ADR-0163/0169) — every collective
		// this converge run touches belongs to it. Omitted entirely on
		// non-split, single-box installs so their collectives stay channel=NULL.
		provisionArgs = append(provisionArgs, "--channel", cfg.channel)
	}
	if err := runProvisionCollective(ctx, provisionArgs); err != nil {
		return fmt.Errorf("provision-collective: %w", err)
	}

	// 2. Harden the realm (unmanagedAttributePolicy). Idempotent, per-realm.
	if err := runRealmInit(ctx, []string{
		"--keycloak-base", cfg.keycloakBase, "--realm", c.Slug,
	}); err != nil {
		return fmt.Errorf("realm-init: %w", err)
	}

	// 3. Ensure the first owner. Optional in the manifest — a seed collective
	// (e.g. c0) declares no owner and relies on a baseline-seeded admin instead
	// (see convergeMOTDForum's own admin lookup below).
	if c.Owner == nil {
		fmt.Printf("• no owner declared for %q — birthed + hardened only\n", c.Slug)
	} else if err := convergeOwner(ctx, cfg, c); err != nil {
		return err
	}

	// Step 4: ensure the collective has a MOTD forum for system announcements.
	// Runs regardless of whether step 3 declared an owner this round —
	// convergeMOTDForum looks up whatever collective.admin already exists
	// (baseline-seeded or otherwise) and no-ops gracefully if there isn't one yet.
	return convergeMOTDForum(ctx, cfg.databaseURL, c.Slug)
}

// resolveHostname returns the collective's hostname: the manifest value if set,
// otherwise <slug>.<INSTALLATION_DOMAIN>. Deriving from the box's domain keeps a
// manifest portable across installations (declare slugs, not fully-qualified
// hosts) — and is what multi-box / other-domain installs need (ADR-0111).
func resolveHostname(cfg config, c CollectiveSpec) (string, error) {
	if c.Hostname != "" {
		return c.Hostname, nil
	}
	domain := strings.TrimPrefix(cfg.installationDomain, ".")
	if domain == "" {
		return "", fmt.Errorf("collective %q: no hostname in the manifest and INSTALLATION_DOMAIN is unset — cannot derive one", c.Slug)
	}
	hn := c.Slug + "." + domain
	fmt.Printf("• derived hostname %s (slug + INSTALLATION_DOMAIN)\n", hn)
	return hn, nil
}

// convergeOwner ensures the first owner exists. direct REFUSES an existing
// user/partner (its contract) — here that refusal IS the success case, so we
// classify the sentinel errors as "already present" and skip.
func convergeOwner(ctx context.Context, cfg config, c CollectiveSpec) error {
	// direct scopes its DB writes by the collective id; resolve it from the slug.
	cstore, err := openCollectiveStore(ctx, cfg.databaseURL)
	if err != nil {
		return err
	}
	row, err := cstore.GetCollective(ctx, c.Slug)
	cstore.Close()
	if err != nil {
		return fmt.Errorf("resolve collective id: %w", err)
	}

	pwKey := "OWNER_" + ownerEnvKey(c.Slug) + "_PASSWORD"
	pw := strings.TrimSpace(os.Getenv(pwKey))
	if pw == "" {
		return fmt.Errorf("owner declared but %s is not set (provision.sh ensures it in SSM)", pwKey)
	}

	// direct reads the target realm + issuer from the env (the runbook's per-realm
	// -e KEYCLOAK_REALM / OIDC_ISSUER_URL overrides). Set them for this collective.
	restore := setRealmEnv(c.Slug, cfg.keycloakBase)
	defer restore()

	err = runDirect(ctx, []string{
		"--username", c.Owner.Username,
		"--email", c.Owner.Email,
		"--display-name", c.Owner.DisplayName,
		"--password", pw,
		"--collective-id", row.ID,
		"--collective-slug", c.Slug,
		"--collective-admin",
		"--force-password-reset", // the owner is a real human — they set their own password
		"--keycloak-base", cfg.keycloakBase,
		"--database-url", cfg.databaseURL,
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errUserExists), errors.Is(err, errPartnerExists):
		fmt.Printf("• owner %q already present in %q — skipped (idempotent)\n", c.Owner.Username, c.Slug)
		return nil
	default:
		return fmt.Errorf("owner: %w", err)
	}
}

// convergeMOTDForum ensures the collective has a MOTD forum. Runs after
// convergeOwner so an admin partner exists to own the forum.
func convergeMOTDForum(ctx context.Context, databaseURL, slug string) error {
	st, err := openCollectiveStore(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	row, err := st.GetCollective(ctx, slug)
	if err != nil {
		return fmt.Errorf("motd-forum: resolve collective: %w", err)
	}

	adminID, err := st.FirstAdminPartner(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("motd-forum: lookup admin: %w", err)
	}
	if adminID == "" {
		fmt.Printf("• skipping MOTD forum for %q — no collective.admin found yet\n", slug)
		return nil
	}

	forumID, created, err := st.EnsureMOTDForum(ctx, row.ID, adminID)
	if err != nil {
		return fmt.Errorf("motd-forum: %w", err)
	}
	if created {
		fmt.Printf("• created MOTD forum for %q (id %s)\n", slug, forumID)
	} else {
		fmt.Printf("• MOTD forum for %q already present (id %s)\n", slug, forumID)
	}
	return nil
}

// ownerEnvKey maps a slug to the OWNER_<KEY>_PASSWORD env segment: c1 → C1,
// dedicated-tenant → DEDICATED_TENANT.
func ownerEnvKey(slug string) string {
	return strings.ToUpper(strings.ReplaceAll(slug, "-", "_"))
}

// setRealmEnv points KEYCLOAK_REALM + OIDC_ISSUER_URL at a collective's realm so
// the delegated modes target it, returning a func that restores the prior env.
func setRealmEnv(slug, keycloakBase string) func() {
	prevRealm, hadRealm := os.LookupEnv("KEYCLOAK_REALM")
	prevIss, hadIss := os.LookupEnv("OIDC_ISSUER_URL")
	_ = os.Setenv("KEYCLOAK_REALM", slug)
	_ = os.Setenv("OIDC_ISSUER_URL", strings.TrimRight(keycloakBase, "/")+"/realms/"+slug)
	return func() {
		restoreEnv("KEYCLOAK_REALM", prevRealm, hadRealm)
		restoreEnv("OIDC_ISSUER_URL", prevIss, hadIss)
	}
}

func restoreEnv(key, prev string, had bool) {
	if had {
		_ = os.Setenv(key, prev)
	} else {
		_ = os.Unsetenv(key)
	}
}
