// safeguards_registry_adapter.go — composition-root glue between
// internal/safeguards.AccessResolver and package main's accessResolver
// (registry_client.go), whose ResolveAccess returns the much larger
// registryAgent/registryAccessResponse shapes.
package main

import (
	"context"
	"errors"

	"github.com/eyelock/collective/services/gateway/internal/safeguards"
)

type safeguardsRegistryAdapter struct {
	resolver accessResolver
}

func (a safeguardsRegistryAdapter) ResolveAccess(ctx context.Context, collectiveSlug, agentID, callerID string) (safeguards.Agent, bool, error) {
	ar, err := a.resolver.ResolveAccess(ctx, collectiveSlug, agentID, callerID)
	if err != nil {
		if errors.Is(err, errAgentNotFound) {
			return safeguards.Agent{}, false, safeguards.ErrAgentNotFound
		}
		return safeguards.Agent{}, false, err
	}
	return safeguards.Agent{
		ID:            ar.Agent.ID,
		Name:          ar.Agent.Name,
		OwnerPartner:  ar.Agent.OwnerPartner,
		OwnerUsername: ar.Agent.OwnerUsername,
		OwnerScope:    ar.Agent.OwnerScope,
	}, ar.Access.Allowed, nil
}
