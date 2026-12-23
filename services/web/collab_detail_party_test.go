package main

// ADR-0084: on a review or consultancy, EITHER party may bring their own crates,
// so the bind controls show for whichever side the viewer is. These guards pick
// the viewer out of the two-human party set the gateway read exposes.

import "testing"

func TestReviewViewerIsParty(t *testing.T) {
	other := "22222222-2222-2222-2222-222222222222"
	cases := []struct {
		name          string
		asker, target string
		sess          *session
		want          bool
	}{
		{"asker is viewer", tPartner, other, testSession(), true},
		{"target is viewer", other, tPartner, testSession(), true},
		{"neither", other, other, testSession(), false},
		{"nil session", tPartner, other, nil, false},
		{"empty partner id", tPartner, other, &session{}, false},
	}
	for _, c := range cases {
		resp := map[string]any{"asker_partner": c.asker, "target_partner": c.target}
		if got := reviewViewerIsParty(resp, c.sess); got != c.want {
			t.Errorf("%s: reviewViewerIsParty = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestConsultancyViewerIsParty(t *testing.T) {
	other := "22222222-2222-2222-2222-222222222222"
	cases := []struct {
		name             string
		provider, client string
		sess             *session
		want             bool
	}{
		{"provider is viewer", tPartner, other, testSession(), true},
		{"client is viewer", other, tPartner, testSession(), true},
		{"neither", other, other, testSession(), false},
		{"nil session", tPartner, other, nil, false},
	}
	for _, c := range cases {
		resp := map[string]any{"provider_partner": c.provider, "client_partner": c.client}
		if got := consultancyViewerIsParty(resp, c.sess); got != c.want {
			t.Errorf("%s: consultancyViewerIsParty = %v, want %v", c.name, got, c.want)
		}
	}
}
