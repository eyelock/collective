// webhooks_wrapper.go — composes internal/webhooks.Deps from *server's own
// fields. Built fresh per call (like platformModelAdminDeps) since the
// InboundEventLogger and SpineWriter-factory adapters each close over the
// live *server.
//
// discussionSpineWriter/taskSpineWriter (internal/spinewriters, moved in the
// prior slice) are package-main structs that hold *server directly by
// design — see spine_writers_wrapper.go. webhooks.Deps can't reference
// *server, so NewDiscussionWriter/NewTaskWriter are closures that construct
// the exact original `&discussionSpineWriter{srv: s, ...}` /
// `&taskSpineWriter{srv: s, ...}` literals — unchanged from before this
// move, just relocated here from handleInboundWebhook's body.
package main

import (
	"context"

	"github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
	"github.com/eyelock/collective/services/gateway/internal/webhooks"
)

func (s *server) webhooksDeps() *webhooks.Deps {
	return &webhooks.Deps{
		Logger:           s.logger,
		Collectives:      s.collectives,
		IntegrationCreds: webhooksIntegrationsAdapter{store: s.partnerIntegrations},
		EventLog:         webhooksEventLogAdapter{srv: s},
		Dedup:            s.webhookDedup,
		Echos:            s.echos,
		NewDiscussionWriter: func(collectiveID, channelType string, via inbound.Via) discussion.SpineWriter {
			return &discussionSpineWriter{srv: s, collectiveID: collectiveID, channelType: channelType, via: via}
		},
		NewTaskWriter: func(collectiveID, adapterType string, via inbound.Via) task.SpineWriter {
			return &taskSpineWriter{srv: s, collectiveID: collectiveID, adapter: adapterType, via: via}
		},
	}
}

// webhooksIntegrationsAdapter narrows internal/integrations.Store to the one
// method webhooks needs.
type webhooksIntegrationsAdapter struct {
	store integrations.Store
}

func (a webhooksIntegrationsAdapter) ListCredentialsForKindSpine(ctx context.Context, collectiveID, kind, spine string) ([]webhooks.InstanceCreds, error) {
	rows, err := a.store.ListCredentialsForKindSpine(ctx, collectiveID, kind, spine)
	if err != nil {
		return nil, err
	}
	out := make([]webhooks.InstanceCreds, len(rows))
	for i, row := range rows {
		out[i] = webhooks.InstanceCreds{
			Via: inbound.Via{
				IntegrationID:   row.ID,
				CollectiveOwned: row.OwnerScope == integrations.OwnerScopeCollective,
				OwnerPartnerID:  row.PartnerID,
			},
			Creds: row.Creds,
		}
	}
	return out, nil
}

// webhooksEventLogAdapter forwards to *server's shared logInboundEvent
// helper (main.go) — also called from internal_dispatch.go (a different,
// not-yet-moved domain), so the logic itself stays there, not duplicated.
type webhooksEventLogAdapter struct {
	srv *server
}

func (a webhooksEventLogAdapter) LogInboundEvent(ctx context.Context, collectiveID, adapterType, deliveryID string, payload []byte) {
	a.srv.logInboundEvent(ctx, collectiveID, adapterType, deliveryID, payload)
}
