package identityproof

import (
	"strings"
	"testing"

	jiraadapter "github.com/eyelock/collective/adapters/jira"
)

func TestNewCode(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		code, err := newCode()
		if err != nil {
			t.Fatal(err)
		}
		if len(code) != 8 || strings.ContainsAny(code, "0O1IL") || strings.Trim(code, codeAlphabet) != "" {
			t.Fatalf("code %q", code)
		}
		seen[code] = true
	}
	if len(seen) < 199 {
		t.Errorf("%d different codes of 200", len(seen))
	}
}

func TestHashCode(t *testing.T) {
	h := hashCode("one", "ABCDEFGH")
	if strings.Contains(h, "ABCDEFGH") || h == hashCode("two", "ABCDEFGH") || h != hashCode("one", "ABCDEFGH") {
		t.Errorf("hash %q", h)
	}
}

// A JIRA comment arrives converted to Markdown, whatever the username looks
// like.
func TestIsLine_Jira(t *testing.T) {
	for _, username := range []string{"ann", "a_b-c", "_ann_", "-ann-", "a__b", "--", "_a_n-x_"} {
		line := Line(username, "ABCDEFGH")
		arrived := jiraadapter.Markdown(line)
		if code, ok := codeInLine("jira", arrived); !ok || code != "ABCDEFGH" {
			t.Errorf("%q: no code in %q", username, arrived)
		}
		if !isLine("jira", arrived, username, "ABCDEFGH") {
			t.Errorf("%q: %q is not the line", username, arrived)
		}
		if isLine("jira", arrived, "other", "ABCDEFGH") || isLine("jira", arrived, username, "HGFEDCBA") {
			t.Errorf("%q: %q is another's line", username, arrived)
		}
	}
}

func TestIsLine_WholeComment(t *testing.T) {
	line := Line("a_b-c", "ABCDEFGH")
	for body, want := range map[string]bool{
		line:                                true,
		" \r\n" + line + "\r\n":             true,
		"> " + line:                         false,
		line + " please":                    false,
		"see " + line:                       false,
		line + "\n" + line:                  false,
		strings.ReplaceAll(line, "_", `\_`): false,
	} {
		if got := isLine("github", body, "a_b-c", "ABCDEFGH"); got != want {
			t.Errorf("isLine(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestReadsAsLine(t *testing.T) {
	line := Line("ann", "ABCDEFGH")
	for body, want := range map[string]bool{
		line:                             true,
		"  " + line + "\n":               true,
		"{color:red}" + line + "{color}": true,
		"Collective link: member ann":    false,
		"The line is " + line:            false,
		"bq. " + line:                    false,
	} {
		if got := ReadsAsLine(body); got != want {
			t.Errorf("ReadsAsLine(%q) = %v, want %v", body, got, want)
		}
	}
}
