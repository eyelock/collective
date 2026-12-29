// identity_proof_wrapper.go composes internal/identityproof.Deps from *server's
// own fields, adapting the integrations store to what a proof reads of it.
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/identityproof"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
)

func (s *server) identityProofDeps() *identityproof.Deps {
	return &identityproof.Deps{
		Logger:       s.logger,
		Collectives:  s.collectives,
		Store:        identityproof.PgxStore{Pool: s.db},
		Integrations: identityProofIntegrations{store: s.partnerIntegrations},
		Sender:       s.delivery,
		WebURL:       s.webURL,
	}
}

type identityProofIntegrations struct{ store integrations.Store }

func (a identityProofIntegrations) Lookup(ctx context.Context, collectiveID, integrationID string) (identityproof.Integration, bool, error) {
	head, found, err := a.store.IntegrationHead(ctx, collectiveID, integrationID)
	if err != nil || !found {
		return identityproof.Integration{}, false, err
	}
	return identityproof.Integration{
		Kind:            head.Kind,
		CollectiveOwned: head.OwnerScope == integrations.OwnerScopeCollective,
		OwnerPartnerID:  head.PartnerID,
	}, true, nil
}

func (a identityProofIntegrations) Credentials(ctx context.Context, integrationID string) (map[string]string, error) {
	return a.store.GetPartnerIntegrationCreds(ctx, integrationID)
}
