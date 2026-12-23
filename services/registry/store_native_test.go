package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

// memKeyStore is an in-memory skills.KeyStore: it mints a deterministic 32-byte
// key per workspace so the crypto round-trip is exercisable without Postgres.
type memKeyStore struct {
	keys map[uuid.UUID][]byte
	err  error
}

func newMemKeyStore() *memKeyStore { return &memKeyStore{keys: map[uuid.UUID][]byte{}} }

func (m *memKeyStore) GetOrCreateWorkspaceKey(_ context.Context, ws uuid.UUID) ([]byte, error) {
	if m.err != nil {
		return nil, m.err
	}
	if k, ok := m.keys[ws]; ok {
		return k, nil
	}
	k := make([]byte, 32)
	copy(k, ws[:]) // deterministic per workspace
	m.keys[ws] = k
	return k, nil
}

// --- native backend: the seam methods all report errNativeInline -------------

func TestNativeBackend_SeamMethodsReportInline(t *testing.T) {
	b := nativeBackend{}
	if b.Type() != "native" {
		t.Fatalf("type = %q", b.Type())
	}
	if _, err := b.List(context.Background(), StoreRef{}); !errors.Is(err, errNativeInline) {
		t.Fatalf("List = %v, want errNativeInline", err)
	}
	if _, _, err := b.Get(context.Background(), StoreRef{}, "k"); !errors.Is(err, errNativeInline) {
		t.Fatalf("Get = %v, want errNativeInline", err)
	}
	if _, err := b.Put(context.Background(), StoreRef{}, "k", nil, BackendItem{}); !errors.Is(err, errNativeInline) {
		t.Fatalf("Put = %v, want errNativeInline", err)
	}
	if err := b.Delete(context.Background(), StoreRef{}, "k"); !errors.Is(err, errNativeInline) {
		t.Fatalf("Delete = %v, want errNativeInline", err)
	}
}

// --- store_crypto: encrypt/decrypt round-trip + workspace-id validation ------

func TestSkillsEncryptor_RoundTrip(t *testing.T) {
	ws := uuid.New().String()
	enc := skillsEncryptor{ks: newMemKeyStore()}

	plain := []byte("the store contents — secret blueprint")
	ct, iv, err := enc.Encrypt(context.Background(), ws, plain)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if bytes.Equal(ct, plain) || len(iv) == 0 {
		t.Fatalf("ciphertext must differ from plaintext and carry an iv")
	}
	got, err := enc.Decrypt(context.Background(), ws, ct, iv)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("round-trip = %q, want %q", got, plain)
	}
}

func TestSkillsEncryptor_RejectsNonUUIDWorkspace(t *testing.T) {
	enc := skillsEncryptor{ks: newMemKeyStore()}
	if _, _, err := enc.Encrypt(context.Background(), "not-a-uuid", []byte("x")); err == nil {
		t.Fatal("encrypt with non-uuid workspace must error")
	}
	if _, err := enc.Decrypt(context.Background(), "not-a-uuid", []byte("x"), []byte("y")); err == nil {
		t.Fatal("decrypt with non-uuid workspace must error")
	}
}

func TestSkillsEncryptor_DecryptWrongWorkspaceFails(t *testing.T) {
	enc := skillsEncryptor{ks: newMemKeyStore()}
	ct, iv, err := enc.Encrypt(context.Background(), uuid.New().String(), []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	// A different workspace key cannot open the sealed bytes (per-workspace scope).
	if _, err := enc.Decrypt(context.Background(), uuid.New().String(), ct, iv); err == nil {
		t.Fatal("decrypt under a different workspace key must fail (per-workspace isolation)")
	}
}
