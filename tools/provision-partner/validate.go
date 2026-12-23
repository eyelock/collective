package main

import (
	"fmt"
	"regexp"
	"strings"
)

// usernamePattern mirrors the registry's invitee-username rule (ADR-0069):
// lowercase letters, digits, underscore and hyphen. Keeping it identical here
// means the tool rejects bad usernames before any Keycloak or DB work, with the
// same shape the product path enforces at activation.
var usernamePattern = regexp.MustCompile(`^[a-z0-9_-]+$`)

const maxUsernameLen = 64

// validateUsername checks a username the tool is about to mint (direct mode) or
// pre-fill. Empty / too-long / malformed are rejected up front.
func validateUsername(username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return fmt.Errorf("username required")
	}
	if len(username) > maxUsernameLen {
		return fmt.Errorf("username too long (%d > %d)", len(username), maxUsernameLen)
	}
	if !usernamePattern.MatchString(username) {
		return fmt.Errorf("username may contain only lowercase letters, digits, _ and -")
	}
	// ADR-0134: the reserved collective-workspace slug must never be a partner
	// username — a partner workspace is slugged by username, so this username
	// would collide with the collective workspace.
	if username == reservedCollectiveSlug {
		return fmt.Errorf("username %q is reserved", username)
	}
	return nil
}

// splitDisplayName splits a free-form display name into the firstName/lastName
// Keycloak stores. The lastName MUST be non-empty — a missing lastName was one
// of the six manual-provisioning failures (Keycloak rejects attribute writes on
// a user whose required profile fields are unset). A single-token name falls
// back to a placeholder surname so the user is always well-formed.
func splitDisplayName(displayName, username string) (first, last string) {
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	parts := strings.Fields(displayName)
	switch len(parts) {
	case 0:
		return username, "Partner"
	case 1:
		// One token: use it as the given name, with a stable placeholder surname
		// so the required lastName is never empty.
		return parts[0], "Partner"
	default:
		return strings.Join(parts[:len(parts)-1], " "), parts[len(parts)-1]
	}
}

// activationLink builds the ADR-0069 self-named activation URL from the raw
// invite token. This is the product entry point — the invitee lands on the
// public showcase and names themselves there.
func activationLink(webPublicURL, rawToken string) string {
	return strings.TrimRight(webPublicURL, "/") + "/public?invite=" + rawToken
}

// partnerAttributes assembles the three JWT attributes every partner token must
// carry (ADR-0010): partner_id, partner_role, collective_id. Missing any of
// these was a manual-provisioning failure — the gateway fails closed without
// partner_id + collective_id (libs/auth), and downstream RBAC keys on the slug.
// Keycloak stores attributes as string lists, hence the []string values.
func partnerAttributes(partnerID, collectiveSlug string) map[string][]string {
	return map[string][]string{
		"partner_id":    {partnerID},
		"partner_role":  {"partner"},
		"collective_id": {collectiveSlug},
	}
}
