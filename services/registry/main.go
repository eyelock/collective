// Registry — Phase 1 walking-skeleton.
//
// File layout:
//
//	main.go                       startup, route table, server struct, core helpers
//	handlers_core_agents.go       list/get/access-check agent endpoints
//	handlers_project_members.go   project Partner + agent member management
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/env"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/skills"
)

type Agent struct {
	ID             string `json:"agent_id"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	Classification string `json:"classification"`
	// OwnerScope is 'partner' (owned by a Partner in a workspace) or
	// 'collective' (owned by the tenant, no owner_partner/workspace) — ADR-0094.
	OwnerScope string `json:"owner_scope"`
	// IsTemplate marks a collective-owned agent as a copy source (ADR-0095):
	// partner creation copies it into the new workspace; admins curate it.
	IsTemplate bool `json:"is_template,omitempty"`
	// HiddenAt is the partner-side soft-hide on their copy (ADR-0095). Non-empty
	// → the agent drops from /me lists, discovery, and the directory, but stays
	// fully editable from the partner's own agents view (hide ≠ delete).
	HiddenAt string `json:"hidden_at,omitempty"`
	// OwnerPartner/OwnerUsername are empty for a collective-owned agent (no owner).
	OwnerPartner  string `json:"owner_partner,omitempty"`
	OwnerUsername string `json:"owner_username,omitempty"`
	SystemPrompt  string `json:"system_prompt"`
	ResponseField string `json:"response_field"`
	RuntimeURL    string `json:"runtime_url"`
	WithdrawnAt   string `json:"withdrawn_at,omitempty"`
	// RequiresApproval gates inbound interactions behind owner approval (FR31, ADR-0054).
	RequiresApproval bool `json:"requires_approval"`
	// Plugin this agent belongs to (ADR-0062). Empty when not part of a plugin.
	PluginID string `json:"plugin_id,omitempty"`
	// Frontmatter JSONB metadata (ADR-0062). Same extensible model as skills.
	Frontmatter json.RawMessage `json:"frontmatter,omitempty"`
	// FR15: risk level classification for domain-appropriate safeguards.
	RiskLevel string `json:"risk_level,omitempty"`
	// FR66: partner-specified preferred model (empty = platform decides).
	PreferredModel string `json:"preferred_model,omitempty"`
	// ADR-0119: partner-specified preferred vendor, typed beside the model
	// (empty = inherit the collective/platform default).
	PreferredVendor string `json:"preferred_vendor,omitempty"`
}

type AccessDecision struct {
	Allowed bool   `json:"allowed"`
	Level   string `json:"level"`
	Reason  string `json:"reason"`
}

type AccessResponse struct {
	Agent  Agent          `json:"agent"`
	Access AccessDecision `json:"access"`
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	port := getenv("REGISTRY_PORT", "7101")
	dbURL := getenv("DATABASE_URL", "postgres://collective:dev@localhost:5432/collective?sslmode=disable")
	issuers := parseIssuerURLs()
	audience := getenv("OIDC_AUDIENCE", "collective-platform")

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		logger.Error("postgres connect failed", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		logger.Error("postgres ping failed", "err", err)
		os.Exit(1)
	}

	collectives, err := newCollectiveCache(ctx, pool)
	if err != nil {
		logger.Error("collective cache init failed", "err", err)
		os.Exit(1)
	}

	authn, err := NewAuthenticator(ctx, issuers, audience, auth.SQLMemberLookup(pool.QueryRow), logger)
	if err != nil {
		logger.Error("authenticator init failed", "err", err, "issuers", issuers)
		os.Exit(1)
	}
	logger.Info("authenticator ready", "issuers", issuers, "audience", audience)

	collectiveIssuer := getenv("COLLECTIVE_ISSUER", "http://localhost:7100")
	collectiveJWKSBase := getenv("COLLECTIVE_JWKS_BASE_URL", "")
	if err := authn.EnableMemberTokens(ctx, collectiveIssuer, collectiveJWKSBase); err != nil {
		logger.Error("member-token JWKS init failed", "err", err, "issuer", collectiveIssuer, "jwks_base", collectiveJWKSBase)
		os.Exit(1)
	}
	logger.Info("member-token trust ready", "collective_issuer", collectiveIssuer, "jwks_base", collectiveJWKSBase)

	publicBaseURL := getenv("REGISTRY_PUBLIC_URL", "http://localhost:"+port)

	// Skill encryption root key — required; panics at startup if missing (ADR-0062).
	rootKey := skills.MustLoadRootKey()
	keyStore := &pgxKeyStore{pool: pool, rootKey: rootKey}

	// Bundle signing keys — optional in dev; bundle served unsigned if unset.
	var signingPriv ed25519.PrivateKey
	var signingPub ed25519.PublicKey
	if privHex := getenv("COLLECTIVE_SIGNING_PRIVATE_KEY", ""); privHex != "" {
		privBytes, pubBytes := skills.MustLoadSigningKeys()
		signingPriv = ed25519.PrivateKey(privBytes)
		signingPub = ed25519.PublicKey(pubBytes)
	}

	srv := newServer(logger, pool, serverConfig{
		collectives:      collectives,
		callTokens:       authn,
		keyStore:         keyStore,
		signingKey:       signingPriv,
		signingPublicKey: signingPub,
		publicBaseURL:    publicBaseURL,
		githubAPIBase:    getenv("GITHUB_API_BASE", ""),
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", srv.handleHealth)
	mux.HandleFunc("GET /v1/agents", srv.handleListAgents)
	mux.HandleFunc("GET /v1/agents/{id}", srv.handleGetAgent)
	mux.HandleFunc("GET /v1/agents/{id}/access", srv.handleAccessCheck)
	mux.HandleFunc("GET /v1/permissions/check", srv.handlePermissionCheck)
	mux.HandleFunc("GET /v1/collectives/skills-native-allowed", srv.handleGetSkillsNativeAllowed)
	mux.HandleFunc("PUT /v1/collectives/skills-native-allowed", srv.handleSetSkillsNativeAllowed)
	// Role assignments as a partner-scoped collection (ADR-0157 wave 4) —
	// grants and revocations are writes on the partner's roles, not RPC verbs.
	mux.HandleFunc("POST /v1/partners/{username}/roles", srv.handleAssignPartnerRole)
	mux.HandleFunc("GET /v1/partners/{username}/roles", srv.handleListPartnerRoles)
	mux.HandleFunc("DELETE /v1/partners/{username}/roles/{slug}", srv.handleRevokePartnerRole)
	mux.HandleFunc("GET /v1/billing/policy", srv.handleGetBillingPolicy)
	mux.HandleFunc("PUT /v1/billing/policy", srv.handlePutBillingPolicy)
	mux.HandleFunc("GET /v1/admin/members", srv.handleListMembers)
	// ADR-0142: member offboarding — internal endpoints called by the gateway.
	mux.HandleFunc("POST /v1/internal/members/{partner_id}/deactivate", srv.handleInternalDeactivateMember)
	mux.HandleFunc("POST /v1/internal/members/{partner_id}/reactivate", srv.handleInternalReactivateMember)
	mux.HandleFunc("DELETE /v1/internal/members/{partner_id}", srv.handleInternalPurgeMember)
	// FR69 privacy + ADR-0099 relationship scoping: the members you can see.
	mux.HandleFunc("GET /v1/members", srv.handleListMembersVisibility)
	// ADR-0099 §3: names-only read over the caller's historical counterparties.
	mux.HandleFunc("GET /v1/members/names", srv.handleMemberNames)
	// #599: Directory filter chips' Partners/Associates breakdown.
	mux.HandleFunc("GET /v1/members/counts", srv.handleMemberCounts)
	// FR69: patch partner display_name + profile_visibility (self or admin).
	mux.HandleFunc("PATCH /v1/partners/{username}", srv.handlePatchPartner)
	// FR71: unauthenticated collective capability profile.
	mux.HandleFunc("GET /v1/public/collective", srv.handlePublicCollective)
	// FR71: admin toggle for public profile.
	mux.HandleFunc("PATCH /v1/admin/collective/public-profile", srv.handleAdminPatchPublicProfile)
	// ADR-0141: admin reads/sets the live-update poll cadence.
	mux.HandleFunc("GET /v1/admin/collective/live-updates", srv.handleAdminGetLiveUpdates)
	mux.HandleFunc("PATCH /v1/admin/collective/live-updates", srv.handleAdminPatchLiveUpdates)
	mux.HandleFunc("POST /v1/forums", srv.handleCreateForum)
	mux.HandleFunc("POST /v1/forums/{id}/slack-bind", srv.handleBindForumSlack)
	mux.HandleFunc("POST /v1/forums/{id}/archive", srv.handleArchiveForum)
	mux.HandleFunc("GET /v1/admin/channels", srv.handleListAdminChannels)
	mux.HandleFunc("GET /v1/admin/audit", srv.handleListAdminAudit)
	mux.HandleFunc("GET /v1/admin/external-identities", srv.handleListHeldHandles)
	mux.HandleFunc("POST /v1/admin/external-identities/{id}/release", srv.handleReleaseHandle)
	// Collective-direct Partner invites (ADR-0120) — the collective on-ramp,
	// gated collective:admin (NOT network:invite). Card-less, no introducer edge.
	mux.HandleFunc("POST /v1/admin/invitations", srv.handleCreateCollectiveInvitation)
	mux.HandleFunc("GET /v1/admin/invitations", srv.handleListCollectiveInvitations)
	mux.HandleFunc("POST /v1/admin/invitations/{id}/revoke", srv.handleRevokeCollectiveInvitation)
	// Partner-invite expiry — a configurable collective knob (was a hardcoded
	// 7-day TTL), mirroring the live-update cadence pattern above.
	mux.HandleFunc("GET /v1/admin/collective/invite-ttl", srv.handleAdminGetInviteTTL)
	mux.HandleFunc("PATCH /v1/admin/collective/invite-ttl", srv.handleAdminPatchInviteTTL)
	// Associate network — the durable relationship edge (ADR-0077). Edges are
	// created by bring-on-board (invitations), not added here; listed/annotated/
	// removed only. Removal cascade-revokes the introducer's grants.
	mux.HandleFunc("GET /v1/workspaces/{slug}/network", srv.handleListNetwork)
	// The Associate's own "who brought me on board" read (ADR-0077 §5) — the
	// inbound-edge counterpart to the introducer-side network list.
	mux.HandleFunc("GET /v1/me/introducer", srv.handleMyIntroducer)
	mux.HandleFunc("PATCH /v1/network/{edge_id}", srv.handleAnnotateEdge)
	mux.HandleFunc("DELETE /v1/network/{edge_id}", srv.handleRemoveFromNetwork)
	// Contractor cards — a Partner's rolodex (ADR-0077, FR6/FR8). Plain CRUD.
	mux.HandleFunc("GET /v1/workspaces/{slug}/cards", srv.handleListCards)
	mux.HandleFunc("POST /v1/workspaces/{slug}/cards", srv.handleCreateCard)
	mux.HandleFunc("PATCH /v1/cards/{id}", srv.handleUpdateCard)
	mux.HandleFunc("DELETE /v1/cards/{id}", srv.handleDeleteCard)
	mux.HandleFunc("GET /v1/partners/{username}/profile", srv.handleGetProfile)
	mux.HandleFunc("PUT /v1/partners/{username}/profile", srv.handlePutProfile)
	// ADR-0167: how the Concierge should treat this Partner. Self-only, so
	// keyed off caller identity (/v1/me/*), not a username path param.
	mux.HandleFunc("GET /v1/me/concierge-settings", srv.handleGetConciergeSettings)
	mux.HandleFunc("PUT /v1/me/concierge-settings", srv.handlePutConciergeSettings)
	mux.HandleFunc("GET /v1/partners/{username}/onboarding", srv.handleGetOnboarding)
	mux.HandleFunc("PATCH /v1/partners/{username}/onboarding", srv.handlePatchOnboarding)
	mux.HandleFunc("GET /v1/network/{edge_id}/messages", srv.handleListMessages)
	mux.HandleFunc("POST /v1/network/{edge_id}/messages", srv.handlePostMessage)
	mux.HandleFunc("POST /v1/workspaces/{slug}/nominations", srv.handleNominate)
	mux.HandleFunc("GET /v1/nominations", srv.handleListNominations)
	mux.HandleFunc("POST /v1/nominations/{id}/approve", srv.handleApproveNomination)
	mux.HandleFunc("POST /v1/nominations/{id}/decline", srv.handleDeclineNomination)

	// Agent ownership-transfer nominations (ADR-0109), split onto their own
	// ownership-transfers collection (ADR-0157 amendment) -- distinct from the
	// unrelated partner-membership nominations collection above, which shares
	// the word "nomination" but not the resource.
	mux.HandleFunc("POST /v1/agents/{id}/ownership-transfers", srv.handleNominateAgent)
	mux.HandleFunc("GET /v1/agents/{id}/ownership-transfers", srv.handleGetAgentNomination)
	mux.HandleFunc("GET /v1/ownership-transfers", srv.handleListAgentNominations)
	mux.HandleFunc("POST /v1/ownership-transfers/{id}/approve", srv.handleApproveAgentNomination)
	mux.HandleFunc("POST /v1/ownership-transfers/{id}/decline", srv.handleDeclineAgentNomination)

	// Internal collective marketplace (ADR-0133 §4, S8, #349). Owner opts a
	// skill in/out; browsing is workspace-scoped (excludes the caller's own
	// skills); install is copy-on-approval (never a live reference).
	// The marketplace listing is a singleton sub-resource (ADR-0157 wave 4):
	// POST creates it, DELETE removes it — no list/unlist verb pair.
	mux.HandleFunc("POST /v1/skills/{id}/listing", srv.handleListSkill)
	mux.HandleFunc("DELETE /v1/skills/{id}/listing", srv.handleUnlistSkill)
	mux.HandleFunc("GET /v1/workspaces/{slug}/marketplace/skills", srv.handleBrowseMarketplace)
	mux.HandleFunc("POST /v1/marketplace/skills/{id}/install-requests", srv.handleCreateInstallRequest)
	mux.HandleFunc("GET /v1/skills/{id}/install-requests", srv.handleListInstallRequestsForSkill)
	mux.HandleFunc("POST /v1/install-requests/{id}/approve", srv.handleApproveInstallRequest)
	mux.HandleFunc("POST /v1/install-requests/{id}/decline", srv.handleDeclineInstallRequest)
	mux.HandleFunc("POST /v1/workspaces/{slug}/invitations", srv.handleCreateInvitation)
	mux.HandleFunc("GET /v1/workspaces/{slug}/invitations", srv.handleListInvitations)
	mux.HandleFunc("POST /v1/workspaces/{slug}/invitations/{id}/revoke", srv.handleRevokeInvitation)
	mux.HandleFunc("POST /v1/invitations/describe", srv.handleDescribeInvitation)
	// Called only by the gateway (which owns the public accept endpoint and
	// mints the member session) — internal, not a public surface.
	mux.HandleFunc("POST /v1/internal/invitations/accept", srv.handleAcceptInvitation)
	mux.HandleFunc("GET /v1/workspaces", srv.handleListWorkspaces)
	mux.HandleFunc("POST /v1/workspaces", srv.handleCreateWorkspace)
	mux.HandleFunc("GET /v1/workspaces/{slug}", srv.handleGetWorkspace)
	mux.HandleFunc("PATCH /v1/workspaces/{slug}", srv.handleUpdateWorkspace)
	mux.HandleFunc("DELETE /v1/workspaces/{slug}", srv.handleDeleteWorkspace)
	mux.HandleFunc("POST /v1/workspaces/{slug}/transfer", srv.handleTransferWorkspace)
	mux.HandleFunc("GET /v1/workspaces/{slug}/members", srv.handleListWorkspaceMembers)
	mux.HandleFunc("POST /v1/workspaces/{slug}/members", srv.handleAddWorkspaceMember)
	mux.HandleFunc("DELETE /v1/workspaces/{slug}/members/{username}", srv.handleRemoveWorkspaceMember)
	mux.HandleFunc("GET /v1/workspaces/{slug}/agents", srv.handleListWorkspaceAgents)
	mux.HandleFunc("POST /v1/workspaces/{slug}/agents", srv.handleCreateAgentInWorkspace)
	mux.HandleFunc("PATCH /v1/agents/{id}", srv.handleUpdateAgent)
	mux.HandleFunc("DELETE /v1/agents/{id}", srv.handleDeleteAgent)
	mux.HandleFunc("PUT /v1/agents/{id}/runtime", srv.handleUpdateAgentRuntime)
	mux.HandleFunc("POST /v1/agents/{id}/withdraw", srv.handleWithdrawAgent)
	// ADR-0095 — partner-side soft-hide on a partner-owned agent (hide ≠ delete)
	// + the admin "seed templates to this partner" escape hatch.
	mux.HandleFunc("POST /v1/agents/{id}/hide", srv.handleHideAgent)
	mux.HandleFunc("POST /v1/agents/{id}/unhide", srv.handleUnhideAgent)
	mux.HandleFunc("POST /v1/partners/{username}/seed-templates", srv.handleSeedTemplates)
	mux.HandleFunc("GET /v1/agents/{id}/acls", srv.handleListAgentACLs)
	mux.HandleFunc("PUT /v1/agents/{id}/acls", srv.handlePutAgentACLs)
	mux.HandleFunc("POST /v1/agents/{id}/acls/preview", srv.handlePreviewACLs)
	mux.HandleFunc("GET /v1/agents/{id}/acls/effective", srv.handleEffectiveACLs)
	mux.HandleFunc("GET /v1/agents/{id}/acls/history", srv.handleACLHistory)
	mux.HandleFunc("POST /v1/agents/{id}/access/test", srv.handleAccessTest)
	mux.HandleFunc("POST /v1/workspaces/{slug}/agent-drafts", srv.handleCreateDraft)
	mux.HandleFunc("GET /v1/workspaces/{slug}/agent-drafts", srv.handleListDrafts)
	mux.HandleFunc("GET /v1/agent-drafts/{id}", srv.handleGetDraft)
	mux.HandleFunc("PATCH /v1/agent-drafts/{id}", srv.handlePatchDraft)
	mux.HandleFunc("DELETE /v1/agent-drafts/{id}", srv.handleDeleteDraft)
	mux.HandleFunc("POST /v1/agent-drafts/{id}/save", srv.handleSaveDraft)
	mux.HandleFunc("POST /v1/partners/{username}/delivery-routes", srv.handleCreateRoute)
	mux.HandleFunc("GET /v1/partners/{username}/delivery-routes", srv.handleListRoutes)
	mux.HandleFunc("GET /v1/partners/{username}/carriers", srv.handleListCarriers)
	mux.HandleFunc("PATCH /v1/delivery-routes/{id}", srv.handlePatchRoute)
	mux.HandleFunc("DELETE /v1/delivery-routes/{id}", srv.handleDeleteRoute)
	mux.HandleFunc("POST /v1/delivery-routes/{id}/test", srv.handleTestRoute)
	mux.HandleFunc("POST /v1/partners/{username}/identity-links", srv.handleCreateIdentity)
	mux.HandleFunc("GET /v1/partners/{username}/identity-links", srv.handleListIdentities)
	mux.HandleFunc("DELETE /v1/identity-links/{id}", srv.handleDeleteIdentity)
	mux.HandleFunc("GET /v1/projects", srv.handleListProjects)
	mux.HandleFunc("POST /v1/projects", srv.handleCreateProject)
	mux.HandleFunc("GET /v1/projects/{slug}", srv.handleGetProject)
	mux.HandleFunc("PATCH /v1/projects/{slug}", srv.handleUpdateProject)
	mux.HandleFunc("POST /v1/projects/{slug}/archive", srv.handleArchiveProject)
	mux.HandleFunc("POST /v1/projects/{slug}/members", srv.handleAddProjectMember)
	mux.HandleFunc("DELETE /v1/projects/{slug}/members/{username}", srv.handleRemoveProjectMember)
	mux.HandleFunc("POST /v1/projects/{slug}/agents", srv.handleAddProjectAgent)
	mux.HandleFunc("DELETE /v1/projects/{slug}/agents/{id}", srv.handleRemoveProjectAgent)
	// Project agent shares (ADR-0077 §3) — share an owned agent with a project
	// member; the share lapses when the project closes.
	mux.HandleFunc("GET /v1/projects/{slug}/shares", srv.handleListProjectShares)
	mux.HandleFunc("POST /v1/projects/{slug}/shares", srv.handleCreateProjectShare)
	mux.HandleFunc("DELETE /v1/projects/{slug}/shares", srv.handleDeleteProjectShare)
	// Consent + preferences are self-only — caller-scoped under /v1/me
	// (ADR-0157 wave 4); a username path segment could only ever name yourself.
	mux.HandleFunc("GET /v1/me/consent", srv.handleGetConsent)
	mux.HandleFunc("PUT /v1/me/consent", srv.handlePutConsent)
	mux.HandleFunc("GET /v1/me/preferences", srv.handleGetPreferences)
	mux.HandleFunc("PUT /v1/me/preferences", srv.handlePutPreferences)
	mux.HandleFunc("POST /v1/agents/{id}/publish", srv.handlePublishAgent)
	mux.HandleFunc("POST /v1/agents/{id}/unpublish", srv.handleUnpublishAgent)
	mux.HandleFunc("GET /v1/agents/{id}/bundle", srv.handleAgentBundle)
	mux.HandleFunc("GET /v1/marketplace.json", srv.handleMarketplaceJSON)
	mux.HandleFunc("GET /v1/partners/{username}/marketplace.json", srv.handlePartnerMarketplaceJSON)
	mux.HandleFunc("POST /v1/partners/{username}/deletion-requests", srv.handleCreateDeletionRequest)
	mux.HandleFunc("GET /v1/partners/{username}/deletion-requests", srv.handleListDeletionRequests)

	// Phase 4 Track D — Plugin + Skill CRUD (ADR-0062).
	mux.HandleFunc("POST /v1/workspaces/{slug}/plugins", srv.handleCreatePlugin)
	mux.HandleFunc("GET /v1/workspaces/{slug}/plugins", srv.handleListPlugins)
	mux.HandleFunc("POST /v1/workspaces/{slug}/skills", srv.handleCreateWorkspaceSkill)
	mux.HandleFunc("POST /v1/workspaces/{slug}/skills/import", srv.handleImportSkillFromGit)
	mux.HandleFunc("POST /v1/workspaces/{slug}/skills/{id}/reimport", srv.handleReimportSkill)
	mux.HandleFunc("POST /v1/workspaces/{slug}/skills/{id}/check-update", srv.handleCheckSkillUpdate)
	mux.HandleFunc("GET /v1/workspaces/{slug}/skills", srv.handleListWorkspaceSkills)
	mux.HandleFunc("GET /v1/plugins/{id}", srv.handleGetPlugin)
	mux.HandleFunc("PUT /v1/plugins/{id}", srv.handleUpdatePlugin)
	mux.HandleFunc("PATCH /v1/plugins/{id}/primary-agent", srv.handleSetPrimaryAgent)
	mux.HandleFunc("POST /v1/plugins/{id}/skills", srv.handleCreateSkill)
	mux.HandleFunc("GET /v1/plugins/{id}/skills", srv.handleListSkills)
	mux.HandleFunc("GET /v1/plugins/{id}/agent-skills", srv.handleListPluginAgentSkills)
	mux.HandleFunc("GET /v1/skills/{id}", srv.handleGetSkillWithBody)
	mux.HandleFunc("GET /v1/skills/{id}/agents", srv.handleGetSkillAgents)
	mux.HandleFunc("PUT /v1/skills/{id}", srv.handleUpdateSkill)
	mux.HandleFunc("DELETE /v1/skills/{id}", srv.handleDeleteSkill)
	mux.HandleFunc("GET /v1/skills/{id}/versions", srv.handleListSkillVersions)
	mux.HandleFunc("GET /v1/skills/{id}/live-history", srv.handleListSkillLiveHistory)
	mux.HandleFunc("POST /v1/skills/{id}/live", srv.handleMakeSkillLive)
	mux.HandleFunc("GET /v1/agents/{id}/skills", srv.handleListAgentSkills)
	mux.HandleFunc("POST /v1/agents/{id}/skills", srv.handleAttachSkill)
	mux.HandleFunc("PATCH /v1/agents/{id}/skills/{skill_id}", srv.handleToggleAgentSkill)
	mux.HandleFunc("DELETE /v1/agents/{id}/skills/{skill_id}", srv.handleDetachSkill)
	mux.HandleFunc("GET /v1/agents/{id}/bundle/members", srv.handleGetAgentBundle)
	mux.HandleFunc("POST /v1/agents/{id}/bundle/members", srv.handleAgentBundleAdd)
	mux.HandleFunc("DELETE /v1/agents/{id}/bundle/members/{other_id}", srv.handleAgentBundleRemove)
	mux.HandleFunc("POST /v1/agents/{id}/plugin/ensure", srv.handleEnsureAgentPlugin)

	// Phase 4 Track D — PATs for workspace git endpoint auth (ADR-0062).
	mux.HandleFunc("POST /v1/workspaces/{slug}/tokens", srv.handleCreateToken)
	mux.HandleFunc("GET /v1/workspaces/{slug}/tokens", srv.handleListTokens)
	mux.HandleFunc("DELETE /v1/workspaces/{slug}/tokens/{id}", srv.handleRevokeToken)

	// ADR-0198 — the gateway's check of an evals:run token.
	mux.HandleFunc("POST /v1/internal/evals-tokens/check", srv.handleInternalEvalsTokenCheck)

	// Phase 4 Track D — workspace git smart HTTP endpoint (ADR-0062).
	// Unauthenticated by JWT; auth via HTTP Basic + PAT.
	srv.registerGitRoutes(mux)

	// Store spine (ADR-0079) — workspace-owned, adapter-backed stores + bindings.
	mux.HandleFunc("GET /v1/workspaces/{slug}/stores", srv.handleListStores)
	mux.HandleFunc("POST /v1/workspaces/{slug}/stores", srv.handleCreateStore)
	mux.HandleFunc("PATCH /v1/stores/{id}", srv.handleRenameStore)
	mux.HandleFunc("DELETE /v1/stores/{id}", srv.handleDeleteStore)
	mux.HandleFunc("GET /v1/stores/{id}/items", srv.handleListItems)
	mux.HandleFunc("POST /v1/stores/{id}/items", srv.handleCreateItem)
	mux.HandleFunc("GET /v1/items/{id}", srv.handleGetItem)
	mux.HandleFunc("GET /v1/items/{id}/content", srv.handleGetItemContent)
	mux.HandleFunc("DELETE /v1/items/{id}", srv.handleDeleteItem)
	mux.HandleFunc("POST /v1/stores/{id}/bindings", srv.handleCreateBinding)
	mux.HandleFunc("GET /v1/stores/{id}/bindings", srv.handleListBindings)
	mux.HandleFunc("DELETE /v1/bindings/{id}", srv.handleDeleteBinding)
	// Context-scoped read (slice 2): a party's view of a context's store payload —
	// the Store section + the third stream chip read this.
	mux.HandleFunc("GET /v1/contexts/{kind}/{id}/stores", srv.handleContextStores)
	mux.HandleFunc("GET /v1/me/store-contexts", srv.handleMyStoreContexts)
	// ADR-0082: the stores bound to an agent (owner-only) — the runtime grain (material
	// live to the agent at runtime; consumption lands with scripts-execution work).
	mux.HandleFunc("GET /v1/agents/{id}/stores", srv.handleAgentStores)
	// ADR-0085: the stores packaged with a skill (owner-only) — the packaging grain;
	// their items ship in every YNH bundle that carries the skill.
	mux.HandleFunc("GET /v1/skills/{id}/stores", srv.handleSkillStores)

	// ADR-0084: the central party resolver's internal read — one front door for
	// "who are the parties?" so other services stop hand-rolling it. Call-token
	// auth (the handler verifies it); bypasses the partner-JWT middleware.
	mux.HandleFunc("GET /v1/internal/contexts/{kind}/{id}/parties", srv.handleInternalParties)
	// ADR-0099: standing + pairwise visibility for the gateway's initiation guard.
	// The gateway's read of an agent it is about to run (call-token only).
	mux.HandleFunc("GET /v1/internal/agents/{id}/access", srv.handleInternalAgentAccess)
	mux.HandleFunc("GET /v1/internal/members/{id}/standing", srv.handleInternalStanding)
	mux.HandleFunc("GET /v1/internal/members/{viewer}/visible/{target}", srv.handleInternalVisibleTo)

	httpSrv := &http.Server{
		Addr:         ":" + port,
		Handler:      withRequestLogging(logger, authn.Middleware(mux)),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("registry listening", "port", port)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("registry failed", "err", err)
			os.Exit(1)
		}
	}()

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	go runDeletionWorker(workerCtx, srv.deletions, logger)
	go runDriftSweepWorker(workerCtx, srv.plugins, srv.driftLister, srv.candidateStager, logger)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	logger.Info("registry shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}

type server struct {
	logger            *slog.Logger
	db                *pgxpool.Pool
	collectives       collectiveResolver
	rbac              rbacStore
	workspaces        workspaceStore
	templates         templateStore // ADR-0095: the seed-templates-to-partner copy seam
	acl               aclStore
	channels          channelStore
	drafts            draftStore
	publications      publicationStore
	billing           billingStore
	network           networkStore
	cards             cardStore
	profiles          profileStore
	conciergeSettings conciergeSettingsStore
	partnerDB         partnerDB
	messages          messageStore
	nominations       nominationStore
	agentNominations  agentNominationStore // ADR-0109: partner-agent → collective ownership transfer
	invitations       invitationStore
	projects          projectStore
	forums            forumAdminStore
	deletions         deletionStore
	consent           consentStore
	preferences       preferenceStore
	withdrawal        withdrawalStore
	tokens            tokenStore
	plugins           pluginStore
	skillVersions     skillVersionStore     // ADR-0186: live/draft state, version list, switch log, make live
	driftLister       refLister             // ADR-0181 §Slice 2: upstream ls-refs seam for drift checks; gogitRefLister in production
	candidateStager   candidateStager       // ADR-0181 §Slice 3: fetches+validates+stages a newly-drifted commit's content
	marketplace       skillMarketplaceStore // ADR-0133 §4: internal collective marketplace (S8, #349)
	stores            storeStore
	parties           partyResolver     // ADR-0084: the one answer to "who are the parties?"
	visibility        visibilityDB      // ADR-0099: relationship-scoped member standing/visibility
	callTokens        callTokenVerifier // ADR-0084: verifies internal-read call-tokens (the Authenticator); nil → internal reads fail closed
	keyStore          skills.KeyStore
	signingKey        ed25519.PrivateKey // nil if COLLECTIVE_SIGNING_PRIVATE_KEY unset
	signingPublicKey  ed25519.PublicKey  // nil if COLLECTIVE_SIGNING_PUBLIC_KEY unset
	publicBaseURL     string             // external URL clients use to reach this registry; used in marketplace.json + bundle source URLs
	githubAPIBase     string             // GitHub Contents API base for github-repo stores (overridable for tests); "" -> api.github.com
	// txBegin is the seam for emitMemberStatusChange; defaults to s.db.Begin in
	// production and is overridden in tests (ADR-0036).
	txBegin func(context.Context) (pgx.Tx, error)
	// partnerCollective is the /git/ routes' PAT-owner lookup, a seam like
	// txBegin so their tests can run the real handlers without a database.
	partnerCollective func(ctx context.Context, partnerID string) (id, slug string, err error)
}

// requireCollective resolves the caller's collective from the verified JWT the
// auth middleware stamped into context (claims.CollectiveID). The tenant is NEVER
// taken from a request-controlled ?collective_id param: that would let a caller
// act on another tenant the moment any no-JWT route reached this helper (the
// cross-tenant / host-leak family). An empty context slug means an unauthenticated
// or misconfigured route called this — fail closed, don't fall back to the query.
func (s *server) requireCollective(w http.ResponseWriter, r *http.Request) string {
	slug := collectiveSlugFromContext(r.Context())
	if slug == "" {
		respondJSON(w, http.StatusUnauthorized, map[string]string{
			"status": "denied", "reason": "no verified collective in request",
		})
		return ""
	}
	id, err := s.collectives.resolve(r.Context(), slug)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error",
			"reason": "collective_id: " + err.Error(),
		})
		return ""
	}
	return id
}

// collectiveForPublicRead resolves the collective for an ANONYMOUS public-data
// endpoint (marketplace.json, partner marketplace.json, agent bundle): the
// verified-JWT slug when the caller happens to be signed in, otherwise the
// ?collective_id= the anonymous consumer (YNH) names. These endpoints are in
// publicRoutes — they have no JWT to derive a tenant from and serve only
// published, public data, so the query param is the legitimate routing handle,
// not a tenant override (sibling of handlePublicCollective). Authed/mutating
// endpoints use requireCollective, which never reads the query.
func (s *server) collectiveForPublicRead(w http.ResponseWriter, r *http.Request) string {
	slug := collectiveSlugFromContext(r.Context())
	if slug == "" {
		slug = r.URL.Query().Get("collective_id")
	}
	id, err := s.collectives.resolve(r.Context(), slug)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error",
			"reason": "collective_id: " + err.Error(),
		})
		return ""
	}
	return id
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.db.Ping(r.Context()); err != nil {
		respondJSON(w, http.StatusServiceUnavailable, map[string]string{
			"service": "registry", "status": "db_unreachable",
		})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"service": "registry", "status": "ok"})
}

func respondJSON(w http.ResponseWriter, status int, body any) {
	httpx.RespondJSON(w, status, body)
}

func withRequestLogging(logger *slog.Logger, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		h.ServeHTTP(sw, r)
		logger.Info("request", "method", r.Method, "path", r.URL.Path, "status", sw.status, "dur_ms", time.Since(start).Milliseconds())
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func getenv(k, def string) string {
	return env.Get(k, def)
}

// parseIssuerURLs reads OIDC_ISSUER_URLS (comma-separated, ADR-0104) and
// falls back to the single OIDC_ISSUER_URL for backward compatibility.
func parseIssuerURLs() []string {
	if v := os.Getenv("OIDC_ISSUER_URLS"); v != "" {
		parts := strings.Split(v, ",")
		for i, p := range parts {
			parts[i] = strings.TrimSpace(p)
		}
		return parts
	}
	return []string{getenv("OIDC_ISSUER_URL", "http://localhost:8080/realms/c0")}
}
