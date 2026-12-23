package skillspec

import (
	"strings"
	"testing"
)

// findingFor returns the first finding for the given field, or nil.
func findingFor(r Result, field string) *Finding {
	for i := range r.Findings {
		if r.Findings[i].Field == field {
			return &r.Findings[i]
		}
	}
	return nil
}

func hasError(r Result, field string) bool {
	f := findingFor(r, field)
	return f != nil && f.Severity == SeverityError
}

func hasWarning(r Result, field string) bool {
	f := findingFor(r, field)
	return f != nil && f.Severity == SeverityWarning
}

// --- ValidateParts: the canonical decomposed-form contract -------------------

func TestValidateParts(t *testing.T) {
	goodBody := []byte("Search for and answer questions about X.\n")

	tests := []struct {
		name string

		skillName string
		fm        map[string]any
		body      []byte
		slug      string

		wantOK        bool
		wantErrField  string // a field that must carry an error ("" = none required)
		wantWarnField string // a field that must carry a warning
		wantNormName  string // expected NormalizedName ("" = none)
	}{
		{
			name:      "fully conformant",
			skillName: "property-law",
			fm:        map[string]any{"description": "Property expertise for NZ buyers"},
			body:      goodBody,
			slug:      "property-law",
			wantOK:    true,
		},
		{
			name:      "conformant with all optional typed fields",
			skillName: "med-triage",
			fm: map[string]any{
				"description":   "Triage tomatoes",
				"license":       "MIT",
				"compatibility": []any{"claude", "codex"},
				"allowed-tools": []any{"Bash", "Read"},
				"metadata":      map[string]any{"author": "kai", "version": "0.1.0"},
			},
			body:   goodBody,
			slug:   "med-triage",
			wantOK: true,
		},
		{
			name:      "compatibility as a plain string is allowed",
			skillName: "x",
			fm:        map[string]any{"description": "d", "compatibility": "macos >= 13"},
			body:      goodBody,
			slug:      "x",
			wantOK:    true,
		},
		{
			name:         "missing name",
			skillName:    "",
			fm:           map[string]any{"description": "d"},
			body:         goodBody,
			wantOK:       false,
			wantErrField: "name",
		},
		{
			name:         "name not kebab-case yields error + normalized suggestion",
			skillName:    "Property Law",
			fm:           map[string]any{"description": "d"},
			body:         goodBody,
			wantOK:       false,
			wantErrField: "name",
			wantNormName: "property-law",
		},
		{
			name:         "name with underscores normalizes",
			skillName:    "property_law_v2",
			fm:           map[string]any{"description": "d"},
			body:         goodBody,
			wantOK:       false,
			wantErrField: "name",
			wantNormName: "property-law-v2",
		},
		{
			name:         "name over length cap",
			skillName:    strings.Repeat("a", MaxNameLen+1),
			fm:           map[string]any{"description": "d"},
			body:         goodBody,
			wantOK:       false,
			wantErrField: "name",
		},
		{
			name:         "name does not match directory slug",
			skillName:    "property-law",
			fm:           map[string]any{"description": "d"},
			body:         goodBody,
			slug:         "different-slug",
			wantOK:       false,
			wantErrField: "name",
		},
		{
			name:         "missing description",
			skillName:    "x",
			fm:           map[string]any{},
			body:         goodBody,
			slug:         "x",
			wantOK:       false,
			wantErrField: "description",
		},
		{
			name:         "empty description",
			skillName:    "x",
			fm:           map[string]any{"description": "   "},
			body:         goodBody,
			slug:         "x",
			wantOK:       false,
			wantErrField: "description",
		},
		{
			name:         "non-string description",
			skillName:    "x",
			fm:           map[string]any{"description": 42},
			body:         goodBody,
			slug:         "x",
			wantOK:       false,
			wantErrField: "description",
		},
		{
			name:         "description over hard cap",
			skillName:    "x",
			fm:           map[string]any{"description": strings.Repeat("d", MaxDescriptionLen+1)},
			body:         goodBody,
			slug:         "x",
			wantOK:       false,
			wantErrField: "description",
		},
		{
			name:          "description over hint length warns but is OK",
			skillName:     "x",
			fm:            map[string]any{"description": strings.Repeat("d", DescriptionHintLen+1)},
			body:          goodBody,
			slug:          "x",
			wantOK:        true,
			wantWarnField: "description",
		},
		{
			name:         "non-string license",
			skillName:    "x",
			fm:           map[string]any{"description": "d", "license": 1},
			body:         goodBody,
			slug:         "x",
			wantOK:       false,
			wantErrField: "license",
		},
		{
			name:         "compatibility over length cap",
			skillName:    "x",
			fm:           map[string]any{"description": "d", "compatibility": strings.Repeat("c", MaxCompatibilityLen+1)},
			body:         goodBody,
			slug:         "x",
			wantOK:       false,
			wantErrField: "compatibility",
		},
		{
			name:         "compatibility wrong type",
			skillName:    "x",
			fm:           map[string]any{"description": "d", "compatibility": 99},
			body:         goodBody,
			slug:         "x",
			wantOK:       false,
			wantErrField: "compatibility",
		},
		{
			name:         "compatibility list with non-string element",
			skillName:    "x",
			fm:           map[string]any{"description": "d", "compatibility": []any{"claude", 7}},
			body:         goodBody,
			slug:         "x",
			wantOK:       false,
			wantErrField: "compatibility",
		},
		{
			name:         "allowed-tools wrong type",
			skillName:    "x",
			fm:           map[string]any{"description": "d", "allowed-tools": 5},
			body:         goodBody,
			slug:         "x",
			wantOK:       false,
			wantErrField: "allowed-tools",
		},
		{
			name:         "allowed-tools list with non-string element",
			skillName:    "x",
			fm:           map[string]any{"description": "d", "allowed-tools": []any{"Bash", 2}},
			body:         goodBody,
			slug:         "x",
			wantOK:       false,
			wantErrField: "allowed-tools",
		},
		{
			name:      "allowed-tools as plain string is allowed",
			skillName: "x",
			fm:        map[string]any{"description": "d", "allowed-tools": "Bash Read"},
			body:      goodBody,
			slug:      "x",
			wantOK:    true,
		},
		{
			name:         "metadata wrong type",
			skillName:    "x",
			fm:           map[string]any{"description": "d", "metadata": "nope"},
			body:         goodBody,
			slug:         "x",
			wantOK:       false,
			wantErrField: "metadata",
		},
		{
			name:      "metadata as map[any]any (yaml decode shape) is allowed",
			skillName: "x",
			fm:        map[string]any{"description": "d", "metadata": map[any]any{"author": "kai"}},
			body:      goodBody,
			slug:      "x",
			wantOK:    true,
		},
		{
			name:         "empty body",
			skillName:    "x",
			fm:           map[string]any{"description": "d"},
			body:         []byte("   \n\t"),
			slug:         "x",
			wantOK:       false,
			wantErrField: "body",
		},
		{
			name:          "unknown frontmatter key warns but is OK",
			skillName:     "x",
			fm:            map[string]any{"description": "d", "x-custom-key": "round-tripped"},
			body:          goodBody,
			slug:          "x",
			wantOK:        true,
			wantWarnField: "x-custom-key",
		},
		{
			name:      "collective-reserved key is known, no warning",
			skillName: "x",
			fm:        map[string]any{"description": "d", "collective-plugin": "property-advisor"},
			body:      goodBody,
			slug:      "x",
			wantOK:    true,
		},
		{
			name:      "frontmatter name overrides supplied slug-name argument",
			skillName: "ignored-arg",
			fm:        map[string]any{"name": "property-law", "description": "d"},
			body:      goodBody,
			slug:      "property-law",
			wantOK:    true,
		},
		{
			name:      "nil frontmatter does not panic",
			skillName: "x",
			fm:        nil,
			body:      goodBody,
			slug:      "x",
			wantOK:    false, // missing description
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ValidateParts(tt.skillName, tt.fm, tt.body, tt.slug)
			if got.OK() != tt.wantOK {
				t.Fatalf("OK()=%v want %v; findings=%+v", got.OK(), tt.wantOK, got.Findings)
			}
			if tt.wantErrField != "" && !hasError(got, tt.wantErrField) {
				t.Errorf("want error on field %q; findings=%+v", tt.wantErrField, got.Findings)
			}
			if tt.wantWarnField != "" && !hasWarning(got, tt.wantWarnField) {
				t.Errorf("want warning on field %q; findings=%+v", tt.wantWarnField, got.Findings)
			}
			if got.NormalizedName != tt.wantNormName {
				t.Errorf("NormalizedName=%q want %q", got.NormalizedName, tt.wantNormName)
			}
		})
	}
}

// --- Validate: the full SKILL.md byte-document contract ----------------------

func TestValidateDocument(t *testing.T) {
	// bomPrefix marks a case whose doc should be prepended with a real UTF-8 BOM.
	// We attach it at runtime rather than embedding a BOM byte in source (which
	// go vet rejects as an illegal byte-order mark).
	tests := []struct {
		name         string
		doc          string
		slug         string
		wantOK       bool
		wantErrField string
		bomPrefix    bool
	}{
		{
			name: "well-formed document",
			doc: "---\nname: property-law\ndescription: Property expertise\n---\n\n" +
				"Search for and answer questions about property law.\n",
			slug:   "property-law",
			wantOK: true,
		},
		{
			name:         "no frontmatter fence",
			doc:          "Just a body with no frontmatter.\n",
			wantOK:       false,
			wantErrField: "frontmatter",
		},
		{
			name:         "opening fence but no closing fence",
			doc:          "---\nname: x\ndescription: d\n",
			wantOK:       false,
			wantErrField: "frontmatter",
		},
		{
			name:         "malformed YAML in frontmatter",
			doc:          "---\nname: [unclosed\n---\nbody\n",
			wantOK:       false,
			wantErrField: "frontmatter",
		},
		{
			name:         "valid frontmatter but missing body",
			doc:          "---\nname: x\ndescription: d\n---\n",
			slug:         "x",
			wantOK:       false,
			wantErrField: "body",
		},
		{
			name:      "leading BOM and whitespace tolerated",
			doc:       "\n---\nname: x\ndescription: d\n---\nbody text\n",
			slug:      "x",
			wantOK:    true,
			bomPrefix: true,
		},
		{
			name:   "CRLF line endings tolerated",
			doc:    "---\r\nname: x\r\ndescription: d\r\n---\r\nbody text\r\n",
			slug:   "x",
			wantOK: true,
		},
		{
			name:   "empty frontmatter block flags required fields, no panic",
			doc:    "---\n---\nbody\n",
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := []byte(tt.doc)
			if tt.bomPrefix {
				doc = append(append([]byte{}, utf8BOM...), doc...)
			}
			got := Validate(doc, tt.slug)
			if got.OK() != tt.wantOK {
				t.Fatalf("OK()=%v want %v; findings=%+v", got.OK(), tt.wantOK, got.Findings)
			}
			if tt.wantErrField != "" && !hasError(got, tt.wantErrField) {
				t.Errorf("want error on field %q; findings=%+v", tt.wantErrField, got.Findings)
			}
		})
	}
}

// Validate must never panic, even on adversarial/garbage input.
func TestValidateNeverPanics(t *testing.T) {
	inputs := [][]byte{
		nil,
		{},
		[]byte("---"),
		[]byte("------"),
		[]byte("---\n---"),
		[]byte("\x00\x01\x02 binary garbage"),
		[]byte("---\nname:\n  - deeply: [nested, {a: b}]\n---\n"),
		[]byte(strings.Repeat("---\n", 1000)),
	}
	for i, in := range inputs {
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					t.Errorf("input %d panicked: %v", i, rec)
				}
			}()
			_ = Validate(in, "any-slug")
		}()
	}
}

// SplitFrontmatter is the exported wrapper around splitFrontmatter, used by
// external callers (e.g. the registry's git-import path, ADR-0149) that need
// the raw pieces rather than a Result.
func TestSplitFrontmatter(t *testing.T) {
	fm, body, ok := SplitFrontmatter([]byte("---\nname: x\ndescription: d\n---\nbody text\n"))
	if !ok {
		t.Fatal("want ok=true")
	}
	if fm != "name: x\ndescription: d" {
		t.Errorf("fm=%q", fm)
	}
	if string(body) != "body text\n" {
		t.Errorf("body=%q", body)
	}

	if _, _, ok := SplitFrontmatter([]byte("no frontmatter here")); ok {
		t.Fatal("want ok=false when there is no --- fence")
	}
}

// --- Result helpers ----------------------------------------------------------

func TestResultHelpers(t *testing.T) {
	r := ValidateParts("Bad Name", map[string]any{"x-extra": "y"}, []byte(""), "")
	if r.OK() {
		t.Fatal("expected not OK")
	}
	if len(r.Errors()) == 0 {
		t.Error("expected error findings")
	}
	if len(r.Warnings()) == 0 {
		t.Error("expected warning findings")
	}
	sum := r.Summary()
	if sum == "" {
		t.Error("expected non-empty summary")
	}
	// Summary lists only errors, keyed by field.
	if !strings.Contains(sum, "name:") {
		t.Errorf("summary should name the failing field: %q", sum)
	}
	if strings.Contains(sum, "x-extra") {
		t.Errorf("summary should not include warnings: %q", sum)
	}

	// OK result has an empty summary.
	ok := ValidateParts("x", map[string]any{"description": "d"}, []byte("body"), "x")
	if ok.Summary() != "" {
		t.Errorf("OK result should have empty summary, got %q", ok.Summary())
	}
}

func TestNormalizeName(t *testing.T) {
	cases := map[string]string{
		"Property Law":     "property-law",
		"property_law_v2":  "property-law-v2",
		"  Spaced  Out  ":  "spaced-out",
		"already-kebab":    "already-kebab",
		"MiXeD-CaSe":       "mixed-case",
		"trailing---hyph-": "trailing-hyph",
		"!!!":              "",
		"":                 "",
		"123":              "123",
	}
	for in, want := range cases {
		if got := normalizeName(in); got != want {
			t.Errorf("normalizeName(%q)=%q want %q", in, got, want)
		}
	}
}
