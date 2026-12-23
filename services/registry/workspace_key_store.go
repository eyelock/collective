package main

import (
	"context"
	"crypto/rand"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
)

// pgxKeyStore is the Postgres-backed implementation of skills.KeyStore.
// It stores per-workspace AES-256 keys encrypted by the collective root key.
type pgxKeyStore struct {
	pool    *pgxpool.Pool
	rootKey []byte // 32-byte AES-256 root key from COLLECTIVE_ROOT_KEY
}

// GetOrCreateWorkspaceKey returns the plaintext 32-byte workspace key.
// On first call for a workspace it generates a key, wraps it with the root key,
// and persists the ciphertext. Concurrent calls for the same workspace are safe
// via INSERT ... ON CONFLICT DO NOTHING followed by a SELECT.
func (s *pgxKeyStore) GetOrCreateWorkspaceKey(ctx context.Context, workspaceID uuid.UUID) ([]byte, error) {
	// Try to read an existing key first (common path).
	key, err := s.loadKey(ctx, workspaceID)
	if err == nil {
		return key, nil
	}
	if err != pgx.ErrNoRows {
		return nil, fmt.Errorf("workspace_key: load: %w", err)
	}

	// Generate, wrap, and persist.
	rawKey := make([]byte, 32)
	if _, err := rand.Read(rawKey); err != nil {
		return nil, fmt.Errorf("workspace_key: generate: %w", err)
	}
	ct, iv, err := skills.WrapKey(rawKey, s.rootKey)
	if err != nil {
		return nil, fmt.Errorf("workspace_key: wrap: %w", err)
	}

	// Encode as iv||ciphertext in a single BYTEA column.
	combined := make([]byte, len(iv)+len(ct))
	copy(combined, iv)
	copy(combined[len(iv):], ct)

	_, err = s.pool.Exec(ctx, `
		INSERT INTO workspace_keys (workspace_id, key_ciphertext, algorithm)
		VALUES ($1, $2, 'AES-256-GCM')
		ON CONFLICT (workspace_id) DO NOTHING`,
		workspaceID, combined,
	)
	if err != nil {
		return nil, fmt.Errorf("workspace_key: persist: %w", err)
	}

	// Re-read in case a concurrent insert won the race.
	return s.loadKey(ctx, workspaceID)
}

func (s *pgxKeyStore) loadKey(ctx context.Context, workspaceID uuid.UUID) ([]byte, error) {
	var combined []byte
	err := s.pool.QueryRow(ctx,
		`SELECT key_ciphertext FROM workspace_keys WHERE workspace_id = $1`,
		workspaceID,
	).Scan(&combined)
	if err != nil {
		return nil, err
	}

	// combined = iv (12 bytes) || ciphertext.
	if len(combined) < 13 {
		return nil, fmt.Errorf("workspace_key: stored value too short (%d bytes)", len(combined))
	}
	iv := combined[:12]
	ct := combined[12:]
	return skills.UnwrapKey(ct, iv, s.rootKey)
}
