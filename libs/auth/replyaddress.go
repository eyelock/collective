package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"math/big"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

// A mail app's reply copies no custom header, so the notification's Reply-To
// address carries the thread and the token as a tag after a "+". The local part
// of an address has 64 characters and some mail systems change its case, so the
// tag is base36: the 16 bytes of the thread's id, then the first 16 bytes (128
// bits) of a MAC over the collective, the member and the thread.

// ReplyTagLen is the number of characters in a reply address tag.
const ReplyTagLen = 50

const replyTagMACLen = 16

var replyTagShape = regexp.MustCompile(`^[0-9a-z]{50}$`)

// replyAddressToken matches a reply tag where it stands in an address, plain or
// with the "+" and "@" percent- or quoted-printable-encoded.
var replyAddressToken = regexp.MustCompile(`(?i)(\+|%2b|=2b)[0-9a-z]{50}(@|%40|=40)`)

func (s *Signer) replyTagMAC(collectiveID, partnerID, subjectID string) []byte {
	mac := hmac.New(sha256.New, s.replyKey)
	// The leading label keeps these MACs apart from ReplyToken's.
	mac.Write([]byte("reply-address\x00" + collectiveID + "\x00" + partnerID + "\x00" + subjectID))
	return mac.Sum(nil)[:replyTagMACLen]
}

// ReplyTag returns the reply address tag for one member's replies to one
// thread. subjectID must be the thread's id, a UUID.
func (s *Signer) ReplyTag(collectiveID, partnerID, subjectID string) (string, error) {
	id, err := uuid.Parse(subjectID)
	if err != nil {
		return "", err
	}
	raw := append(id[:], s.replyTagMAC(collectiveID, partnerID, id.String())...)
	text := new(big.Int).SetBytes(raw).Text(36)
	return strings.Repeat("0", ReplyTagLen-len(text)) + text, nil
}

// decodeReplyTag splits a tag, in either case, into its thread id and MAC.
func decodeReplyTag(tag string) (uuid.UUID, []byte, bool) {
	tag = strings.ToLower(tag)
	if !replyTagShape.MatchString(tag) {
		return uuid.Nil, nil, false
	}
	n, ok := new(big.Int).SetString(tag, 36)
	if !ok || n.BitLen() > 8*(len(uuid.Nil)+replyTagMACLen) {
		return uuid.Nil, nil, false
	}
	raw := n.FillBytes(make([]byte, len(uuid.Nil)+replyTagMACLen))
	return uuid.UUID(raw[:len(uuid.Nil)]), raw[len(uuid.Nil):], true
}

// ReplyTagThread returns the thread a tag names. It says nothing about whether
// the tag was issued: VerifyReplyTag does.
func ReplyTagThread(tag string) (string, bool) {
	id, _, ok := decodeReplyTag(tag)
	if !ok {
		return "", false
	}
	return id.String(), true
}

// VerifyReplyTag reports whether tag was issued to this member for the thread
// it names.
func (s *Signer) VerifyReplyTag(tag, collectiveID, partnerID string) bool {
	id, mac, ok := decodeReplyTag(tag)
	return ok && hmac.Equal(mac, s.replyTagMAC(collectiveID, partnerID, id.String()))
}

// RedactReplyTags removes the tag from every reply address in text, so that
// stored or posted text does not carry a member's token.
func RedactReplyTags(text string) string {
	return replyAddressToken.ReplaceAllString(text, "${1}redacted${2}")
}
