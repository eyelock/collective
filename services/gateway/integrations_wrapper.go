// integrations_wrapper.go — composition-root glue for internal/integrations
// (ADR-0179 Tier 2 slice 4) and thin compatibility surface for callers that
// haven't moved yet.
//
// integrationsDeps() builds *integrations.Deps fresh from *server's own
// fields each call — same shape as webhooksDeps()/platformModelAdminDeps.
// bindings (package main, not yet moved) calls requireIntegrationManage
// directly for its own lender-rule checks on a collective-owned credential;
// that method now just forwards to internal/integrations.
//
// calendarIntegrationRow is a type ALIAS (not a new type) onto
// integrations.CalendarIntegrationRow so schedule_partner_integrations_
// adapter_test.go's existing calendarIntegrationRow{...} literals keep
// compiling unchanged against the retyped s.partnerIntegrations field.
//
// integrationOwnerPartner/integrationOwnerCollective leaf-duplicate
// internal/integrations' owner-scope tags (ADR-0179 Stage-0-style, zero
// domain logic) for callers that haven't moved yet: bindings' lender-rule
// checks and the LLM dispatch resolver's key-scope lookups.
package main

import (
	"context"
	"net/http"

	"github.com/eyelock/collective/services/gateway/internal/integrations"
)

const (
	integrationOwnerPartner    = "partner"
	integrationOwnerCollective = "collective"
)

type calendarIntegrationRow = integrations.CalendarIntegrationRow

func (s *server) integrationsDeps() *integrations.Deps {
	return &integrations.Deps{
		Store:        s.partnerIntegrations,
		Collectives:  s.collectives,
		Perms:        s.perms,
		Logger:       s.logger,
		Signer:       s.signer,
		Schedule:     s.schedule,
		ScheduleDeps: s.scheduleDeps,
		LLM:          llmKeyValidatorAdapter{client: s.llm},
	}
}

// requireIntegrationManage forwards to internal/integrations — kept as a
// *server method because bindings (not yet moved) calls it directly.
func (s *server) requireIntegrationManage(w http.ResponseWriter, r *http.Request, collectiveID, callerID, reason string) bool {
	return s.integrationsDeps().RequireIntegrationManage(w, r, collectiveID, callerID, reason)
}

// llmKeyValidatorAdapter narrows *LLMClient to the one method the
// integrations credential-probe path needs.
type llmKeyValidatorAdapter struct {
	client *LLMClient
}

func (a llmKeyValidatorAdapter) ValidateKey(ctx context.Context, vendor, apiKey string) error {
	return a.client.validateKey(ctx, vendor, apiKey)
}
