package auth

import (
	"math/big"
	"strings"
	"testing"
)

const (
	tagThread = "7b0c9a52-3f1e-4d8a-9c64-2f5b1e0a7d33"
	tagOther  = "1d2e3f40-5a6b-4c7d-8e9f-0a1b2c3d4e5f"
)

func TestReplyTag_NamesItsThreadInEitherCase(t *testing.T) {
	signer, err := GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatal(err)
	}
	// The all-zero id needs the padding that keeps every tag the same length.
	for _, thread := range []string{tagThread, "00000000-0000-0000-0000-000000000000", "ffffffff-ffff-ffff-ffff-ffffffffffff"} {
		tag, err := signer.ReplyTag("col", "member", thread)
		if err != nil {
			t.Fatal(err)
		}
		if len(tag) != ReplyTagLen || strings.Trim(tag, "0123456789abcdefghijklmnopqrstuvwxyz") != "" {
			t.Fatalf("tag %q is not %d lower-case base36 characters", tag, ReplyTagLen)
		}
		for _, written := range []string{tag, strings.ToUpper(tag)} {
			got, ok := ReplyTagThread(written)
			if !ok || got != thread {
				t.Errorf("ReplyTagThread(%q) = (%q, %v), want %q", written, got, ok, thread)
			}
			if !signer.VerifyReplyTag(written, "col", "member") {
				t.Errorf("VerifyReplyTag refused %q", written)
			}
		}
	}
}

func TestReplyTag_IsBoundToMemberThreadAndCollective(t *testing.T) {
	signer, err := GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatal(err)
	}
	other, err := GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatal(err)
	}
	tag, err := signer.ReplyTag("col", "member", tagThread)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, err := signer.ReplyTag("col", "member", tagOther)
	if err != nil {
		t.Fatal(err)
	}

	for name, ok := range map[string]bool{
		"another collective": signer.VerifyReplyTag(tag, "col2", "member"),
		"another member":     signer.VerifyReplyTag(tag, "col", "member2"),
		"another key":        other.VerifyReplyTag(tag, "col", "member"),
		// The first half names the thread, the second is the MAC.
		"another thread's MAC": signer.VerifyReplyTag(spliced(t, elsewhere, tag), "col", "member"),
		"no tag":               signer.VerifyReplyTag("", "col", "member"),
		"too short":            signer.VerifyReplyTag(tag[1:], "col", "member"),
		"too long":             signer.VerifyReplyTag("0"+tag, "col", "member"),
		"signed number":        signer.VerifyReplyTag("+"+tag[1:], "col", "member"),
		"past 256 bits":        signer.VerifyReplyTag(strings.Repeat("z", ReplyTagLen), "col", "member"),
	} {
		if ok {
			t.Errorf("tag accepted for %s", name)
		}
	}
	// Every character matters.
	for i := range tag {
		flipped := byte('1')
		if tag[i] == flipped {
			flipped = '2'
		}
		if signer.VerifyReplyTag(tag[:i]+string(flipped)+tag[i+1:], "col", "member") {
			t.Errorf("tag accepted with character %d changed", i)
		}
	}
	if _, err := signer.ReplyTag("col", "member", "not-a-uuid"); err == nil {
		t.Error("made a tag for a thread that is not a UUID")
	}
}

// spliced returns the thread of one tag with the MAC of another.
func spliced(t *testing.T, thread, mac string) string {
	t.Helper()
	id, _, ok := decodeReplyTag(thread)
	_, m, ok2 := decodeReplyTag(mac)
	if !ok || !ok2 {
		t.Fatal("undecodable tag")
	}
	n := new(big.Int).SetBytes(append(id[:], m...)).Text(36)
	return strings.Repeat("0", ReplyTagLen-len(n)) + n
}

func TestRedactReplyTags(t *testing.T) {
	tag := strings.Repeat("a1B2c", 10)
	for in, want := range map[string]string{
		"To: noreply+" + tag + "@x.io":                "To: noreply+redacted@x.io",
		"for <noreply+" + tag + "@x.io>;":             "for <noreply+redacted@x.io>;",
		"mailto:noreply%2B" + tag + "%40x.io":         "mailto:noreply%2Bredacted%40x.io",
		"bounces+noreply=2B" + tag + "=40x.io@y.io":   "bounces+noreply=2Bredacted=40x.io@y.io",
		"two +" + tag + "@x.io, +" + tag + "@x.io":    "two +redacted@x.io, +redacted@x.io",
		"a+" + tag + " is not an address":             "a+" + tag + " is not an address",
		"sam+news@x.io and base64 +abc123== are kept": "sam+news@x.io and base64 +abc123== are kept",
	} {
		if got := RedactReplyTags(in); got != want {
			t.Errorf("RedactReplyTags(%q) = %q, want %q", in, got, want)
		}
	}
}
