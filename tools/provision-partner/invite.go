package main

import (
	"context"
	"flag"
	"fmt"
	"strings"
)

// runInvite is the cohort/product path (ADR-0069/0077). It strikes an invitation
// FROM a contractor card via the registry and prints the self-named activation
// link. No Keycloak user is created — the invitee names themselves on the public
// showcase and the gateway mints their member session token at activation.
//
// Authentication is as the INVITING Partner (owner), exactly as the web app
// does: a Keycloak access token is forwarded; the registry takes caller +
// collective from it. The token comes from --owner-token, or is minted here via
// the direct-access grant from --owner-user/--owner-pass.
func runInvite(ctx context.Context, args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("invite", flag.ContinueOnError)
	var (
		ownerSlug   = fs.String("owner", "", "the inviting Partner's workspace slug (defaults to --owner-user)")
		ownerToken  = fs.String("owner-token", "", "the inviting Partner's Keycloak access token (skip if using --owner-user/--owner-pass)")
		ownerUser   = fs.String("owner-user", "", "the inviting Partner's Keycloak username (to mint a token via direct grant)")
		ownerPass   = fs.String("owner-pass", "", "the inviting Partner's Keycloak password (with --owner-user)")
		cardID      = fs.String("card-id", "", "strike the invite from this existing contractor card")
		cardName    = fs.String("card-name", "", "create a contractor card with this name, then strike the invite from it")
		cardContact = fs.String("card-contact", "", "contact (email) to store on a freshly-created card")
		cardSkills  = fs.String("card-skills", "", "comma-separated skills for a freshly-created card")
		ttlHours    = fs.Int("ttl-hours", 0, "invite lifetime in hours (0 = registry default, 7 days)")
	)
	registryFlag := fs.String("registry-url", cfg.registryURL, "registry base URL")
	webFlag := fs.String("web-url", cfg.webPublicURL, "public web base URL (for the activation link)")
	keycloakFlag := fs.String("keycloak-base", cfg.keycloakBase, "Keycloak base URL (for --owner-user token mint)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg.registryURL = *registryFlag
	cfg.webPublicURL = *webFlag
	cfg.keycloakBase = *keycloakFlag

	// Resolve the inviting Partner's token.
	token := strings.TrimSpace(*ownerToken)
	slug := strings.TrimSpace(*ownerSlug)
	if token == "" {
		if strings.TrimSpace(*ownerUser) == "" || *ownerPass == "" {
			return fmt.Errorf("supply either --owner-token, or --owner-user and --owner-pass to mint one")
		}
		kc := &keycloakClient{base: strings.TrimRight(cfg.keycloakBase, "/"), realm: cfg.realm, client: cfg.clientID}
		kc.http = defaultHTTPClient()
		t, err := kc.MintUserToken(ctx, *ownerUser, *ownerPass)
		if err != nil {
			return fmt.Errorf("mint owner token via direct grant: %w", err)
		}
		token = t
		if slug == "" {
			slug = strings.TrimSpace(*ownerUser) // workspace slug = username (ADR-0017)
		}
	}
	if slug == "" {
		return fmt.Errorf("--owner is required (the inviting Partner's workspace slug) when using --owner-token")
	}

	if err := validateBringOnBoardArgs(*cardID, *cardName); err != nil {
		return err
	}

	pc := newPlatformClient(cfg.registryURL, token)

	// Resolve the card the invite is struck from.
	resolvedCard := strings.TrimSpace(*cardID)
	if resolvedCard == "" {
		// Idempotency: reuse an active card with the same name if one exists,
		// otherwise create it.
		existing, err := findActiveCardByName(ctx, pc, slug, *cardName)
		if err != nil {
			return err
		}
		if existing != "" {
			resolvedCard = existing
			fmt.Printf("• reusing existing card %q (%s)\n", *cardName, resolvedCard)
		} else {
			skills := splitCSV(*cardSkills)
			id, err := pc.CreateCard(ctx, slug, *cardName, strings.TrimSpace(*cardContact), skills)
			if err != nil {
				return fmt.Errorf("create contractor card: %w", err)
			}
			resolvedCard = id
			fmt.Printf("• created contractor card %q (%s)\n", *cardName, resolvedCard)
		}
	}

	// Strike the invitation from the card.
	invID, raw, err := pc.CreateInvitation(ctx, slug, resolvedCard, *ttlHours)
	if err != nil {
		return fmt.Errorf("create invitation: %w", err)
	}
	link := activationLink(cfg.webPublicURL, raw)

	// Verify-after: GET the invitation back and confirm it is pending.
	if err := verifyInvitation(ctx, pc, slug, invID); err != nil {
		return fmt.Errorf("invitation created but verify-after failed: %w", err)
	}

	fmt.Printf("\n✓ invitation %s is pending (struck from card %s)\n", invID, resolvedCard)
	fmt.Printf("\nSend this activation link to the invitee — they name themselves on it:\n\n  %s\n\n", link)
	return nil
}

// validateBringOnBoardArgs enforces exactly one of --card-id / --card-name.
func validateBringOnBoardArgs(cardID, cardName string) error {
	hasID := strings.TrimSpace(cardID) != ""
	hasName := strings.TrimSpace(cardName) != ""
	switch {
	case hasID && hasName:
		return fmt.Errorf("supply only one of --card-id or --card-name")
	case !hasID && !hasName:
		return fmt.Errorf("supply --card-id (existing card) or --card-name (create one)")
	}
	return nil
}

// findActiveCardByName returns the id of an active card matching name, or "".
func findActiveCardByName(ctx context.Context, pc *platformClient, ownerSlug, name string) (string, error) {
	cards, err := pc.ListCards(ctx, ownerSlug)
	if err != nil {
		return "", fmt.Errorf("list cards: %w", err)
	}
	for _, c := range cards {
		if strings.EqualFold(strings.TrimSpace(c.Name), strings.TrimSpace(name)) && c.Status == "active" {
			return c.ID, nil
		}
	}
	return "", nil
}

// verifyInvitation confirms the just-created invitation is present and pending.
func verifyInvitation(ctx context.Context, pc *platformClient, ownerSlug, invID string) error {
	invs, err := pc.ListInvitations(ctx, ownerSlug)
	if err != nil {
		return err
	}
	for _, inv := range invs {
		if inv.ID == invID {
			if inv.Status != "pending" {
				return fmt.Errorf("invitation %s has status %q, expected pending", invID, inv.Status)
			}
			return nil
		}
	}
	return fmt.Errorf("invitation %s not found when reading the owner's invitations back", invID)
}

// splitCSV splits a comma-separated flag value into trimmed, non-empty parts.
func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}
