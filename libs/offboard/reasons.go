// Package offboard holds the member offboarding vocabulary that the gateway and
// the registry share (ADR-0144).
package offboard

import (
	"slices"
	"strings"
)

// deactivationReasons mirrors the database type member_deactivation_reason.
var deactivationReasons = []string{
	"voluntary_departure",
	"misconduct",
	"inactivity",
	"gdpr_request",
	"other",
}

// ValidDeactivationReason reports whether a member can be deactivated for reason.
// Check it before changing anything: the database refuses any other value only
// when the audit row is written, after the member is already deactivated.
func ValidDeactivationReason(reason string) bool {
	return slices.Contains(deactivationReasons, reason)
}

// UnknownDeactivationReasonMessage tells a caller which reasons are accepted.
func UnknownDeactivationReasonMessage() string {
	return "reason_category must be one of: " + strings.Join(deactivationReasons, ", ")
}
