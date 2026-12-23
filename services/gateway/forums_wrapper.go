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

	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/outboxemit"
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
	return registryAgentToForums(ar.Agent), ar.Access.Allowed, nil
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
	}
}

// ---- AgentInvoker ---------------------------------------------------------

// forumsAgentInvoker adapts package main's resolveLLM + invokeAgent dispatch
// pipeline (llm_resolve.go/agent_invoke.go) to forums.AgentInvoker — forums
// doesn't care how the vendor/key/skills-context resolve, only the raw
// result/status/usage a forum-mention reply needs.
type forumsAgentInvoker struct {
	srv *server
}

func (a forumsAgentInvoker) Invoke(ctx context.Context, agent forums.Agent, collectiveID, callerID string, payload json.RawMessage, skillsContext string) (json.RawMessage, string, *outboxemit.Usage) {
	ra := registryAgent{
		ID:              agent.ID,
		Name:            agent.Name,
		OwnerUsername:   agent.OwnerUsername,
		OwnerPartner:    agent.OwnerPartner,
		OwnerScope:      agent.OwnerScope,
		ResponseField:   agent.ResponseField,
		SystemPrompt:    agent.SystemPrompt,
		PreferredVendor: agent.PreferredVendor,
		PreferredModel:  agent.PreferredModel,
	}
	resolved := a.srv.resolveLLM(ctx, ra, collectiveID, callerID, "")
	result, status, resp := invokeAgent(ctx, a.srv.llm, a.srv.logger, ra, payload, resolved, skillsContext)
	return result, status, emitUsage(resp)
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

func (a forumsExternalAuthorsAdapter) ResolveScopeAuthors(ctx context.Context, collectiveID string, adapters, addresses []string) map[string]inbound.ResolvedAuthor {
	return a.srv.resolveScopeAuthors(ctx, collectiveID, adapters, addresses)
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
