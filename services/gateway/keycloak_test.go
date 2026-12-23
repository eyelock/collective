package main

import "testing"

// splitName must produce Keycloak-safe first/last names — the person-name
// validator rejects punctuation (parentheses, etc.), which a free-form display
// name can contain (ADR-0120).
func TestSplitName(t *testing.T) {
	cases := []struct {
		display, fallback, first, last string
	}{
		{"Jane Smith", "jsmith", "Jane", "Smith"},
		{"New Partner (e2e-55)", "np", "New Partner", "e2e-55"}, // parens stripped, hyphen kept
		{"Madonna", "m", "Madonna", "Member"},                   // single token → placeholder surname
		{"", "dana", "dana", "Member"},                          // blank → fallback
		{"(((", "fallbackuser", "fallbackuser", "Member"},       // all-punctuation → fallback
		{"O'Brien de la Cruz", "x", "O'Brien de la", "Cruz"},    // apostrophe kept
	}
	for _, c := range cases {
		first, last := splitName(c.display, c.fallback)
		if first != c.first || last != c.last {
			t.Errorf("splitName(%q,%q) = (%q,%q), want (%q,%q)", c.display, c.fallback, first, last, c.first, c.last)
		}
	}
}

// configured() gates the accept path — an absent secret must fail honestly
// rather than mint a dead-end account.
func TestKCConfigured(t *testing.T) {
	if newKCClient("http://kc", "collective-provisioner", "").Configured() {
		t.Error("empty secret must report not configured")
	}
	if !newKCClient("http://kc", "collective-provisioner", "s3cret").Configured() {
		t.Error("a present secret must report configured")
	}
}
