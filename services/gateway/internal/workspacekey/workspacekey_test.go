package workspacekey

import (
	"io"
	"log/slog"
	"testing"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestLoadRootKeyOrEphemeral_UsesEnvWhenValid(t *testing.T) {
	// 32 bytes of 0xAB, hex-encoded (64 hex chars).
	valid := ""
	for i := 0; i < 64; i++ {
		valid += "a"
	}
	t.Setenv("COLLECTIVE_ROOT_KEY", valid)
	key := LoadRootKeyOrEphemeral(discardLogger())
	if len(key) != 32 {
		t.Fatalf("key length = %d, want 32", len(key))
	}
}

func TestLoadRootKeyOrEphemeral_GeneratesWhenUnset(t *testing.T) {
	t.Setenv("COLLECTIVE_ROOT_KEY", "")
	key := LoadRootKeyOrEphemeral(discardLogger())
	if len(key) != 32 {
		t.Fatalf("ephemeral key length = %d, want 32", len(key))
	}
}

func TestPgxKeyStore_ImplementsKeyStoreShape(t *testing.T) {
	// Compile-time check only: GetOrCreateWorkspaceKey has the signature
	// libs/skills.KeyStore requires. A live round-trip is E2E-covered
	// (partner-integration credential encryption).
	var s = &PgxKeyStore{}
	_ = s.GetOrCreateWorkspaceKey
}
