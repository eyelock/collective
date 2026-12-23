// keyEncryptor implementation backed by libs/skills + the per-workspace key store
// (ADR-0062). Adapts the skills package's uuid+KeyStore signature into the string-
// workspace-id seam the store layer depends on, so store handlers stay testable.
package main

import (
	"context"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/skills"
)

type skillsEncryptor struct {
	ks skills.KeyStore
}

func (e skillsEncryptor) Encrypt(ctx context.Context, workspaceID string, plaintext []byte) ([]byte, []byte, error) {
	wsUUID, err := uuid.Parse(workspaceID)
	if err != nil {
		return nil, nil, err
	}
	return skills.Encrypt(ctx, wsUUID, plaintext, e.ks)
}

func (e skillsEncryptor) Decrypt(ctx context.Context, workspaceID string, ct, iv []byte) ([]byte, error) {
	wsUUID, err := uuid.Parse(workspaceID)
	if err != nil {
		return nil, err
	}
	return skills.Decrypt(ctx, wsUUID, ct, iv, e.ks)
}
