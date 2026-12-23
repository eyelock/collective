// Package skillspec validates SKILL.md documents against the agentskills.io
// specification as adopted by the Collective platform (ADR-0062, ADR-0081).
//
// It is the conformance set in code: pure, I/O-free, and exhaustively
// table-tested. The platform enforces it at two boundaries — skill create/update
// in the registry, and bundle assembly at export — so a Collective bundle never
// ships a skill that a downstream YNH harness would choke on.
//
// A SKILL.md is YAML frontmatter (delimited by `---` fences) followed by a
// markdown body. The Collective also stores skills in decomposed form
// (name slug + frontmatter object + body); ValidateParts validates that form
// without re-serialising, and Validate handles the full byte document.
//
// Severity model:
//   - Error   — the skill is non-conformant and must be rejected / excluded.
//   - Warning — accepted, but surfaced; covers forward-compat (unknown keys)
//     and spec guidance (overlong descriptions).
package skillspec

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Field-length caps and naming rules adopted from the agentskills.io spec
// reference. These are the spec in numbers — changing one is a spec change.
const (
	MaxNameLen          = 64
	MaxDescriptionLen   = 1024
	MaxCompatibilityLen = 500
	// DescriptionHintLen is the catalog-budget guidance threshold (spec note:
	// keep descriptions short for large skill collections). Over it = warning.
	DescriptionHintLen = 130
)

// nameRe is the kebab-case constraint: lowercase a-z / 0-9 segments joined by
// single hyphens, no leading/trailing/double hyphens.
var nameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// utf8BOM is the 3-byte UTF-8 byte-order mark some editors prepend to a file.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// knownKeys are the frontmatter keys the spec defines plus the Collective's
// reserved keys (injected at assembly time). Anything else is unknown → warning,
// never an error: the platform round-trips unknown keys verbatim for forward
// compatibility (track-d frontmatter model).
var knownKeys = map[string]bool{
	// agentskills.io spec-defined
	"name":          true,
	"description":   true,
	"license":       true,
	"compatibility": true,
	"metadata":      true,
	"allowed-tools": true,
	// Collective-reserved (ADR-0062)
	"collective-plugin": true,
	"collective-acl":    true,
}

// Severity classifies a finding.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Finding is one conformance result against a named field.
type Finding struct {
	Field    string   `json:"field"`
	Message  string   `json:"message"`
	Severity Severity `json:"severity"`
}

// Result is the outcome of validating one skill.
type Result struct {
	Findings []Finding `json:"findings"`
	// NormalizedName is the kebab-cased form of the name when the supplied name
	// was only mechanically off (e.g. "Property Law" → "property-law"). Empty
	// when the name was already conformant or is unfixable by casing alone.
	NormalizedName string `json:"normalized_name,omitempty"`
}

// OK reports whether the skill is conformant — i.e. has no error-severity
// findings. Warnings do not make a skill non-OK.
func (r Result) OK() bool {
	for _, f := range r.Findings {
		if f.Severity == SeverityError {
			return false
		}
	}
	return true
}

// Errors returns only the error-severity findings.
func (r Result) Errors() []Finding { return r.bySeverity(SeverityError) }

// Warnings returns only the warning-severity findings.
func (r Result) Warnings() []Finding { return r.bySeverity(SeverityWarning) }

func (r Result) bySeverity(s Severity) []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Severity == s {
			out = append(out, f)
		}
	}
	return out
}

// Summary renders the error findings as one honest line, keyed by field, with no
// jargon. Suitable for the `reason` field of a 400 or a CLI line. Empty when OK.
func (r Result) Summary() string {
	errs := r.Errors()
	if len(errs) == 0 {
		return ""
	}
	parts := make([]string, len(errs))
	for i, f := range errs {
		parts[i] = fmt.Sprintf("%s: %s", f.Field, f.Message)
	}
	return strings.Join(parts, "; ")
}

// SplitFrontmatter separates a raw SKILL.md document into its `---`-fenced
// YAML frontmatter text and body — exported for callers that need the pieces
// separately (e.g. an external-import path that decodes frontmatter into a
// map before re-validating with ValidateParts, ADR-0149) rather than just a
// pass/fail Result.
func SplitFrontmatter(doc []byte) (fmText string, body []byte, ok bool) {
	return splitFrontmatter(doc)
}

// Validate parses a full SKILL.md document (frontmatter + body) and returns
// structured findings. The slug is the directory/name the skill is stored under;
// pass "" to skip the name-matches-directory check (R5). Validate never panics
// on garbage input.
func Validate(skillmd []byte, slug string) Result {
	fmText, body, ok := splitFrontmatter(skillmd)
	if !ok {
		return Result{Findings: []Finding{{
			Field:    "frontmatter",
			Message:  "missing the --- frontmatter block at the top of the file",
			Severity: SeverityError,
		}}}
	}

	var fm map[string]any
	if err := yaml.Unmarshal([]byte(fmText), &fm); err != nil {
		return Result{Findings: []Finding{{
			Field:    "frontmatter",
			Message:  "is not valid YAML",
			Severity: SeverityError,
		}}}
	}
	if fm == nil {
		fm = map[string]any{}
	}

	name, _ := fm["name"].(string)
	return ValidateParts(name, fm, body, slug)
}

// ValidateParts validates a skill held in the platform's decomposed form: the
// name slug, the frontmatter as a decoded map, and the raw body. This is the
// form the registry stores and is the canonical entry point for the create /
// update handlers. frontmatter may be nil. ValidateParts never panics.
//
// The name is taken from the `name` frontmatter key when present and non-empty,
// otherwise from slug. Both are reconciled against each other (R5).
func ValidateParts(name string, frontmatter map[string]any, body []byte, slug string) Result {
	if frontmatter == nil {
		frontmatter = map[string]any{}
	}
	var r Result

	// Resolve the effective name: frontmatter `name` wins, else the slug.
	if fmName, ok := frontmatter["name"].(string); ok && strings.TrimSpace(fmName) != "" {
		name = strings.TrimSpace(fmName)
	}

	// --- name ---------------------------------------------------------------
	if name == "" {
		r.add("name", "is required", SeverityError)
	} else {
		if !nameRe.MatchString(name) {
			r.add("name", "must be lowercase letters, numbers, and single hyphens (e.g. property-law)", SeverityError)
			if norm := normalizeName(name); norm != "" && norm != name {
				r.NormalizedName = norm
			}
		}
		if len(name) > MaxNameLen {
			r.add("name", fmt.Sprintf("must be %d characters or fewer", MaxNameLen), SeverityError)
		}
		// R5: name must match the directory/slug it is stored under.
		if slug != "" && name != slug {
			r.add("name", fmt.Sprintf("must match its directory name %q", slug), SeverityError)
		}
	}

	// --- description --------------------------------------------------------
	if desc, present := frontmatter["description"]; present {
		s, isStr := desc.(string)
		switch {
		case !isStr:
			r.add("description", "must be text", SeverityError)
		case strings.TrimSpace(s) == "":
			r.add("description", "is required", SeverityError)
		default:
			if len(s) > MaxDescriptionLen {
				r.add("description", fmt.Sprintf("must be %d characters or fewer", MaxDescriptionLen), SeverityError)
			} else if len(s) > DescriptionHintLen {
				r.add("description", fmt.Sprintf("is over %d characters — shorter descriptions read better in the skill catalog", DescriptionHintLen), SeverityWarning)
			}
		}
	} else {
		r.add("description", "is required", SeverityError)
	}

	// --- optional typed fields ---------------------------------------------
	if v, present := frontmatter["license"]; present {
		if _, ok := v.(string); !ok {
			r.add("license", "must be text", SeverityError)
		}
	}
	if v, present := frontmatter["compatibility"]; present {
		if n := compatibilityLen(v); n < 0 {
			r.add("compatibility", "must be text or a list of text", SeverityError)
		} else if n > MaxCompatibilityLen {
			r.add("compatibility", fmt.Sprintf("must be %d characters or fewer", MaxCompatibilityLen), SeverityError)
		}
	}
	if v, present := frontmatter["allowed-tools"]; present {
		if !isStringOrStringList(v) {
			r.add("allowed-tools", "must be text or a list of text", SeverityError)
		}
	}
	if v, present := frontmatter["metadata"]; present {
		if !isMapping(v) {
			r.add("metadata", "must be a set of key-value pairs", SeverityError)
		}
	}

	// --- body ---------------------------------------------------------------
	if len(strings.TrimSpace(string(body))) == 0 {
		r.add("body", "is required — the skill needs instructions", SeverityError)
	}

	// --- unknown keys (warn-don't-reject, forward-compat) -------------------
	for k := range frontmatter {
		if !knownKeys[k] {
			r.add(k, "is not a recognised frontmatter key — it will be kept as-is", SeverityWarning)
		}
	}

	return r
}

func (r *Result) add(field, msg string, sev Severity) {
	r.Findings = append(r.Findings, Finding{Field: field, Message: msg, Severity: sev})
}

// splitFrontmatter separates a SKILL.md into its frontmatter YAML and body.
// Returns ok=false when there is no leading `---` fence. Tolerates CRLF and a
// leading BOM/whitespace. The body excludes the closing fence.
func splitFrontmatter(doc []byte) (fm string, body []byte, ok bool) {
	// Trim a leading UTF-8 BOM some editors prepend, then surrounding whitespace.
	text := strings.TrimLeft(string(bytes.TrimPrefix(doc, utf8BOM)), " \t\r\n")
	if !strings.HasPrefix(text, "---") {
		return "", nil, false
	}
	// Drop the opening fence line.
	nl := strings.IndexByte(text, '\n')
	if nl < 0 {
		return "", nil, false
	}
	// The opening fence line must be exactly `---` (allowing trailing spaces/CR).
	if strings.TrimRight(text[:nl], " \t\r") != "---" {
		return "", nil, false
	}
	rest := text[nl+1:]
	// Find the closing fence at the start of a line.
	lines := strings.Split(rest, "\n")
	for i, ln := range lines {
		if strings.TrimRight(ln, " \t\r") == "---" {
			fmText := strings.Join(lines[:i], "\n")
			bodyText := strings.Join(lines[i+1:], "\n")
			return fmText, []byte(bodyText), true
		}
	}
	return "", nil, false
}

// normalizeName lowercases and replaces any run of non-alphanumeric characters
// with a single hyphen, trimming leading/trailing hyphens — the mechanical
// kebab-casing the agent-builder can apply automatically. Returns "" when the
// input has no usable characters.
func normalizeName(in string) string {
	var b strings.Builder
	prevHyphen := false
	for _, r := range strings.ToLower(in) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevHyphen = false
		default:
			if !prevHyphen && b.Len() > 0 {
				b.WriteByte('-')
				prevHyphen = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// compatibilityLen returns the combined character length of a compatibility
// value (string, or list of strings joined). Returns -1 when the type is wrong.
func compatibilityLen(v any) int {
	switch t := v.(type) {
	case string:
		return len(t)
	case []any:
		total := 0
		for _, e := range t {
			s, ok := e.(string)
			if !ok {
				return -1
			}
			total += len(s)
		}
		return total
	default:
		return -1
	}
}

func isStringOrStringList(v any) bool {
	switch t := v.(type) {
	case string:
		return true
	case []any:
		for _, e := range t {
			if _, ok := e.(string); !ok {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// isMapping reports whether v decodes as a YAML/JSON object. yaml.v3 yields
// map[string]any; encoding/json yields map[string]any too.
func isMapping(v any) bool {
	switch v.(type) {
	case map[string]any, map[any]any:
		return true
	default:
		return false
	}
}
