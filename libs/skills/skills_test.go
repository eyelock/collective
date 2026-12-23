package skills_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/skills"
)

// staticKeyStore is a test KeyStore that returns the same key for every workspace.
type staticKeyStore struct{ key []byte }

func (s *staticKeyStore) GetOrCreateWorkspaceKey(_ context.Context, _ uuid.UUID) ([]byte, error) {
	return s.key, nil
}

func newStore(t *testing.T) *staticKeyStore {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return &staticKeyStore{key: key}
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	store := newStore(t)
	wsID := uuid.New()
	plaintext := []byte("# My skill\n\nThis is the skill body.")

	ct, iv, err := skills.Encrypt(context.Background(), wsID, plaintext, store)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if len(ct) == 0 || len(iv) == 0 {
		t.Fatal("expected non-empty ciphertext and iv")
	}

	got, err := skills.Decrypt(context.Background(), wsID, ct, iv, store)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if string(got) != string(plaintext) {
		t.Fatalf("round-trip mismatch: got %q, want %q", got, plaintext)
	}
}

func TestDecryptWrongKeyFails(t *testing.T) {
	encStore := newStore(t)
	decStore := newStore(t) // different key
	wsID := uuid.New()

	ct, iv, err := skills.Encrypt(context.Background(), wsID, []byte("secret"), encStore)
	if err != nil {
		t.Fatal(err)
	}

	_, err = skills.Decrypt(context.Background(), wsID, ct, iv, decStore)
	if err == nil {
		t.Fatal("expected error decrypting with wrong key, got nil")
	}
}

func TestEncryptProducesUniqueIVs(t *testing.T) {
	store := newStore(t)
	wsID := uuid.New()
	plaintext := []byte("same content")

	_, iv1, _ := skills.Encrypt(context.Background(), wsID, plaintext, store)
	_, iv2, _ := skills.Encrypt(context.Background(), wsID, plaintext, store)

	if string(iv1) == string(iv2) {
		t.Fatal("expected unique IVs for each encryption, got identical nonces")
	}
}

func TestWrapUnwrapKey(t *testing.T) {
	rootKey := make([]byte, 32)
	rand.Read(rootKey)
	wsKey := make([]byte, 32)
	rand.Read(wsKey)

	ct, iv, err := skills.WrapKey(wsKey, rootKey)
	if err != nil {
		t.Fatalf("WrapKey: %v", err)
	}

	got, err := skills.UnwrapKey(ct, iv, rootKey)
	if err != nil {
		t.Fatalf("UnwrapKey: %v", err)
	}
	if string(got) != string(wsKey) {
		t.Fatal("wrapped/unwrapped key does not match original")
	}
}

func TestMustLoadRootKeyPanicsWhenMissing(t *testing.T) {
	t.Setenv("COLLECTIVE_ROOT_KEY", "")
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic when COLLECTIVE_ROOT_KEY is unset")
		}
	}()
	skills.MustLoadRootKey()
}

func TestMustLoadRootKeyPanicsOnWrongLength(t *testing.T) {
	t.Setenv("COLLECTIVE_ROOT_KEY", "deadbeef") // only 4 bytes
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic when COLLECTIVE_ROOT_KEY is wrong length")
		}
	}()
	skills.MustLoadRootKey()
}

func validHexKey(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	var buf [128]byte
	return string(buf[:hex.Encode(buf[:], b)])
}

// signingKeyPair returns a throwaway Ed25519 pair, hex encoded the way the
// environment variables hold it.
func signingKeyPair(t *testing.T) (priv, pub string) {
	t.Helper()
	pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(privKey), hex.EncodeToString(pubKey)
}

// signingKeysPanic loads priv and pub, and returns the panic message ("" if none).
func signingKeysPanic(t *testing.T, priv, pub string) (msg string) {
	t.Helper()
	t.Setenv("COLLECTIVE_SIGNING_PRIVATE_KEY", priv)
	t.Setenv("COLLECTIVE_SIGNING_PUBLIC_KEY", pub)
	defer func() {
		if r := recover(); r != nil {
			msg = fmt.Sprint(r)
		}
	}()
	skills.MustLoadSigningKeys()
	return ""
}

func TestMustLoadSigningKeysSucceeds(t *testing.T) {
	priv, pub := signingKeyPair(t)
	t.Setenv("COLLECTIVE_SIGNING_PRIVATE_KEY", priv)
	t.Setenv("COLLECTIVE_SIGNING_PUBLIC_KEY", pub)
	gotPriv, gotPub := skills.MustLoadSigningKeys()
	msg := []byte("bundle")
	if !ed25519.Verify(gotPub, msg, ed25519.Sign(gotPriv, msg)) {
		t.Fatal("signature made with the loaded private key does not verify with the loaded public key")
	}
}

func TestMustLoadSigningKeysRefusesBadPairs(t *testing.T) {
	priv, pub := signingKeyPair(t)
	otherPriv, otherPub := signingKeyPair(t)
	seedOnly := priv[:64]

	tests := []struct {
		name, priv, pub, want string
	}{
		{"private key is the 32-byte seed alone", seedOnly, pub, "COLLECTIVE_SIGNING_PRIVATE_KEY must be 64 bytes"},
		{"private key too long", priv + "00", pub, "COLLECTIVE_SIGNING_PRIVATE_KEY must be 64 bytes"},
		{"public key wrong length", priv, pub[:62], "COLLECTIVE_SIGNING_PUBLIC_KEY must be 32 bytes"},
		{"public key from another pair", priv, otherPub, "COLLECTIVE_SIGNING_PUBLIC_KEY does not match"},
		{"private key halves from different pairs", seedOnly + otherPriv[64:], otherPub, "COLLECTIVE_SIGNING_PRIVATE_KEY is not a consistent"},
		{"private key not hex", "zz" + priv[2:], pub, "COLLECTIVE_SIGNING_PRIVATE_KEY is not valid hex"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := signingKeysPanic(t, tt.priv, tt.pub)
			if !strings.Contains(got, tt.want) {
				t.Fatalf("panic = %q, want it to contain %q", got, tt.want)
			}
			// The message reaches the logs: no key material in it, not even
			// the offending character of a hex decode error.
			for _, secret := range []string{tt.priv[:16], tt.pub[:16], "'z'"} {
				if strings.Contains(got, secret) {
					t.Fatal("panic message contains key material")
				}
			}
		})
	}
}

func TestMustLoadSigningKeysPanicsOnMissingPrivate(t *testing.T) {
	t.Setenv("COLLECTIVE_SIGNING_PRIVATE_KEY", "")
	t.Setenv("COLLECTIVE_SIGNING_PUBLIC_KEY", validHexKey(t, 32))
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic when COLLECTIVE_SIGNING_PRIVATE_KEY is unset")
		}
	}()
	skills.MustLoadSigningKeys()
}

func TestMustLoadSigningKeysPanicsOnMissingPublic(t *testing.T) {
	t.Setenv("COLLECTIVE_SIGNING_PRIVATE_KEY", validHexKey(t, 32))
	t.Setenv("COLLECTIVE_SIGNING_PUBLIC_KEY", "")
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic when COLLECTIVE_SIGNING_PUBLIC_KEY is unset")
		}
	}()
	skills.MustLoadSigningKeys()
}

func TestMustLoadSigningKeysPanicsOnInvalidHex(t *testing.T) {
	t.Setenv("COLLECTIVE_SIGNING_PRIVATE_KEY", "not-valid-hex!")
	t.Setenv("COLLECTIVE_SIGNING_PUBLIC_KEY", validHexKey(t, 32))
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic on invalid hex in COLLECTIVE_SIGNING_PRIVATE_KEY")
		}
	}()
	skills.MustLoadSigningKeys()
}

func TestMustLoadRootKeySucceeds(t *testing.T) {
	t.Setenv("COLLECTIVE_ROOT_KEY", validHexKey(t, 32))
	got := skills.MustLoadRootKey()
	if len(got) != 32 {
		t.Fatalf("expected 32 bytes, got %d", len(got))
	}
}

func TestMustLoadRootKeyPanicsOnInvalidHex(t *testing.T) {
	t.Setenv("COLLECTIVE_ROOT_KEY", "gggg") // valid length chars but not hex
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic when COLLECTIVE_ROOT_KEY contains non-hex chars")
		}
	}()
	skills.MustLoadRootKey()
}

// errKeyStore is a KeyStore that always returns an error.
type errKeyStore struct{}

func (errKeyStore) GetOrCreateWorkspaceKey(_ context.Context, _ uuid.UUID) ([]byte, error) {
	return nil, errors.New("store unavailable")
}

func TestEncryptStoreError(t *testing.T) {
	_, _, err := skills.Encrypt(context.Background(), uuid.New(), []byte("data"), errKeyStore{})
	if err == nil {
		t.Fatal("expected error when store fails, got nil")
	}
}

func TestDecryptStoreError(t *testing.T) {
	_, err := skills.Decrypt(context.Background(), uuid.New(), []byte("ct"), []byte("iv"), errKeyStore{})
	if err == nil {
		t.Fatal("expected error when store fails, got nil")
	}
}

// badKeyStore returns a key of the wrong length, causing aes.NewCipher to fail.
type badKeyStore struct{}

func (badKeyStore) GetOrCreateWorkspaceKey(_ context.Context, _ uuid.UUID) ([]byte, error) {
	return []byte("tooshort"), nil // 8 bytes — AES requires 16, 24, or 32
}

func TestEncryptBadKey(t *testing.T) {
	_, _, err := skills.Encrypt(context.Background(), uuid.New(), []byte("data"), badKeyStore{})
	if err == nil {
		t.Fatal("expected error with invalid AES key length, got nil")
	}
}

func TestDecryptBadKey(t *testing.T) {
	_, err := skills.Decrypt(context.Background(), uuid.New(), []byte("ct"), []byte("iv"), badKeyStore{})
	if err == nil {
		t.Fatal("expected error with invalid AES key length, got nil")
	}
}
