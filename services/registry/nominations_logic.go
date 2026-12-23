package main

import (
	"fmt"
	"strings"
)

const maxRationaleLen = 2000

// cleanRationale trims + bounds the nominator's rationale (optional, FR63).
func cleanRationale(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) > maxRationaleLen {
		return "", fmt.Errorf("rationale too long (%d > %d)", len(s), maxRationaleLen)
	}
	return s, nil
}

const (
	nominationPending  = "pending"
	nominationApproved = "approved"
	nominationDeclined = "declined"
)

// canResolveNomination guards approve/decline (FR63) — only a pending
// nomination can be resolved.
func canResolveNomination(status string) (bool, string) {
	if status != nominationPending {
		return false, "nomination is already " + status
	}
	return true, ""
}
