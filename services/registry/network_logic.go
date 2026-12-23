// Associate-network pure logic (ADR-0077). Validation + state-machine guards,
// kept free of HTTP and SQL so the decision branches are unit-testable in
// isolation.
package main

import (
	"fmt"
	"strings"
)

// The only edge tier (ADR-0077): the durable Associate relationship. Full
// Partner is collective-level standing, never an edge tier; a Contractor is a
// card (contractor_cards), not an edge.
const tierAssociate = "associate"

const maxAnnotationLen = 2000

// cleanAnnotation trims and length-bounds a Partner's private note on an edge
// (FR6). Empty is allowed (clears the note); over-long is rejected.
func cleanAnnotation(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) > maxAnnotationLen {
		return "", fmt.Errorf("annotation too long (%d > %d)", len(s), maxAnnotationLen)
	}
	return s, nil
}

// canNominate reports whether an edge member may be nominated for full Partner
// membership (FR63). Only an active Associate qualifies.
func canNominate(edgeTier, edgeStatus string) (bool, string) {
	if edgeStatus != edgeStatusActive {
		return false, "network membership is not active"
	}
	if edgeTier != tierAssociate {
		return false, "only an Associate can be nominated for Partner membership"
	}
	return true, ""
}

const (
	edgeStatusActive  = "active"
	edgeStatusRemoved = "removed"
)
