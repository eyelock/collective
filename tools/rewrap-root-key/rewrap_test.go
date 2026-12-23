package main

import (
	"bytes"
	"crypto/rand"
	"testing"

	"github.com/eyelock/collective/libs/skills"
)

func mustRand(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return b
}

// makeStored produces a workspace_keys.key_ciphertext value (iv || ciphertext)
// exactly as services/registry/workspace_key_store.go does: wrap the 32-byte
// workspace key with the root and prepend the iv.
func makeStored(t *testing.T, workspaceKey, root []byte) []byte {
	t.Helper()
	ct, iv, err := skills.WrapKey(workspaceKey, root)
	if err != nil {
		t.Fatalf("WrapKey: %v", err)
	}
	out := make([]byte, 0, len(iv)+len(ct))
	out = append(out, iv...)
	out = append(out, ct...)
	return out
}

// unwrapStored is the read path: split iv || ciphertext and UnwrapKey.
func unwrapStored(stored, root []byte) ([]byte, error) {
	return skills.UnwrapKey(stored[ivLen:], stored[:ivLen], root)
}

// TestRewrapFixtureTable is the core guarantee on a fixture "key table": every
// row re-wraps old→new, decrypts to the ORIGINAL key under the new root, and no
// longer decrypts under the old root.
func TestRewrapFixtureTable(t *testing.T) {
	oldRoot := mustRand(t, 32)
	newRoot := mustRand(t, 32)

	// A fixture table: distinct workspace keys, each wrapped under the old root.
	const rows = 8
	workspaceKeys := make([][]byte, rows)
	stored := make([][]byte, rows)
	for i := range workspaceKeys {
		workspaceKeys[i] = mustRand(t, 32)
		stored[i] = makeStored(t, workspaceKeys[i], oldRoot)
	}

	for i, s := range stored {
		newStored, err := rewrapCiphertext(s, oldRoot, newRoot)
		if err != nil {
			t.Fatalf("row %d: rewrapCiphertext: %v", i, err)
		}

		// 1. The re-wrapped value decrypts to the ORIGINAL workspace key under the new root.
		got, err := unwrapStored(newStored, newRoot)
		if err != nil {
			t.Fatalf("row %d: unwrap with new root: %v", i, err)
		}
		if !bytes.Equal(got, workspaceKeys[i]) {
			t.Fatalf("row %d: round-trip mismatch under new root", i)
		}

		// 2. The re-wrapped value is NOT openable by the old root (the key really changed).
		if _, err := unwrapStored(newStored, oldRoot); err == nil {
			t.Fatalf("row %d: re-wrapped value still decrypts under the OLD root — not rotated", i)
		}

		// 3. Structure: iv || ciphertext, and a fresh nonce (not the original).
		if len(newStored) <= ivLen {
			t.Fatalf("row %d: re-wrapped value too short (%d)", i, len(newStored))
		}
		if bytes.Equal(newStored[:ivLen], s[:ivLen]) {
			t.Fatalf("row %d: nonce was reused on re-wrap", i)
		}
	}
}

// TestRewrapWrongOldRootFails: a row the supplied old root cannot open must abort
// (guards a wrong "old" key or a double application), never silently corrupt.
func TestRewrapWrongOldRootFails(t *testing.T) {
	realOld := mustRand(t, 32)
	wrongOld := mustRand(t, 32)
	newRoot := mustRand(t, 32)

	stored := makeStored(t, mustRand(t, 32), realOld)

	if _, err := rewrapCiphertext(stored, wrongOld, newRoot); err == nil {
		t.Fatal("expected error re-wrapping with the wrong old root, got nil")
	}
}

// TestRewrapIdempotencyGuard: re-running a rotation with the now-stale old root
// against already-rotated data fails loudly (the rows are under the new root, the
// old root can't open them) — there is no silent double-rotation.
func TestRewrapIdempotencyGuard(t *testing.T) {
	oldRoot := mustRand(t, 32)
	newRoot := mustRand(t, 32)

	stored := makeStored(t, mustRand(t, 32), oldRoot)
	rotated, err := rewrapCiphertext(stored, oldRoot, newRoot)
	if err != nil {
		t.Fatalf("first rewrap: %v", err)
	}
	// Replaying old->new on already-new data must fail.
	if _, err := rewrapCiphertext(rotated, oldRoot, newRoot); err == nil {
		t.Fatal("expected re-running old->new on rotated data to fail, got nil")
	}
}

// TestRewrapShortValueRejected: a malformed/truncated stored value is rejected,
// not panicked on.
func TestRewrapShortValueRejected(t *testing.T) {
	root := mustRand(t, 32)
	for _, n := range []int{0, 1, ivLen, ivLen} {
		if _, err := rewrapCiphertext(make([]byte, n), root, root); err == nil {
			t.Fatalf("expected error for %d-byte stored value, got nil", n)
		}
	}
}

// TestRewrapRoundTripIsReversible: new->old re-wraps back to the original, so a
// rotation can be reversed while both keys still exist (the rollback story).
func TestRewrapRoundTripIsReversible(t *testing.T) {
	oldRoot := mustRand(t, 32)
	newRoot := mustRand(t, 32)
	wsKey := mustRand(t, 32)

	stored := makeStored(t, wsKey, oldRoot)
	forward, err := rewrapCiphertext(stored, oldRoot, newRoot)
	if err != nil {
		t.Fatalf("forward: %v", err)
	}
	back, err := rewrapCiphertext(forward, newRoot, oldRoot)
	if err != nil {
		t.Fatalf("reverse: %v", err)
	}
	got, err := unwrapStored(back, oldRoot)
	if err != nil {
		t.Fatalf("unwrap reversed: %v", err)
	}
	if !bytes.Equal(got, wsKey) {
		t.Fatal("reversed re-wrap did not restore the original workspace key")
	}
}
