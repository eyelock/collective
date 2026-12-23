package demand

import "regexp"

// maxQueryTextLen caps stored demand query length — long enough to keep a gap
// recognisable, short enough to limit how much free text we retain.
const maxQueryTextLen = 200

var (
	// email addresses
	reEmail = regexp.MustCompile(`[\w.+-]+@[\w-]+(?:\.[\w-]+)+`)
	// runs of 7+ "phone / card / SSN-shaped" chars (digits + common
	// separators), anchored on a digit at both ends so ordinary words with a
	// trailing number ("section 8", "v2") are left alone.
	reLongNumber = regexp.MustCompile(`\d[\d\s().+-]{5,}\d`)
)

// redactQueryText strips obvious PII from a demand query before it is stored
// (ADR-0034 prod-blocker). Conservative pattern-masking from the ADR's
// "hash + truncate" family: emails and long digit runs become placeholders,
// then the text is length-capped. Deliberately NOT a classifier — it won't
// catch names or other free-text PII; full classify-then-drop and a retention
// policy are the tracked follow-ons. Pure function: emails are masked before
// numbers so a digit-bearing address is removed whole.
func redactQueryText(s string) string {
	s = reEmail.ReplaceAllString(s, "[redacted-email]")
	s = reLongNumber.ReplaceAllString(s, "[redacted-number]")
	if r := []rune(s); len(r) > maxQueryTextLen {
		s = string(r[:maxQueryTextLen])
	}
	return s
}
