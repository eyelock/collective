package main

import (
	"strings"
	"testing"
)

func TestCanNominateAgent(t *testing.T) {
	if ok, _ := canNominateAgent(ownerScopePartner, false, false); !ok {
		t.Error("an active partner-owned agent with a free name should be nominable")
	}
	if ok, reason := canNominateAgent(ownerScopeCollective, false, false); ok {
		t.Errorf("a collective-owned agent should not be nominable (reason %q)", reason)
	}
	if ok, _ := canNominateAgent(ownerScopePartner, true, false); ok {
		t.Error("a withdrawn agent should not be nominable")
	}
	// A per-partner template copy (ADR-0095) shares its name with the collective
	// template — already represented, so not nominable even though it is an
	// active partner-owned agent.
	if ok, reason := canNominateAgent(ownerScopePartner, false, true); ok {
		t.Error("an agent whose name already exists at the collective should not be nominable")
	} else if !strings.Contains(reason, "already") {
		t.Errorf("reason should explain the name is already represented, got %q", reason)
	}
}

func TestAgentIsPrivate(t *testing.T) {
	cases := []struct {
		name string
		acls []aclRow
		want bool
	}{
		{"no acl rows is owner-only → private", nil, true},
		{"open grant → not private", []aclRow{{Subject: "open", Level: "full"}}, false},
		{"collective grant → not private", []aclRow{{Subject: "collective", Level: "bounded"}}, false},
		// A partner-specific share is a deliberate, narrow grant — not collective
		// reach — so the agent is still private for the promotion guard (#257).
		{"only partner-specific shares → private", []aclRow{{Subject: "partner:11111111-1111-1111-1111-111111111111", Level: "full"}}, true},
		{"partner share plus open → not private", []aclRow{
			{Subject: "partner:11111111-1111-1111-1111-111111111111", Level: "full"},
			{Subject: "open", Level: "full"},
		}, false},
		// The guard is deliberately subject-based (#257 spec: "no row with subject
		// open or collective"), not level-aware: an open row of any level — even
		// denied — counts as a shared-subject row, so the agent is not private.
		// Harmless: promotion retains the open=denied row, so it stays closed either way.
		{"open=denied still has an open subject → not private", []aclRow{{Subject: "open", Level: "denied"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentIsPrivate(tc.acls); got != tc.want {
				t.Errorf("agentIsPrivate(%v) = %v, want %v", tc.acls, got, tc.want)
			}
		})
	}
}

func TestCleanAgentNominationRationale(t *testing.T) {
	if _, err := cleanAgentNominationRationale(strings.Repeat("x", maxRationaleLen+1)); err == nil {
		t.Error("over-long rationale should fail")
	}
	if got, _ := cleanAgentNominationRationale("  promote me  "); got != "promote me" {
		t.Errorf("got %q", got)
	}
}
