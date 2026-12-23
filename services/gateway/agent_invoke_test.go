package main

import (
	"strings"
	"testing"
)

func TestAgentIdentityPreamble_GroundsOwnerAndEscalation(t *testing.T) {
	got := agentIdentityPreamble(registryAgent{
		Name:          "home-health-advisor",
		OwnerPartner:  "00000000-0000-0000-0000-000000000004",
		OwnerUsername: "noor",
	})
	for _, want := range []string{`"home-health-advisor"`, "noor", "review", "consultancy"} {
		if !strings.Contains(got, want) {
			t.Errorf("preamble missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "00000000-0000") {
		t.Errorf("preamble leaks partner UUID:\n%s", got)
	}
}

func TestAgentIdentityPreamble_EmptyWithoutUsername(t *testing.T) {
	// No username → no preamble at all; the partner UUID must never surface.
	got := agentIdentityPreamble(registryAgent{
		Name:         "orphan-agent",
		OwnerPartner: "00000000-0000-0000-0000-000000000004",
	})
	if got != "" {
		t.Errorf("expected empty preamble, got:\n%s", got)
	}
}
