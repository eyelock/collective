package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
)

func TestReplyToken_IsBoundToMemberThreadAndCollective(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	sender, err := NewSignerFromPEM("https://a.example", pemBytes)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := NewSignerFromPEM("https://b.example", pemBytes)
	if err != nil {
		t.Fatal(err)
	}
	other, err := GenerateSigner("https://a.example")
	if err != nil {
		t.Fatal(err)
	}

	tok := sender.ReplyToken("col", "member", "thread")
	if !reader.VerifyReplyToken(tok, "col", "member", "thread") {
		t.Fatal("a token was refused by a holder of the same signing key")
	}
	for name, ok := range map[string]bool{
		"another collective": reader.VerifyReplyToken(tok, "col2", "member", "thread"),
		"another member":     reader.VerifyReplyToken(tok, "col", "member2", "thread"),
		"another thread":     reader.VerifyReplyToken(tok, "col", "member", "thread2"),
		"another key":        other.VerifyReplyToken(tok, "col", "member", "thread"),
		"no token":           reader.VerifyReplyToken("", "col", "member", "thread"),
	} {
		if ok {
			t.Errorf("token accepted for %s", name)
		}
	}
}
