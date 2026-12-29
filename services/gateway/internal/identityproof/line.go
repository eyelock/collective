// Package identityproof proves that an external handle belongs to the member who
// linked it. For Slack and email, Collective sends a one-time code to the handle
// and the member enters it. For GitHub and JIRA, Collective gives the member a
// line to post as a comment, so the signed delivery shows who wrote it. The
// code is never stored, only its hash.
//
// It also ends proofs when the system an integration points at changes.
package identityproof

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"

	jiraadapter "github.com/eyelock/collective/adapters/jira"
)

const (
	// MethodCode is a code sent to the handle; MethodComment is a line the
	// member posts from it.
	MethodCode    = "code"
	MethodComment = "comment"

	// codeAlphabet has no characters that read like one another.
	codeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	codeLength   = 8

	codeTTL = 15 * time.Minute
	lineTTL = 60 * time.Minute

	// maxTries is how many wrong codes end a code.
	maxTries = 5
	// startsPerMember and startsPerHandle limit new codes and lines in an hour.
	// The second is the higher, so one member cannot use up another's share.
	startsPerMember = 5
	startsPerHandle = 10
)

var lineShape = regexp.MustCompile(`^Collective link: member \S+, code ([` + codeAlphabet + `]{8})$`)

// Line is the comment a member posts to prove a GitHub or JIRA handle.
func Line(username, code string) string {
	return fmt.Sprintf("Collective link: member %s, code %s", username, code)
}

// ReadsAsLine reports whether body, once posted as a comment, could read as such
// a line. Collective never posts one for anyone: a line counts only when the
// owner of the handle wrote it.
func ReadsAsLine(body string) bool {
	return lineShape.MatchString(plain(body)) || lineShape.MatchString(plain(jiraadapter.Markdown(body)))
}

// plain drops surrounding space and the backslashes the JIRA converter adds.
func plain(body string) string {
	return strings.ReplaceAll(strings.TrimSpace(body), `\`, "")
}

// codeInLine returns the code of a comment that is shaped like a line.
func codeInLine(adapter, body string) (string, bool) {
	text := strings.TrimSpace(body)
	if adapter == "jira" {
		text = plain(body)
	}
	m := lineShape.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// isLine reports whether the whole comment is the member's line. A JIRA comment
// arrives converted to Markdown, which escapes some characters and reads a
// username wrapped in underscores or hyphens as emphasis.
func isLine(adapter, body, username, code string) bool {
	want := Line(username, code)
	if adapter != "jira" {
		return strings.TrimSpace(body) == want
	}
	got := plain(body)
	return got == want || got == plain(jiraadapter.Markdown(want))
}

func newCode() (string, error) {
	var b strings.Builder
	for range codeLength {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(codeAlphabet))))
		if err != nil {
			return "", err
		}
		b.WriteByte(codeAlphabet[n.Int64()])
	}
	return b.String(), nil
}

// hashCode is what is stored of a code. The challenge's id salts it.
func hashCode(challengeID, code string) string {
	sum := sha256.Sum256([]byte(challengeID + ":" + code))
	return hex.EncodeToString(sum[:])
}

func sameHash(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
