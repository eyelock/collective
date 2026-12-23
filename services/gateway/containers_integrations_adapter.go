// containers_integrations_adapter.go — composition-root glue between
// internal/containers.IntegrationCredsResolver (a narrow, locally-defined
// interface the containers package can compile without importing package
// main) and internal/integrations.Store plus integrations.AdapterTypeForSpine
// (integrations moved in ADR-0179 Tier 2 slice 4), which return/use
// integrations.IntegrationHead. Nothing but a type conversion plus a forward —
// internal/containers.IntegrationHead mirrors it field-for-field (ADR-0179
// Tier 2 slice 3).
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/containers"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
)

type containersIntegrationsAdapter struct {
	store integrations.Store
}

func (a containersIntegrationsAdapter) IntegrationHead(ctx context.Context, collectiveID, integrationID string) (containers.IntegrationHead, bool, error) {
	head, found, err := a.store.IntegrationHead(ctx, collectiveID, integrationID)
	if err != nil || !found {
		return containers.IntegrationHead{}, found, err
	}
	return containers.IntegrationHead{
		OwnerScope:    head.OwnerScope,
		PartnerID:     head.PartnerID,
		Kind:          head.Kind,
		EnabledSpines: head.EnabledSpines,
	}, true, nil
}

func (a containersIntegrationsAdapter) GetPartnerIntegrationCreds(ctx context.Context, integrationID string) (map[string]string, error) {
	return a.store.GetPartnerIntegrationCreds(ctx, integrationID)
}

func (a containersIntegrationsAdapter) AdapterTypeForSpine(kind, spine string) (string, bool) {
	return integrations.AdapterTypeForSpine(kind, spine)
}
