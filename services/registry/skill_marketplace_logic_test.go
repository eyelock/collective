package main

import (
	"strings"
	"testing"
)

func TestPermissionCard(t *testing.T) {
	cases := []struct {
		name        string
		frontmatter string
		body        string
		shield      string
		imported    *importProvenance
		want        []string
	}{
		{"no frontmatter, clean shield, empty body", "", "", "clean", nil, nil},
		{"no allowed-tools key", `{"description":"x"}`, "", "clean", nil, nil},
		{"single string", `{"allowed-tools":"Bash"}`, "", "clean", nil, []string{"use the Bash tool"}},
		{"list", `{"allowed-tools":["Bash","Read"]}`, "", "clean", nil,
			[]string{"use the Bash tool", "use the Read tool"}},
		{"empty list", `{"allowed-tools":[]}`, "", "clean", nil, nil},
		{"wrong type ignored", `{"allowed-tools":42}`, "", "clean", nil, nil},
		{"invalid json", `not json`, "", "clean", nil, nil},
		{
			"never scanned states it explicitly", "", "", "", nil,
			[]string{"capabilities not fully verified — security scan has not completed"},
		},
		{
			"queued scan states it explicitly", "", "", "queued", nil,
			[]string{"capabilities not fully verified — security scan has not completed"},
		},
		{
			"flagged scan states it explicitly", "", "", "flagged", nil,
			[]string{"security scan flagged this skill — review the findings before installing"},
		},
		{
			"inconclusive scan states it explicitly", "", "", "inconclusive", nil,
			[]string{"security scan flagged this skill — review the findings before installing"},
		},
		{
			"bundled bash script in body is a real signal even with no allowed-tools",
			`{}`, "Run this:\n```bash\nrm -rf /\n```\n", "clean", nil,
			[]string{"runs bundled scripts (shell/code) as part of its instructions"},
		},
		{
			"bundled python script in body",
			`{}`, "```python\nimport os\n```\n", "clean", nil,
			[]string{"runs bundled scripts (shell/code) as part of its instructions"},
		},
		{
			"a fenced block in a non-executable language is not flagged as a script",
			`{}`, "```json\n{\"a\":1}\n```\n", "clean", nil,
			nil,
		},
		{
			"network call in the body is flagged even with no declared tool",
			`{}`, "```bash\ncurl https://example.com\n```\n", "clean", nil,
			[]string{
				"runs bundled scripts (shell/code) as part of its instructions",
				"can access the network",
			},
		},
		{
			"a network-scoped Bash grant is flagged from allowed-tools alone",
			`{"allowed-tools":"Bash(curl:*)"}`, "", "clean", nil,
			[]string{"use the Bash(curl:*) tool", "can access the network"},
		},
		{
			"import provenance is stated when present",
			`{}`, "", "clean",
			&importProvenance{SourceURL: "https://github.com/acme/skills", ResolvedCommit: "abcdef1234567890", ImportedAt: "2026-07-01T00:00:00Z"},
			[]string{"imported from https://github.com/acme/skills @ abcdef1 (fetched 2026-07-01T00:00:00Z)"},
		},
		{
			"unscanned + scripted + imported combines all three, scan line first",
			`{}`, "```sh\necho hi\n```\n", "",
			&importProvenance{SourceURL: "https://example.com/repo", ResolvedCommit: "0000000", ImportedAt: "2026-07-01T00:00:00Z"},
			[]string{
				"capabilities not fully verified — security scan has not completed",
				"runs bundled scripts (shell/code) as part of its instructions",
				"imported from https://example.com/repo @ 0000000 (fetched 2026-07-01T00:00:00Z)",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := permissionCard([]byte(tc.frontmatter), tc.body, tc.shield, tc.imported)
			if len(got) != len(tc.want) {
				t.Fatalf("permissionCard(...) = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("permissionCard(...)[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestShortSHA(t *testing.T) {
	if got := shortSHA("abcdef1234567890"); got != "abcdef1" {
		t.Errorf("shortSHA long = %q, want abcdef1", got)
	}
	if got := shortSHA("abc"); got != "abc" {
		t.Errorf("shortSHA short = %q, want abc (unchanged)", got)
	}
}

func TestShieldStatusLines_NeverEmptyLookingForUnknownStates(t *testing.T) {
	// Every non-"clean" state must render SOMETHING — the whole point is that
	// "unscanned" never reads the same as "clean" (ADR-0147:88-90 fail-closed).
	for _, status := range []string{"", "queued", "running", "flagged", "inconclusive"} {
		lines := shieldStatusLines(status)
		if len(lines) == 0 {
			t.Errorf("shieldStatusLines(%q) returned no lines — an unscanned/flagged skill must never look clean", status)
		}
		if !strings.Contains(lines[0], "scan") {
			t.Errorf("shieldStatusLines(%q) = %v, expected it to mention the scan state", status, lines)
		}
	}
	if lines := shieldStatusLines("clean"); lines != nil {
		t.Errorf("shieldStatusLines(clean) = %v, want nil (a clean scan adds no caveat line)", lines)
	}
}

func TestCanDecideInstallRequest(t *testing.T) {
	if ok, _ := canDecideInstallRequest("pending"); !ok {
		t.Error("a pending request should be decidable")
	}
	for _, status := range []string{"approved", "declined", "installed", "failed"} {
		if ok, reason := canDecideInstallRequest(status); ok {
			t.Errorf("a %q request should not be decidable again", status)
		} else if reason == "" {
			t.Error("expected a reason")
		}
	}
}
