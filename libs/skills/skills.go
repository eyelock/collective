// Package skills provides AES-256-GCM encryption for skill bodies stored in
// the Collective platform (ADR-0062, NFR6/NFR8).
//
// Two-level key scheme:
//   - A collective root key (COLLECTIVE_ROOT_KEY env var, hex-encoded 32 bytes)
//     wraps per-workspace keys at rest.
//   - Each workspace has its own 32-byte AES key stored encrypted in
//     workspace_keys.key_ciphertext.
//   - Skill bodies are encrypted with the workspace key using AES-256-GCM.
//
// The raw workspace key is never persisted in plaintext. Missing COLLECTIVE_ROOT_KEY
// at startup is a fatal misconfiguration — call MustLoadRootKey during service init.
package skills

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/google/uuid"
)

// ContentHash hashes a skill's still-encrypted body + evals_json — the
// change-detection signal shared by grade/shield staleness (ADR-0148) and
// Gold's re-run gate (ADR-0146 §2). Hashed over ciphertext deliberately: the
// ciphertext changes iff the plaintext does (same key, fresh IV per save), so
// this is an equally valid change signal without a decrypt round-trip on
// every grade/shield read. One implementation shared by every caller
// (gateway's eval/scan writers, registry's grade/shield reads) so a hash
// computed at write time is always comparable to one computed at read time.
func ContentHash(bodyEncrypted, evalsJSON []byte) string {
	h := sha256.New()
	h.Write(bodyEncrypted)
	h.Write(evalsJSON)
	return hex.EncodeToString(h.Sum(nil))
}

// KeyStore resolves and persists per-workspace encryption keys.
// The Postgres-backed implementation lives in services/registry.
type KeyStore interface {
	// GetOrCreateWorkspaceKey returns the plaintext 32-byte workspace key,
	// generating and persisting it (wrapped by the root key) on first call.
	GetOrCreateWorkspaceKey(ctx context.Context, workspaceID uuid.UUID) ([]byte, error)
}

// Encrypt encrypts plaintext for the given workspace.
// Returns (ciphertext, iv, error). The iv is a random 12-byte nonce; both
// values must be stored and passed together to Decrypt.
func Encrypt(ctx context.Context, workspaceID uuid.UUID, plaintext []byte, store KeyStore) (ciphertext, iv []byte, err error) {
	key, err := store.GetOrCreateWorkspaceKey(ctx, workspaceID)
	if err != nil {
		return nil, nil, fmt.Errorf("skills: get workspace key: %w", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, fmt.Errorf("skills: new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, fmt.Errorf("skills: new gcm: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, fmt.Errorf("skills: generate nonce: %w", err)
	}

	sealed := gcm.Seal(nil, nonce, plaintext, nil)
	return sealed, nonce, nil
}

// Decrypt decrypts a skill body previously encrypted with Encrypt.
func Decrypt(ctx context.Context, workspaceID uuid.UUID, ciphertext, iv []byte, store KeyStore) ([]byte, error) {
	key, err := store.GetOrCreateWorkspaceKey(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("skills: get workspace key: %w", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("skills: new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("skills: new gcm: %w", err)
	}

	plaintext, err := gcm.Open(nil, iv, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("skills: decrypt: %w", err)
	}
	return plaintext, nil
}

// WrapKey encrypts a 32-byte workspace key with the root key using AES-256-GCM.
// Used by KeyStore implementations when persisting a newly generated workspace key.
func WrapKey(workspaceKey, rootKey []byte) (ciphertext, iv []byte, err error) {
	return encryptRaw(workspaceKey, rootKey)
}

// UnwrapKey decrypts a workspace key that was wrapped with WrapKey.
func UnwrapKey(ciphertext, iv, rootKey []byte) ([]byte, error) {
	return decryptRaw(ciphertext, iv, rootKey)
}

// MustLoadRootKey reads COLLECTIVE_ROOT_KEY from the environment and returns the
// decoded 32-byte key. Panics if the variable is missing or malformed — a missing
// root key is a fatal misconfiguration that must be caught at startup, not at
// request time.
func MustLoadRootKey() []byte {
	raw := os.Getenv("COLLECTIVE_ROOT_KEY")
	if raw == "" {
		panic("skills: COLLECTIVE_ROOT_KEY is not set — generate with: openssl rand -hex 32")
	}
	key, err := hex.DecodeString(raw)
	if err != nil {
		panic(fmt.Sprintf("skills: COLLECTIVE_ROOT_KEY is not valid hex: %v", err))
	}
	if len(key) != 32 {
		panic(fmt.Sprintf("skills: COLLECTIVE_ROOT_KEY must be 32 bytes (64 hex chars), got %d bytes", len(key)))
	}
	return key
}

// MustLoadSigningKeys reads COLLECTIVE_SIGNING_PRIVATE_KEY and
// COLLECTIVE_SIGNING_PUBLIC_KEY from the environment and returns them as raw
// bytes: a 64-byte Ed25519 private key (seed followed by public key) and its
// 32-byte public key, both hex encoded. Panics on a missing or malformed value,
// or if the two are not a pair, so the fault shows at startup and not on the
// first bundle request. No panic message contains key material.
func MustLoadSigningKeys() (privateKey, publicKey []byte) {
	privateKey = mustLoadHexKey("COLLECTIVE_SIGNING_PRIVATE_KEY", ed25519.PrivateKeySize)
	publicKey = mustLoadHexKey("COLLECTIVE_SIGNING_PUBLIC_KEY", ed25519.PublicKeySize)
	derived := ed25519.NewKeyFromSeed(privateKey[:ed25519.SeedSize])
	if subtle.ConstantTimeCompare(derived, privateKey) != 1 {
		panic("skills: COLLECTIVE_SIGNING_PRIVATE_KEY is not a consistent Ed25519 key: " +
			"its last 32 bytes are not the public key of its first 32 (the seed); " + signingKeyHint)
	}
	if !bytes.Equal(derived[ed25519.SeedSize:], publicKey) {
		panic("skills: COLLECTIVE_SIGNING_PUBLIC_KEY does not match COLLECTIVE_SIGNING_PRIVATE_KEY; " + signingKeyHint)
	}
	return
}

// signingKeyHint tells the operator where a working recipe is.
const signingKeyHint = "generate both as .env.example shows"

func mustLoadHexKey(envVar string, expectedLen int) []byte {
	raw := os.Getenv(envVar)
	if raw == "" {
		panic(fmt.Sprintf("skills: %s is not set", envVar))
	}
	key, err := hex.DecodeString(raw)
	if err != nil {
		// err names the offending character, which is part of the key: leave it out.
		panic(fmt.Sprintf("skills: %s is not valid hex", envVar))
	}
	if len(key) != expectedLen {
		panic(fmt.Sprintf("skills: %s must be %d bytes (%d hex chars), got %d bytes; %s",
			envVar, expectedLen, 2*expectedLen, len(key), signingKeyHint))
	}
	return key
}

// ErrDecrypt is returned when decryption fails (wrong key, tampered ciphertext).
var ErrDecrypt = errors.New("skills: decryption failed")

func encryptRaw(plaintext, key []byte) (ciphertext, iv []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	return gcm.Seal(nil, nonce, plaintext, nil), nonce, nil
}

func decryptRaw(ciphertext, iv, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrDecrypt
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrDecrypt
	}
	plaintext, err := gcm.Open(nil, iv, ciphertext, nil)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}
