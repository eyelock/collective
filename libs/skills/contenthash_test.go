package skills_test

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/skills"
)

func mustHash(t *testing.T, body, fm, evals string) string {
	t.Helper()
	h, err := skills.ContentHash([]byte(body), []byte(fm), []byte(evals))
	if err != nil {
		t.Fatalf("ContentHash: %v", err)
	}
	return h
}

// The tripwire from ADR-0186: the same plaintext in two workspaces, encrypted
// under two different keys, has one identity.
func TestContentHashIgnoresEncryption(t *testing.T) {
	ctx := context.Background()
	body := []byte("# Refunds\nAlways check the receipt.")
	var hashes []string
	for range 2 {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			t.Fatal(err)
		}
		ws := uuid.New()
		ct, iv, err := skills.Encrypt(ctx, ws, body, &staticKeyStore{key: key})
		if err != nil {
			t.Fatal(err)
		}
		plain, err := skills.Decrypt(ctx, ws, ct, iv, &staticKeyStore{key: key})
		if err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, mustHash(t, string(plain), `{"name":"refunds"}`, `{}`))
	}
	if hashes[0] != hashes[1] {
		t.Fatalf("same plaintext under two keys hashed differently: %s vs %s", hashes[0], hashes[1])
	}
}

func TestContentHashCanonicalisesJSON(t *testing.T) {
	a := mustHash(t, "b", `{"name":"x","description":"y"}`, `{"evals":[{"id":1}]}`)
	b := mustHash(t, "b", "{ \"description\": \"y\",\n \"name\": \"x\" }", `{"evals": [ {"id": 1} ]}`)
	if a != b {
		t.Fatal("key order or whitespace changed the hash")
	}
}

func TestContentHashEmptyEvalsAreOneValue(t *testing.T) {
	want := mustHash(t, "b", `{}`, `{}`)
	for _, ev := range []string{"", "null", "  ", "{}"} {
		if got := mustHash(t, "b", `{}`, ev); got != want {
			t.Errorf("evals %q: got %s, want %s", ev, got, want)
		}
	}
}

func TestContentHashKeepsNumbersVerbatim(t *testing.T) {
	// A float64 round-trip would collapse these two to the same value.
	a := mustHash(t, "b", `{"n":9007199254740993}`, `{}`)
	b := mustHash(t, "b", `{"n":9007199254740992}`, `{}`)
	if a == b {
		t.Fatal("large integers were rounded")
	}
}

func TestContentHashSeparatesFields(t *testing.T) {
	// Moving bytes between fields must change the identity.
	if mustHash(t, "ab", `{}`, `{}`) == mustHash(t, "a", `{}`, `{}`) {
		t.Fatal("different bodies collided")
	}
	if mustHash(t, "b", `{"a":1}`, `{}`) == mustHash(t, "b", `{}`, `{"a":1}`) {
		t.Fatal("frontmatter and evals are not distinguished")
	}
}

func TestContentHashRejectsInvalidJSON(t *testing.T) {
	if _, err := skills.ContentHash([]byte("b"), []byte(`{"a":`), nil); err == nil {
		t.Fatal("invalid frontmatter accepted")
	}
	if _, err := skills.ContentHash([]byte("b"), nil, []byte(`{} {}`)); err == nil {
		t.Fatal("trailing data in evals accepted")
	}
}
