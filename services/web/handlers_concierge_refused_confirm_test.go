package main

import (
	"strings"
	"testing"
)

// The concierge answers a tool's refusal of a confirmed change as "refused"
// with the platform's reason. The card shows that reason.
func TestConciergeToolConfirm_RefusedChangeShowsThePlatformsReason(t *testing.T) {
	const reason = "only an admin can change a role"
	_, body := confirmChange(t, "invite_or_assign_role", `{"status":"refused","reason":"`+reason+`"}`)

	if !strings.Contains(body, reason) || !strings.Contains(body, "Not completed.") {
		t.Errorf("thread = %s", body)
	}
}
