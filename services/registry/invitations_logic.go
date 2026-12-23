package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	inviteTokenBytes = 32 // 256 bits of entropy — a single-use bearer secret
	maxUsernameLen   = 64
	defaultInviteTTL = 7 * 24 * time.Hour
)

// Invitation tiers. A workspace-scoped invite is always 'associate' (ADR-0077:
// brings a Partner's card on board). A collective-scoped invite is 'partner'
// (ADR-0120: a collective admin invites a full member directly — no card, no
// originating workspace, no introducer edge).
const tierPartner = "partner"

const (
	inviteStatusPending  = "pending"
	inviteStatusAccepted = "accepted"
	inviteStatusRevoked  = "revoked"
	inviteStatusExpired  = "expired"
)

// generateInviteToken returns a high-entropy raw token (sent to the invitee)
// and its sha256 hash (the only thing stored — the raw is never persisted).
func generateInviteToken() (raw, hash string, err error) {
	buf := make([]byte, inviteTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw = hex.EncodeToString(buf)
	return raw, hashInviteToken(raw), nil
}

// hashInviteToken is the deterministic hash used for both storage and lookup.
func hashInviteToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

// validateBringOnBoard checks the inputs for bringing a card on board (ADR-0077):
// minting an Associate FROM a contractor card. This workspace lane is
// associate-only — a Contractor is a card, not an invited identity — and must
// name the card it is struck from. (The collective lane, ADR-0120, mints a
// Partner with no card; see CreateCollectiveInvitation.) The invitee supplies
// their own username on activation (ADR-0069).
func validateBringOnBoard(cardID string) error {
	if strings.TrimSpace(cardID) == "" {
		return fmt.Errorf("a card id is required to bring someone on board")
	}
	return nil
}

// usernamePattern mirrors the public activation form: lowercase letters, digits,
// underscore and hyphen. Keeps minted partner usernames URL- and handle-safe.
var usernamePattern = regexp.MustCompile(`^[a-z0-9_-]+$`)

// inviteEmailPattern is a deliberately loose sanity check (Keycloak does the
// authoritative validation): non-empty local + @ + dotted domain.
var inviteEmailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// validInviteEmail reports whether s is a plausible email for a Partner invite
// (ADR-0120). Keycloak rejects a truly malformed one at user-create regardless.
func validInviteEmail(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && len(s) <= 320 && inviteEmailPattern.MatchString(s)
}

// validateInviteeUsername checks the username an invitee supplies at activation
// (ADR-0069). Empty / too-long / malformed are rejected before any DB work.
func validateInviteeUsername(username string) error {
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
	// ADR-0134: the reserved collective-workspace slug is not an allowed username —
	// a partner workspace is slugged by username (AcceptInvitation), so this would
	// collide with the collective workspace.
	if username == reservedCollectiveSlug {
		return fmt.Errorf("username %q is reserved", username)
	}
	return nil
}

// canAcceptInvite reports whether an invitation in the given state may be
// accepted, and whether it should be lazily marked expired.
func canAcceptInvite(status string, expiresAt, now time.Time) (ok bool, expired bool, reason string) {
	if status != inviteStatusPending {
		return false, false, "invitation is " + status
	}
	if !now.Before(expiresAt) {
		return false, true, "invitation has expired"
	}
	return true, false, ""
}
