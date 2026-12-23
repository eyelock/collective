package main

import "testing"

func TestSLABreachParties(t *testing.T) {
	const provider, client = "prov", "cli"
	str := func(s string) *string { return &s }

	cases := []struct {
		name                   string
		lastAuthor             *string
		wantOwing, wantWaiting string
	}{
		{"no turns yet — provider owes the first turn", nil, provider, client},
		{"last turn by provider — client owes next", str(provider), client, provider},
		{"last turn by client — provider owes next", str(client), provider, client},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			owing, waiting := slaBreachParties(provider, client, c.lastAuthor)
			if owing != c.wantOwing || waiting != c.wantWaiting {
				t.Errorf("got owing=%s waiting=%s, want owing=%s waiting=%s", owing, waiting, c.wantOwing, c.wantWaiting)
			}
		})
	}
}
