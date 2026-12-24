// safeguards_wrapper.go — applySafeguards is called directly (with a
// registryAgent) from approval.go, concierge_confirmation.go, main.go, and
// runtime.go — every real path that composes an assistant reply, not just
// the preview endpoint (handlers_safeguards.go, moved to internal/
// safeguards). Kept as a thin forwarding wrapper so those four call sites
// don't need touching: the actual logic now lives in and is owned by
// internal/safeguards.
package main

import (
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/safeguards"
)

func applySafeguards(agent registryAgent) apitypes.Safeguards {
	return safeguards.ApplySafeguards(safeguards.Agent{
		ID:            agent.ID,
		Name:          agent.Name,
		OwnerPartner:  agent.OwnerPartner,
		OwnerUsername: agent.OwnerUsername,
		OwnerScope:    agent.OwnerScope,
	})
}
