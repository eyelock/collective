package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

// defaultHTTPClient is the shared client timeout for ad-hoc Keycloak calls made
// outside a constructed keycloakClient (e.g. owner-token minting in invite mode).
func defaultHTTPClient() *http.Client { return &http.Client{Timeout: 30 * time.Second} }

// Sentinel errors for the idempotency boundary. An existing user/partner is a
// refusal for `direct` (its contract — it never half-creates over an existing
// identity) but the SUCCESS case for `converge`, which classifies these with
// errors.Is and skips. Wrapped into the human-facing messages below.
var (
	errUserExists    = errors.New("keycloak user already exists")
	errPartnerExists = errors.New("partner already exists")
)

// partnerStore is the slice of store that direct mode consumes — the seam that
// lets tests fake the DB side while the Keycloak side is faked over HTTP.
type partnerStore interface {
	ExistingPartner(ctx context.Context, collectiveID, username string) (*partnerRow, error)
	ProvisionPartner(ctx context.Context, collectiveID, partnerID, username, displayName string, collectiveAdmin bool) (partnerRow, error)
	VerifyPartner(ctx context.Context, collectiveID, partnerID string, collectiveAdmin bool) error
	Close()
}

// openStore is swapped by tests to inject a fake partnerStore.
var openStore = func(ctx context.Context, databaseURL string) (partnerStore, error) {
	return newStore(ctx, databaseURL)
}

// runDirect is the dev/ops path. It creates a full Keycloak-backed Partner in
// one shot and provisions the platform rows the baseline seed creates for the
// founding personas, then proves the result by minting a token AS the new user
// and checking the JWT attributes + DB rows.
//
// This path is INTERNAL-only by necessity: the platform has no runtime endpoint
// that provisions a full Partner (invitations mint Associates with member
// tokens; nominations promote existing Associates). It writes Keycloak via the
// admin API and the partners/workspace/owner-grant rows via the same SQL the
// baseline seed + nomination-approve use. See the runbook's "direct mode is
// internal" note and the proposed follow-up there.
func runDirect(ctx context.Context, args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("direct", flag.ContinueOnError)
	var (
		username        = fs.String("username", "", "the new Partner's username (lowercase, [a-z0-9_-])")
		displayName     = fs.String("display-name", "", "the new Partner's display name (split into first/last for Keycloak)")
		email           = fs.String("email", "", "the new Partner's email")
		password        = fs.String("password", "", "set this password instead of generating one (printed once)")
		collectiveAdmin = fs.Bool("collective-admin", false, "grant collective.admin to the new Partner (use for the first owner of a fresh collective)")
		forceReset      = fs.Bool("force-password-reset", false, "force the user to set their own password at first login (UPDATE_PASSWORD); the supplied/generated password then works exactly once")
	)
	keycloakFlag := fs.String("keycloak-base", cfg.keycloakBase, "Keycloak base URL")
	dbFlag := fs.String("database-url", cfg.databaseURL, "Postgres DATABASE_URL")
	collFlag := fs.String("collective-id", cfg.collectiveID, "collective UUID the Partner joins")
	slugFlag := fs.String("collective-slug", cfg.collectiveSlug, "collective slug (the collective_id JWT claim)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg.keycloakBase = *keycloakFlag
	cfg.databaseURL = *dbFlag
	cfg.collectiveID = *collFlag
	cfg.collectiveSlug = *slugFlag

	uname := strings.TrimSpace(*username)
	if err := validateUsername(uname); err != nil {
		return err
	}
	if strings.TrimSpace(*email) == "" {
		return fmt.Errorf("--email is required")
	}
	if err := cfg.requireAdminPass(); err != nil {
		return err
	}

	// Open Keycloak + DB up front so a misconfig fails before any write.
	kc, err := newKeycloakClient(ctx, cfg)
	if err != nil {
		return err
	}
	st, err := openStore(ctx, cfg.databaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	// Idempotency: refuse cleanly if either side already has this user/partner.
	if id, err := kc.UserByUsername(ctx, uname); err != nil {
		return fmt.Errorf("check for existing Keycloak user: %w", err)
	} else if id != "" {
		return fmt.Errorf("keycloak user %q already exists (id %s) — nothing created; remove it first or pick another username: %w", uname, id, errUserExists)
	}
	if existing, err := st.ExistingPartner(ctx, cfg.collectiveID, uname); err != nil {
		return fmt.Errorf("check for existing partner: %w", err)
	} else if existing != nil {
		return fmt.Errorf("partner %q already exists (id %s) — nothing created: %w", uname, existing.PartnerID, errPartnerExists)
	}

	// The one-time realm fix: custom attributes are dropped unless this is set.
	if changed, err := kc.EnableUnmanagedAttributes(ctx); err != nil {
		return err
	} else if changed {
		fmt.Println("• realm unmanagedAttributePolicy → ADMIN_EDIT (required for custom attributes)")
	} else {
		fmt.Println("• realm unmanagedAttributePolicy already ADMIN_EDIT")
	}

	// partner_id is generated here so it can be the SAME value in the Keycloak
	// attribute and the partners row PK — the link the whole identity rests on.
	partnerID := uuid.NewString()
	pass := strings.TrimSpace(*password)
	generated := false
	if pass == "" {
		pass, err = generatePassword()
		if err != nil {
			return err
		}
		generated = true
	}
	first, last := splitDisplayName(*displayName, uname)

	user := kcUser{
		Username:      uname,
		Email:         strings.TrimSpace(*email),
		FirstName:     first,
		LastName:      last, // never empty — splitDisplayName guarantees it
		Enabled:       true,
		EmailVerified: true,
		Attributes:    partnerAttributes(partnerID, cfg.collectiveSlug),
		Credentials:   []kcCredential{{Type: "password", Value: pass, Temporary: false}},
	}
	kcUserID, err := kc.CreateUser(ctx, user)
	if err != nil {
		return fmt.Errorf("create Keycloak user: %w", err)
	}
	fmt.Printf("• created Keycloak user %q (id %s) with lastName + 3 attributes\n", uname, kcUserID)

	// Provision the platform rows. On failure, roll back the Keycloak user so we
	// never leave a half-create (a login that the platform rejects).
	row, err := st.ProvisionPartner(ctx, cfg.collectiveID, partnerID, uname, displayNameOrUser(*displayName, uname), *collectiveAdmin)
	if err != nil {
		if delErr := kc.DeleteUser(ctx, kcUserID); delErr != nil {
			return fmt.Errorf("provision partner rows failed (%v) AND rollback of Keycloak user %s failed (%v) — manual cleanup needed", err, kcUserID, delErr)
		}
		return fmt.Errorf("provision partner rows failed, rolled back the Keycloak user: %w", err)
	}
	grants := "workspace.owner/collective.member"
	if *collectiveAdmin {
		grants = "workspace.owner/collective.member/collective.admin"
	}
	fmt.Printf("• provisioned partner %s + workspace %s + %s grants + %d template agent copies\n",
		row.PartnerID, row.WorkspaceID, grants, row.TemplateCopies)

	// Verify-after: mint a token AS the new user and prove the attributes + rows.
	// Must run BEFORE arming the password reset — UPDATE_PASSWORD blocks the
	// password grant the verify uses.
	if err := verifyDirect(ctx, kc, st, cfg, uname, pass, partnerID, *collectiveAdmin); err != nil {
		return fmt.Errorf("provisioned but verify-after failed: %w", err)
	}

	// Force the owner to set their own password at first login, so the handed-over
	// password is one-time and the operator never holds their permanent secret.
	if *forceReset {
		if err := kc.ArmPasswordReset(ctx, kcUserID); err != nil {
			return fmt.Errorf("partner %q is provisioned + verified, but arming the first-login password reset failed: %w", uname, err)
		}
		fmt.Printf("• armed UPDATE_PASSWORD — %q sets their own password at first login\n", uname)
	}

	fmt.Printf("\n✓ Partner %q is live and verified.\n", uname)
	fmt.Printf("  partner_id : %s\n", partnerID)
	fmt.Printf("  workspace  : %s\n", row.WorkspaceID)
	switch {
	case *forceReset && generated:
		fmt.Printf("\n  one-time password (%q sets their own at first login): %s\n\n", uname, pass)
	case *forceReset:
		fmt.Printf("\n  password: (the one you supplied) — one-time; %q sets their own at first login\n\n", uname)
	case generated:
		fmt.Printf("\n  password (shown once — store it now): %s\n\n", pass)
	default:
		fmt.Print("\n  password: (the one you supplied)\n\n")
	}
	return nil
}

// verifyDirect mints a token as the new user, decodes it, and checks all three
// attributes are present and correct, then confirms the DB rows. This is the
// "make failure impossible to miss" step: a phantom user (the priya failure)
// surfaces here as a hard error rather than a confusing login failure later.
func verifyDirect(ctx context.Context, kc *keycloakClient, st partnerStore, cfg config, username, password, wantPartnerID string, collectiveAdmin bool) error {
	token, err := kc.MintUserToken(ctx, username, password)
	if err != nil {
		return fmt.Errorf("mint a token as the new user: %w", err)
	}
	claims, err := decodeJWTClaims(token)
	if err != nil {
		return err
	}
	if missing := missingAttrs(claims, wantPartnerID, cfg.collectiveSlug); len(missing) > 0 {
		return fmt.Errorf("the minted token is missing/incorrect attributes: %s — the mappers did not fire (is unmanagedAttributePolicy ADMIN_EDIT?)", strings.Join(missing, ", "))
	}
	fmt.Printf("• verify: token carries partner_id=%s partner_role=%s collective_id=%s\n", claims.PartnerID, claims.PartnerRole, claims.CollectiveID)
	if err := st.VerifyPartner(ctx, cfg.collectiveID, wantPartnerID, collectiveAdmin); err != nil {
		return err
	}
	grantMsg := "workspace.owner + collective.member"
	if collectiveAdmin {
		grantMsg = "workspace.owner + collective.member + collective.admin"
	}
	fmt.Printf("• verify: partners row + %s grants present\n", grantMsg)
	return nil
}

// generatePassword returns a 24-byte URL-safe random password. Printed once;
// never stored by the tool.
func generatePassword() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// displayNameOrUser returns a trimmed display name, falling back to the username.
func displayNameOrUser(displayName, username string) string {
	if d := strings.TrimSpace(displayName); d != "" {
		return d
	}
	return username
}
