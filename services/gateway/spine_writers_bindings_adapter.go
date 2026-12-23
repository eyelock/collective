// spine_writers_bindings_adapter.go — composition-root glue between
// internal/spinewriters.BindingsWriter and package main's bindingStore
// (binding_store.go), whose interface carries every binding operation, not
// just the one (CreateDiscussionBinding) spine_writers needs to materialise
// a channel-ingest anchor (ADR-0114).
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/spinewriters"
)

type spineWritersBindingsAdapter struct {
	store bindingStore
}

var _ spinewriters.BindingsWriter = spineWritersBindingsAdapter{}

func (a spineWritersBindingsAdapter) CreateDiscussionBinding(ctx context.Context, collectiveID, scopeType, scopeID, adapterType, externalRef string, isPrimary bool, partnerIntegrationID, containerID *string, containerProvisioned bool) (string, error) {
	return a.store.CreateDiscussionBinding(ctx, collectiveID, scopeType, scopeID, adapterType, externalRef, isPrimary, partnerIntegrationID, containerID, containerProvisioned)
}
