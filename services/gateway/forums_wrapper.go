// forums_wrapper.go — composition-root glue between internal/forums' narrow
// interfaces and package main's not-yet-moved domains (ADR-0179 Tier 2 slice
// 8): the registry client (registry_client.go), the llm/llm_core dispatch
// pipeline (llm_resolve.go/agent_invoke.go/provider.go), the skill-
// definitions domain (skill_injection.go), and bindings (binding_fanout.go/
// handlers_bindings.go, moving last). Also two thin *server-method wrappers
// (postDiscussionReplyWithProvenance, memberSlackHandle) that forward to
// srv.forumsDeps, preserving package main's original call sites in
// internal_dispatch.go and binding_fanout.go unchanged.
package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/outboxemit"
	"github.com/eyelock/collective/services/gateway/internal/pending"
)

// ---- AccessResolver -----------------------------------------------------

// forumsRegistryAdapter adapts package main's accessResolver (registry_client.go,
// whose ResolveAccess returns the much larger registryAgent/registryAccessResponse
// shapes) to forums.AccessResolver.
type forumsRegistryAdapter struct {
	resolver accessResolver
}

func (a forumsRegistryAdapter) ResolveAccess(ctx context.Context, collectiveSlug, agentID, callerID string) (forums.Agent, bool, error) {
	ar, err := a.resolver.ResolveAccess(ctx, collectiveSlug, agentID, callerID)
	if err != nil {
		return forums.Agent{}, false, err
	}
	// A mention asks for a reply, so it takes the level rule of a run.
	return registryAgentToForums(ar.Agent), ar.Access.Allowed && levelAllows(ar.Access.Level, "assistant"), nil
}

func registryAgentToForums(a registryAgent) forums.Agent {
	return forums.Agent{
		ID:              a.ID,
		Name:            a.Name,
		OwnerUsername:   a.OwnerUsername,
		OwnerPartner:    a.OwnerPartner,
		OwnerScope:      a.OwnerScope,
		ResponseField:   a.ResponseField,
		SystemPrompt:    a.SystemPrompt,
		PreferredVendor: a.PreferredVendor,
		PreferredModel:  a.PreferredModel,
		RuntimeURL:      a.RuntimeURL,

		RequiresApproval: a.RequiresApproval,
	}
}

// ---- AgentInvoker ---------------------------------------------------------

// forumsAgentInvoker runs a mentioned agent under the same approval and runtime
// rules as POST /v1/interactions — forums doesn't care how, only the raw
// result/status/usage a forum-mention reply needs.
type forumsAgentInvoker struct {
	srv *server
}

func (a forumsAgentInvoker) Invoke(ctx context.Context, agent forums.Agent, collectiveID, callerID string, payload json.RawMessage, skillsContext string) (json.RawMessage, string, *outboxemit.Usage, bool) {
	ra := registryAgent{
		ID:               agent.ID,
		Name:             agent.Name,
		OwnerUsername:    agent.OwnerUsername,
		OwnerPartner:     agent.OwnerPartner,
		OwnerScope:       agent.OwnerScope,
		ResponseField:    agent.ResponseField,
		SystemPrompt:     agent.SystemPrompt,
		PreferredVendor:  agent.PreferredVendor,
		PreferredModel:   agent.PreferredModel,
		RuntimeURL:       agent.RuntimeURL,
		RequiresApproval: agent.RequiresApproval,
	}
	req := apitypes.InteractRequest{AgentID: ra.ID, EngagementLevel: "assistant", Payload: payload}
	if needsOwnerApproval(ra) {
		// Queued for the owner: no reply yet. Refused: forums tells whoever asked.
		_, _, err := a.srv.park(ctx, collectiveID, ra, callerID, req)
		if errors.Is(err, pending.ErrOwnerDeactivated) {
			note, _ := json.Marshal(reasonNotTakingRequests)
			return note, forums.StatusNotTakingRequests, nil, false
		}
		if err != nil {
			a.srv.logger.Error("park for approval failed", "err", err, "agent", ra.Name)
			return nil, forums.StatusNotQueued, nil, false
		}
		return nil, "pending_approval", nil, false
	}
	run := a.srv.runAgent(ctx, agentRun{
		CollectiveID: collectiveID, CollectiveSlug: authctx.CollectiveSlug(ctx), CallerID: callerID,
		Agent: ra, Req: req, SkillsContext: &skillsContext,
	})
	return run.Result, run.Status, emitUsage(run.Usage), true
}

// ---- SkillContextComposer -------------------------------------------------

// forumsSkillsAdapter adapts package main's composeSkillsContext
// (skill_injection.go — the skill-definitions domain, not yet moved) to
// forums.SkillContextComposer.
type forumsSkillsAdapter struct {
	srv *server
}

func (a forumsSkillsAdapter) ComposeSkillsContext(ctx context.Context, agentID, collectiveSlug string) string {
	return a.srv.composeSkillsContext(ctx, agentID, collectiveSlug)
}

// ---- BindingsGateway --------------------------------------------------

// forumsBindingsAdapter adapts bindings' own package-main pieces (still flat
// — bindings moves last, ADR-0179 slice 9) to forums.BindingsGateway: one
// direct store method (ListBindingsForDiscussion, on s.bindings) and two
// *server methods defined in bindings' own files (mirrorDiscussionViaBindings
// ~ binding_fanout.go; forumBindingAuthz ~ handlers_bindings.go).
type forumsBindingsAdapter struct {
	srv *server
}

func (a forumsBindingsAdapter) ListBindingsForDiscussion(ctx context.Context, collectiveID, discussionID string) ([]forums.BindingRef, error) {
	if a.srv.bindings == nil {
		return nil, nil
	}
	binds, err := a.srv.bindings.ListBindingsForDiscussion(ctx, collectiveID, discussionID)
	if err != nil {
		return nil, err
	}
	out := make([]forums.BindingRef, len(binds))
	for i, b := range binds {
		out[i] = forums.BindingRef{AdapterType: b.AdapterType}
	}
	return out, nil
}

func (a forumsBindingsAdapter) MirrorDiscussionViaBindings(ctx context.Context, collectiveID, discussionID, spineMessageID, body, authorLabel, authorPartner string) {
	a.srv.mirrorDiscussionViaBindings(ctx, collectiveID, discussionID, spineMessageID, body, authorLabel, authorPartner)
}

func (a forumsBindingsAdapter) ForumBindingAuthz(ctx context.Context, collectiveID, scopeType, scopeID, callerID string) (owns, manage bool, err error) {
	return a.srv.forumBindingAuthz(ctx, collectiveID, scopeType, scopeID, callerID)
}

// ---- ExternalAuthorsResolver ------------------------------------------

// forumsExternalAuthorsAdapter adapts external_authors' own package-main
// wrappers (external_authors_wrapper.go, from the already-merged
// move-external_authors slice) to forums.ExternalAuthorsResolver.
type forumsExternalAuthorsAdapter struct {
	srv *server
}

func (a forumsExternalAuthorsAdapter) ResolveExternalStarters(ctx context.Context, collectiveID string, ds []forums.DiscussionSummary) []forums.DiscussionSummary {
	return a.srv.resolveExternalStarters(ctx, collectiveID, ds)
}

func (a forumsExternalAuthorsAdapter) ResolveRowAuthors(ctx context.Context, collectiveID string, refs []inbound.ExternalAuthorRef) map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor {
	return a.srv.resolveRowAuthors(ctx, collectiveID, refs)
}

// ---- thin *server-method wrappers preserving original call sites ------

// postDiscussionReplyWithProvenance forwards to forumsDeps — the inbound
// email round-trip's call site in internal_dispatch.go is unchanged.
func (s *server) postDiscussionReplyWithProvenance(ctx context.Context, collectiveID, callerID, discussionID, text string, attrs map[string]string) (int, string) {
	return s.forumsDeps.PostDiscussionReplyWithProvenance(ctx, collectiveID, callerID, discussionID, text, attrs)
}

// memberSlackHandle — the *server-method wrapper kept here specifically for
// bindings' native-identity mirror (binding_fanout.go) — is gone: bindings
// moved (ADR-0179 Tier 2 slice 9) and now calls forumsDeps.MemberSlackHandle
// directly via its own SlackHandles field (*forums.Deps satisfies bindings'
// narrow SlackHandleResolver interface structurally, no wrapper needed).
