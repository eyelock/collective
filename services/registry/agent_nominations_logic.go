// Agent ownership-transfer nominations (ADR-0109) — pure logic. The guards that
// decide whether an agent may be offered up and whether a nomination may be
// resolved, kept free of HTTP and SQL so the branches are unit-testable in
// isolation (mirrors nominations_logic.go).
package main

import (
	"fmt"
	"strings"
)

// cleanAgentNominationRationale trims + bounds the owner's rationale (optional,
// reuses the partner-nomination bound).
func cleanAgentNominationRationale(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) > maxRationaleLen {
		return "", fmt.Errorf("rationale too long (%d > %d)", len(s), maxRationaleLen)
	}
	return s, nil
}

// canNominateAgent reports whether an agent may be nominated for collective
// ownership (#235). Only an active, partner-owned agent whose name is still free
// at the collective qualifies — a collective-owned agent is already there, a
// withdrawn one is gone, and a per-partner template copy (ADR-0095) shares its
// name with the collective template it came from, so it is already represented
// (promoting it could never succeed — the flip would trip the ADR-0094 partial
// unique index).
func canNominateAgent(ownerScope string, withdrawn, collectiveNameTaken bool) (bool, string) {
	if withdrawn {
		return false, "a withdrawn agent cannot be nominated"
	}
	if ownerScope != ownerScopePartner {
		return false, "only a partner-owned agent can be nominated for collective ownership"
	}
	if collectiveNameTaken {
		return false, "a collective agent of that name already exists — it is already represented in the collective"
	}
	return true, ""
}

const (
	ownerScopePartner    = "partner"
	ownerScopeCollective = "collective"
)

// agentIsPrivate reports whether an agent's ACL set confers no collective-wide
// reach — no "open" or "collective" row (the shared-subject set, agent_acls.go
// validACLSubject). Such an agent is owner-only, plus any partner-specific
// shares the owner deliberately minted. Promotion retains ACLs verbatim and
// nulls the owner, so a private agent stays closed across the flip; the #257
// guard makes nominating one a conscious choice rather than a stray click.
func agentIsPrivate(acls []aclRow) bool {
	for _, a := range acls {
		if a.Subject == "open" || a.Subject == "collective" {
			return false
		}
	}
	return true
}
