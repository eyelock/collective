// Marketplace pure logic (ADR-0133 §4, S8, #349; capability derivation +
// fail-closed rendering per ADR-0147:88-90 and issue #421) — kept free of
// HTTP and SQL so the permission-card derivation and status gates are
// unit-testable in isolation (mirrors agent_nominations_logic.go).
package main

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// importProvenance is the "installed/imported from X" line ADR-0147/0152
// both name as display-only provenance — never a foreign key the runtime
// resolves through. Populated from skill_external_imports for an externally
// imported skill; nil for a natively-authored one.
type importProvenance struct {
	SourceURL      string
	ResolvedCommit string
	ImportedAt     string // RFC3339
}

// scriptFencePattern flags a fenced code block tagged with an interpreter
// that would actually execute if run — the real "this skill bundles a
// script" signal ADR-0147:88-90 names as missing, versus a skill that merely
// *shows* code as documentation. Matches the languages an agent runtime is
// realistically asked to shell out to.
var scriptFencePattern = regexp.MustCompile("(?im)^```\\s*(bash|sh|shell|zsh|python|py|ruby|perl|powershell|pwsh|node|javascript|js|ts|typescript)\\b")

// networkBodyPattern flags body content that reads as making an outbound
// network call — a second, independent signal from the declared allowed-tools
// list, since a skill's instructions can name curl/fetch/requests without
// ever declaring a tool for it.
var networkBodyPattern = regexp.MustCompile(`(?i)\b(curl|wget|fetch\(|requests\.(get|post)|axios\.|urllib|http\.(get|post))\b`)

// networkToolPattern flags an allowed-tools entry that is network-capable by
// name, including a Bash grant scoped to a network binary (e.g. "Bash(curl:*)").
var networkToolPattern = regexp.MustCompile(`(?i)(webfetch|websearch|curl|wget)`)

// permissionCard turns a skill's real, derivable capability signals into the
// plain-English "this skill can:" bullets shown before install (ADR-0133 §4).
// Three signals are combined — allowed-tools frontmatter (the original,
// reliable-but-partial signal), the decrypted body's own content (bundled
// scripts + network calls neither declared nor scanned-for before now), and
// import provenance (ADR-0152) — and the shield's own state gates all of it:
// an incomplete or absent scan is stated explicitly, first, never silently
// rendered as an empty/clean-looking card (ADR-0147:88-90's fail-closed gap).
func permissionCard(frontmatter []byte, body, shieldStatus string, imported *importProvenance) []string {
	var card []string
	card = append(card, shieldStatusLines(shieldStatus)...)

	tools := allowedTools(frontmatter)
	for _, t := range tools {
		card = append(card, fmt.Sprintf("use the %s tool", t))
	}
	if scriptFencePattern.MatchString(body) {
		card = append(card, "runs bundled scripts (shell/code) as part of its instructions")
	}
	if networkAccess(tools, body) {
		card = append(card, "can access the network")
	}
	if imported != nil {
		card = append(card, fmt.Sprintf("imported from %s @ %s (fetched %s)",
			imported.SourceURL, shortSHA(imported.ResolvedCommit), imported.ImportedAt))
	}
	return card
}

// shieldStatusLines states the security shield's own state as a leading
// bullet whenever it isn't a clean pass — "unscanned" and "clean" must never
// look the same, and a flagged/inconclusive result must never be silently
// dropped just because the rest of the card has nothing else to say.
func shieldStatusLines(status string) []string {
	switch status {
	case "clean":
		return nil
	case "flagged", "inconclusive":
		return []string{"security scan flagged this skill — review the findings before installing"}
	default: // "" (never scanned), "queued", "running"
		return []string{"capabilities not fully verified — security scan has not completed"}
	}
}

// networkAccess reports whether either signal — a network-capable declared
// tool, or the body itself naming a network call — is present.
func networkAccess(tools []string, body string) bool {
	for _, t := range tools {
		if networkToolPattern.MatchString(t) {
			return true
		}
	}
	return networkBodyPattern.MatchString(body)
}

// shortSHA trims a full git commit SHA to its conventional 7-char display
// form; anything already shorter (or empty) passes through unchanged.
func shortSHA(sha string) string {
	if len(sha) <= 7 {
		return sha
	}
	return sha[:7]
}

// allowedTools extracts the agentskills.io `allowed-tools` frontmatter value.
func allowedTools(frontmatter []byte) []string {
	if len(frontmatter) == 0 {
		return nil
	}
	var fm map[string]any
	if err := json.Unmarshal(frontmatter, &fm); err != nil {
		return nil
	}
	return stringOrStringList(fm["allowed-tools"])
}

// stringOrStringList normalizes a frontmatter value that may be a single
// string or a list of strings (the shape skillspec's isStringOrStringList
// validates but doesn't itself extract).
func stringOrStringList(v any) []string {
	switch t := v.(type) {
	case string:
		if t == "" {
			return nil
		}
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			if s, ok := e.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// canDecideInstallRequest reports whether a pending request may be
// approved/declined by the given decider — the source skill's own owner
// (skill:write on its workspace) already gates this at the handler level, so
// the only pure guard left is the status itself.
func canDecideInstallRequest(status string) (bool, string) {
	if status != "pending" {
		return false, "this request has already been decided"
	}
	return true, ""
}
