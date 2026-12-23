package demand

import (
	"strings"
	"testing"
)

func TestRedactQueryText(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain text untouched", "legal advice on a contract", "legal advice on a contract"},
		{"email masked", "email me at jane.doe@example.com please", "email me at [redacted-email] please"},
		{"email with digits masked whole", "contact bob1234567@mail.co", "contact [redacted-email]"},
		{"phone masked", "call 555-123-4567 for tax help", "call [redacted-number] for tax help"},
		{"long digit run masked", "my card 4111 1111 1111 1111", "my card [redacted-number]"},
		{"short numbers left alone", "section 8 housing v2", "section 8 housing v2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := redactQueryText(c.in); got != c.want {
				t.Errorf("redactQueryText(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestRedactQueryText_Truncates(t *testing.T) {
	long := strings.Repeat("a", maxQueryTextLen+50)
	got := redactQueryText(long)
	if len([]rune(got)) != maxQueryTextLen {
		t.Errorf("length = %d, want %d", len([]rune(got)), maxQueryTextLen)
	}
}

func TestRedactQueryText_TruncationIsRuneSafe(t *testing.T) {
	// A multibyte run truncated at the cap must not split a rune (no U+FFFD).
	long := strings.Repeat("é", maxQueryTextLen+10)
	got := redactQueryText(long)
	if strings.ContainsRune(got, '�') {
		t.Error("truncation split a multibyte rune")
	}
	if len([]rune(got)) != maxQueryTextLen {
		t.Errorf("rune length = %d, want %d", len([]rune(got)), maxQueryTextLen)
	}
}
