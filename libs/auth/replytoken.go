package auth

import (
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
)

// An email reply token ties a reply to the member a notification was sent to
// and the thread it was about. It is a MAC under a key derived from the
// signing key, so the service that sends the notification and the one that
// reads the reply agree on it without storing anything.

// replyTokenKey derives the reply-token MAC key from the signing key.
func replyTokenKey(priv *rsa.PrivateKey) []byte {
	mac := hmac.New(sha256.New, x509.MarshalPKCS1PrivateKey(priv))
	mac.Write([]byte("collective:email-reply-token"))
	return mac.Sum(nil)
}

// ReplyToken returns the token for one member's replies to one thread.
func (s *Signer) ReplyToken(collectiveID, partnerID, subjectID string) string {
	mac := hmac.New(sha256.New, s.replyKey)
	// NUL cannot occur in an id, so the three parts cannot run into each other.
	mac.Write([]byte(collectiveID + "\x00" + partnerID + "\x00" + subjectID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyReplyToken reports whether token was issued for this member and thread.
func (s *Signer) VerifyReplyToken(token, collectiveID, partnerID, subjectID string) bool {
	return hmac.Equal([]byte(token), []byte(s.ReplyToken(collectiveID, partnerID, subjectID)))
}
