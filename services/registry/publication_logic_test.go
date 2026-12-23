package main

import "testing"

func TestCollectivePublicBase(t *testing.T) {
	cases := []struct {
		name string
		base string
		slug string
		want string
	}{
		{"swap subdomain to collective host", "https://c0.collectives.eyelock.net", "c1", "https://c1.collectives.eyelock.net"},
		{"primary slug is a no-op-equivalent", "https://c0.collectives.eyelock.net", "c0", "https://c0.collectives.eyelock.net"},
		{"trailing slash trimmed", "https://c0.collectives.eyelock.net/", "c1", "https://c1.collectives.eyelock.net"},
		{"port preserved", "https://c0.example.net:8443", "team", "https://team.example.net:8443"},
		{"dev localhost has no subdomain — unchanged", "http://localhost:7101", "c1", "http://localhost:7101"},
		{"bare host (no dot) — unchanged", "http://registry:7101", "c1", "http://registry:7101"},
		{"empty slug — unchanged", "https://c0.collectives.eyelock.net", "", "https://c0.collectives.eyelock.net"},
		{"unparseable — unchanged", "://nope", "c1", "://nope"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := collectivePublicBase(tc.base, tc.slug); got != tc.want {
				t.Errorf("collectivePublicBase(%q, %q) = %q, want %q", tc.base, tc.slug, got, tc.want)
			}
		})
	}
}
