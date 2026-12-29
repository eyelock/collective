// Package workspacekey is the gateway-local skills.KeyStore for partner
// integration credential encryption (ADR-0070). Mirrors the registry's
// implementation: per-workspace AES-256 keys wrapped by the collective root
// key and stored in workspace_keys. The gateway needs direct access to
// decrypt credentials on the dispatch path without an extra HTTP hop
// (ADR-0176 Tier 1).
package workspacekey

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
	"github.com/eyelock/collective/libs/skillversions"
)

// LoadRootKeyOrEphemeral reads COLLECTIVE_ROOT_KEY from the environment.
// If unset (e.g. in local dev), a random ephemeral key is generated and a
// warning is logged — partner integration credentials encrypted with it
// will not survive a gateway restart. In production the env var must be set.
func LoadRootKeyOrEphemeral(logger *slog.Logger) []byte {
	if raw := os.Getenv("COLLECTIVE_ROOT_KEY"); raw != "" {
		key, err := hex.DecodeString(raw)
		if err == nil && len(key) == 32 {
			return key
		}
		logger.Error("COLLECTIVE_ROOT_KEY is set but malformed — must be 64 hex chars; using ephemeral key")
	} else {
		logger.Warn("COLLECTIVE_ROOT_KEY is not set — generating ephemeral dev key; partner integration credentials will not survive restart")
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic("gateway: failed to generate ephemeral root key: " + err.Error())
	}
	return key
}

// PgxKeyStore implements libs/skills.KeyStore against Postgres.
type PgxKeyStore struct {
	Pool    *pgxpool.Pool
	RootKey []byte // 32-byte AES-256 root key from COLLECTIVE_ROOT_KEY
	tx      pgx.Tx // set by OnTx: read on the caller's transaction, not the pool
}

var _ skillversions.TxKeyStore = (*PgxKeyStore)(nil)

// OnTx returns the store bound to tx (skillversions.TxKeyStore).
func (s *PgxKeyStore) OnTx(tx pgx.Tx) skills.KeyStore {
	return &PgxKeyStore{Pool: s.Pool, RootKey: s.RootKey, tx: tx}
}

func (s *PgxKeyStore) db() keyDB {
	if s.tx != nil {
		return s.tx
	}
	return s.Pool
}

// keyDB is what both a pool and a transaction offer the key store.
type keyDB interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *PgxKeyStore) GetOrCreateWorkspaceKey(ctx context.Context, workspaceID uuid.UUID) ([]byte, error) {
	key, err := s.loadKey(ctx, workspaceID)
	if err == nil {
		return key, nil
	}
	if err != pgx.ErrNoRows {
		return nil, fmt.Errorf("workspace_key: load: %w", err)
	}

	rawKey := make([]byte, 32)
	if _, err := rand.Read(rawKey); err != nil {
		return nil, fmt.Errorf("workspace_key: generate: %w", err)
	}
	ct, iv, err := skills.WrapKey(rawKey, s.RootKey)
	if err != nil {
		return nil, fmt.Errorf("workspace_key: wrap: %w", err)
	}

	combined := make([]byte, len(iv)+len(ct))
	copy(combined, iv)
	copy(combined[len(iv):], ct)

	_, err = s.db().Exec(ctx, `
		INSERT INTO workspace_keys (workspace_id, key_ciphertext, algorithm)
		VALUES ($1, $2, 'AES-256-GCM')
		ON CONFLICT (workspace_id) DO NOTHING`,
		workspaceID, combined,
	)
	if err != nil {
		return nil, fmt.Errorf("workspace_key: persist: %w", err)
	}

	return s.loadKey(ctx, workspaceID)
}

func (s *PgxKeyStore) loadKey(ctx context.Context, workspaceID uuid.UUID) ([]byte, error) {
	var combined []byte
	err := s.db().QueryRow(ctx,
		`SELECT key_ciphertext FROM workspace_keys WHERE workspace_id = $1`,
		workspaceID,
	).Scan(&combined)
	if err != nil {
		return nil, err
	}
	if len(combined) < 13 {
		return nil, fmt.Errorf("workspace_key: stored value too short (%d bytes)", len(combined))
	}
	iv := combined[:12]
	ct := combined[12:]
	return skills.UnwrapKey(ct, iv, s.RootKey)
}
