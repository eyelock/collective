package main

import "testing"

// shortDate is the stream date-column helper (ADR-0073 row disambiguation): it
// clips a stored timestamp to its calendar date, matching the web tier's
// absolute+muted timestamp convention, and stays silent on empty/garbage.
func TestShortDate(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{"2026-06-04T08:33:00Z", "2026-06-04"},
		{"2026-06-04T08:33:00.123456789Z", "2026-06-04"},
		{"2026-06-04T08:33:00+01:00", "2026-06-04"},
		{"2026-06-04", "2026-06-04"}, // already date-only
		{"", ""},
		{"not-a-date", ""},
		{nil, ""},
		{42, ""}, // non-string
	}
	for _, c := range cases {
		if got := shortDate(c.in); got != c.want {
			t.Errorf("shortDate(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestIsLocalURL(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"/", true},
		{"/profile?tab=data", true},
		{"/workspace/agents", true},
		{"", false},
		{"https://evil.example", false},
		{"//evil.example", false},  // protocol-relative
		{"/\\evil.example", false}, // browser-normalised to //
		{"profile", false},         // relative
		{"/\t/evil.example", false},
		{"/\r\n/evil.example", false},
		{"/profile\x00", false},
		{"/profile\x7f", false},
		{"/./\\evil.example", false},
		{"/a/../\\evil.example", false},
		{"/profile\\data", false},
		{"javascript:alert(1)", false},
		{"/a/../profile?tab=data", true},
		{"/search?q=a%20b#top", true},
		{`\\evil.example`, false},
		{" //evil.example", false},
		{"https:evil.example", false},
		{"/%2F%2Fevil.example", true}, // stays encoded, so still a path here
	}
	for _, c := range cases {
		if got := isLocalURL(c.in); got != c.want {
			t.Errorf("isLocalURL(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}
