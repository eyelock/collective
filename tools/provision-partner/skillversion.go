package main

import (
	"context"

	"github.com/google/uuid"
)

// workspaceKey adapts a workspace key this tool already holds to the
// skills.KeyStore interface that libs/skillversions decrypts through, so a
// seeded or copied skill freezes its version exactly as the registry's do.
type workspaceKey []byte

func (k workspaceKey) GetOrCreateWorkspaceKey(context.Context, uuid.UUID) ([]byte, error) {
	return k, nil
}
