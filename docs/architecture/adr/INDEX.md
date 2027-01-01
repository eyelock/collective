# ADR Index

<!-- GENERATED FILE — do not edit by hand. Run `make adr-index` to regenerate.
     Source of truth is each ADR's own header; this is a derived view.
     This is the authoritative ADR ledger — README.md holds process/guardrails only. -->

Derived from the ADR headers in this directory (195 records). Regenerate with
`make adr-index`; CI fails (`make adr-index-check`) on a duplicate number or a stale index.

| # | Title | Status | Supersedes | Superseded by |
|---|---|---|---|---|
| [0001](./0001-record-architecture-decisions.md) | Record architecture decisions | Accepted — 2026-05-19 | — | — |
| [0002](./0002-polyglot-monorepo.md) | Polyglot monorepo with logical separation | Accepted — 2026-05-19 | — | — |
| [0003](./0003-external-tools-stay-external.md) | External tools stay external | Accepted — 2026-05-19 | — | — |
| [0004](./0004-partner-workspace-as-core-domain-concept.md) | Partner Workspace as core domain concept | Accepted — 2026-05-19 | — | — |
| [0005](./0005-workspace-data-in-collective-storage.md) | Workspace data lives in Collective storage | Accepted — 2026-05-19 | — | — |
| [0006](./0006-separate-services-from-day-one.md) | Separate services from day one | Accepted — 2026-05-19 | — | — |
| [0007](./0007-local-first-development.md) | Local-first development | Accepted — 2026-05-19 | — | — |
| [0008](./0008-cloud-target-deferred.md) | Cloud target deferred | Superseded by [ADR-0075](./0075-cloud-target-single-vm-compose-eu.md) — 2026-06-04 | — | — |
| [0009](./0009-http-json-inter-service-mcp-agent-facing.md) | HTTP/JSON inter-service, MCP for the agent-facing surface | Accepted — 2026-05-19. Superseded **in part** by [ADR-0063](./0063-unified-mcp-tool-catalogue.md) — the MCP agent-facing surface is now the unified tool catalogue; HTTP/JSON inter-service stands. | — | — |
| [0010](./0010-oidc-jwt-keycloak.md) | OIDC + JWT + Keycloak as identity provider | Accepted — 2026-05-19 | — | — |
| [0011](./0011-go-backend-typescript-concierge.md) | Go for backend, TypeScript for the concierge | Accepted — 2026-05-19 | — | — |
| [0012](./0012-postgres-outbox-event-substrate.md) | Postgres outbox as event substrate | Accepted — 2026-05-19 | — | — |
| [0013](./0013-native-first-clients-web-parity.md) | Native-first clients with web parity | Accepted — 2026-05-19 | — | — |
| [0014](./0014-multi-collective-tenant-isolation-in-code.md) | Multi-collective tenant isolation in code from Phase 2 | Accepted — 2026-05-22 | — | — |
| [0015](./0015-rbac-schema-permission-slugs-not-roles.md) | RBAC schema — code checks permission slugs, never role slugs | Accepted — 2026-05-22 | — | — |
| [0016](./0016-separate-partner-per-collective.md) | Separate Partner row per collective (same human, different UUIDs) | Accepted — 2026-05-22 | — | — |
| [0017](./0017-one-workspace-per-partner-per-collective.md) | One workspace per Partner per collective (Phase 2 constraint) | Accepted — 2026-05-22 | — | — |
| [0018](./0018-acls-vs-access-http-noun-split.md) | HTTP noun split — `acls` (config) vs `access` (decision) | Accepted — 2026-05-22 | — | — |
| [0019](./0019-acl-audit-snapshots-not-diffs.md) | ACL audit via before/after JSONB snapshots, not diffs | Accepted — 2026-05-22 | — | — |
| [0020](./0020-review-engagement-level.md) | `review` engagement level (multi-turn, threaded) | Accepted — 2026-05-22 | — | — |
| [0021](./0021-collective-id-never-in-urls.md) | `collective_id` never appears in URLs | Accepted — 2026-05-22 | — | — |
| [0022](./0022-subject-id-replaces-question-id-on-notifications.md) | `notifications.subject_id` replaces `question_id` | Accepted — 2026-05-22 | — | — |
| [0023](./0023-htmx-pico-server-rendered-web.md) | Web stack — htmx + Pico CSS + server-side Go templates | Accepted — 2026-05-22 | — | — |
| [0024](./0024-oidc-redirect-pkce-for-web.md) | OIDC authorization-code-with-PKCE for web auth | Accepted — 2026-05-22 | — | — |
| [0025](./0025-build-on-ynh-for-plugin-distribution.md) | Build on YNH for plugin distribution; don't reinvent | Accepted — 2026-05-22. Superseded **in part** by [ADR-0191](./0191-publishing-lists-an-agent-its-prompt-stays-with-its-editors.md) — the bundle gives the prompt only to members who can edit the agent and no longer carries the ACL contract; building on YNH stands. | — | — |
| [0026](./0026-call-token-not-jwt-forwarding-for-partner-hosted-runtimes.md) | Call-token, not JWT forwarding, for Partner-hosted runtimes | Accepted | — | — |
| [0027](./0027-claude-code-hooks-bridge-ynh-sensors.md) | Claude Code hooks bridge YNH sensors into the active runtime | Accepted | — | — |
| [0028](./0028-service-to-service-trust-for-inbound-channels.md) | Service-to-service trust for inbound channel routing | Accepted | — | — |
| [0029](./0029-shared-go-library-module.md) | Shared Go library module (`libs/`) | Accepted | — | — |
| [0030](./0030-domain-logic-and-repository-seam.md) | Extract domain logic and a repository seam from HTTP handlers | Accepted | — | — |
| [0031](./0031-service-trust-boundary-and-auth-model.md) | Service trust boundary and authentication model | Accepted | — | — |
| [0032](./0032-collective-signing-key-and-call-token-minting.md) | Collective signing key + call-token minting | Accepted | — | — |
| [0033](./0033-cost-distribution-model-and-billing-rbac.md) | Cost as a live interaction-count proxy + `collective.admin` billing RBAC | Accepted | — | — |
| [0034](./0034-demand-signals-for-concierge-gap-awareness.md) | Demand signals — capturing unmatched demand for gap awareness | Accepted | — | — |
| [0035](./0035-demand-signal-retention.md) | Demand-signal retention | Accepted | — | — |
| [0036](./0036-diff-coverage-gate-excludes-e2e-owned-seam-layer.md) | Diff-coverage gate excludes the E2E-owned seam/wiring layer | Accepted | — | — |
| [0037](./0037-services-check-rbac-via-registry-not-local-sql.md) | Services enforce RBAC by asking the registry, not by reading `role_assignments` locally | Accepted | — | — |
| [0038](./0038-partner-runtime-dispatch-and-inbound-call-token.md) | Partner-runtime dispatch + inbound dispatch over the call-token | Accepted | — | ADR-0071 **in part** — the `INTERNAL_SERVICE_TOKEN` shared-secret fallback; the dispatch design stands. |
| [0039](./0039-policy-stays-hand-rolled-in-code-for-now.md) | Policy stays hand-rolled in-code; `policy/` deferred | Accepted | — | — |
| [0040](./0040-usage-aggregate-engagement-level-and-per-agent-analytics.md) | Engagement-level on the usage aggregate + per-agent analytics | Accepted | — | — |
| [0041](./0041-recognition-badge-framework.md) | Recognition badge framework | Accepted | — | — |
| [0042](./0042-collective-admin-console-scope-and-web-gating.md) | Collective admin console — scope + how web gates `collective.admin` | Accepted | — | — |
| [0043](./0043-role-assignment-is-permission-gated.md) | Role assignment is permission-gated (close the self-grant hole) | Accepted | — | — |
| [0044](./0044-consultancy-engagement-level.md) | `consultancy` engagement level — proposed terms, accept/decline, multi-turn engagement | Accepted | — | — |
| [0045](./0045-collaboration-projects-domain.md) | Collaboration projects — a collective-scoped, N-party domain | Accepted | — | ADR-0072 **in part** — the `project_tasks`/`project_deliverables` sub-domain; the projects container and N-party domain stand. |
| [0046](./0046-admin-console-channels-and-audit-surfaces.md) | Admin console — channels oversight + an audit surface scoped to ACL changes | Accepted | — | — |
| [0047](./0047-membership-tiers-and-the-partner-member-relationship.md) | Membership tiers & the Partner↔member relationship | Accepted | — | ADR-0077 **in part** — the project-engagement mechanics (§4, §5, and the graduate/conclude rows of §6) retire; the single-actor model, the `network_membership` edge, and the nomination path stand. |
| [0048](./0048-invitations-and-collective-issued-member-identities.md) | Invitations & collective-issued member identities | Accepted | — | — |
| [0049](./0049-associate-cost-attribution-to-the-introducing-partner.md) | Associate capability cost attributes to the introducing Partner | Accepted | — | — |
| [0050](./0050-discussion-forums-domain-and-slack-sync-hybrid.md) | Discussion forums — domain model, scope abstraction, and the Slack-sync hybrid | Accepted | — | — |
| [0051](./0051-agents-as-first-class-forum-participants.md) | Agents as first-class forum participants | Accepted | — | — |
| [0052](./0052-consultancy-sla-enforcement.md) | Consultancy SLA enforcement — per-turn response clock + breach events | Accepted | — | — |
| [0053](./0053-database-migrations-with-goose.md) | Database migrations with goose | Accepted | — | — |
| [0054](./0054-interaction-approval-gate.md) | Interaction approval gate — owner pre-invocation approve/stop (FR31) | Accepted. Superseded **in part** by [ADR-0197](./0197-an-approval-is-claimed-before-its-run.md) — an approval is claimed before its run (section 5 and Atomicity); the rest stands. | — | ADR-0197 **in part** — section 5 and the Atomicity point: an approval is marked `approved` before the run, and its event is written after it. |
| [0055](./0055-agent-withdrawal-and-data-rights.md) | Agent withdrawal and interaction data rights (FR74) | Accepted | — | — |
| [0056](./0056-consent-management.md) | Data-processing consent management (FR75) | Accepted | — | — |
| [0057](./0057-interaction-history-deletion-requests.md) | Interaction History Deletion Requests (FR76) | Accepted | — | — |
| [0058](./0058-persistent-concierge-web-integration.md) | Persistent Concierge web integration | Accepted | — | — |
| [0059](./0059-thread-participation-feed-and-mute.md) | Forum thread participation feed + per-Partner mute | Accepted | — | — |
| [0060](./0060-assignment-is-the-ui-name-for-a-project-engagement.md) | "Assignment" is the UI name for a project engagement | Superseded by ADR-0077 | — | ADR-0077 — the project-engagement container dissolves into 2-party projects, so there is nothing left to rename. |
| [0061](./0061-concierge-orchestration-layer.md) | Concierge Orchestration Layer | Accepted | none | — |
| [0062](./0062-collective-plugin-model-skills-and-ynh-integration.md) | Collective Plugin Model — Skills, YNH Integration, and Workspace Git Endpoint | Accepted | — | — |
| [0063](./0063-unified-mcp-tool-catalogue.md) | Unified MCP Tool Catalogue | Accepted | ADR-0009 (HTTP/JSON inter-service + MCP agent-facing surface), ADR-0154 (collective-mcp adapter, formerly ADR-0062) | — |
| [0064](./0064-mcp-tasks-for-async-agent-interactions.md) | MCP Tasks for Async Agent Interactions | Accepted. Superseded **in part** by [ADR-0195](./0195-a-cancelled-interaction-is-recorded.md) — a cancelled request is now recorded (Cancellation section); the rest stands. | — | ADR-0195 **in part** — the Cancellation section: a cancelled request is recorded. |
| [0065](./0065-mcp-resources-and-subscriptions.md) | MCP Resources, resourceTemplates, and Live Subscriptions | Accepted | — | — |
| [0066](./0066-integration-adapters-spine-and-adapter-pattern.md) | Integration adapters — spine-and-adapter pattern for Discussion and Task domains | Accepted | — | — |
| [0067](./0067-composite-foreign-keys-for-tenant-integrity.md) | Composite foreign keys for tenant integrity | Proposed | — | — |
| [0068](./0068-profile-visibility-and-public-showcase.md) | Profile visibility + public collective showcase (FR69, FR71) | Accepted | — | — |
| [0069](./0069-invite-self-named-activation.md) | FR72 reshape — lighter invites + invitee self-named activation | Accepted — **superseded in part by ADR-0120** (the card-less tier='contractor' invite shape is retired; the self-named activation contract below is retained, now covering the Partner lane too). | — | ADR-0120 (in part — the contractor invite shape) |
| [0070](./0070-partner-level-integration-creds-and-binding-ownership.md) | Partner-level integration credentials + context-scoped binding ownership | Accepted | — | — |
| [0071](./0071-call-token-sole-auth-for-inbound-dispatch.md) | Call-token as sole authentication for inbound dispatch | Accepted | ADR-0038's shared-secret fallback (`INTERNAL_SERVICE_TOKEN`) | — |
| [0072](./0072-unify-tasks-and-tickets.md) | Unify Tasks and Tickets — one draft→promote item; Project as an optional grouping | Accepted | — | — |
| [0073](./0073-one-collaboration-primitive.md) | One collaboration primitive — engagements, projects, and tickets are presets | Accepted | — | — |
| [0074](./0074-collaboration-handling-dial-and-transition-log.md) | The handling dial + transition log — agent asks are collaborations | Accepted | — | — |
| [0075](./0075-cloud-target-single-vm-compose-eu.md) | Cloud target — single VM + docker-compose on an EU-domiciled provider (Hetzner) | Accepted (superseded in part by 0103 — the single-VM-*per-collective* framing; the one-box compose-behind-Caddy shape and the Hetzner-for-EU preference stand) | ADR-0008 (cloud target deferred) | ADR-0103 **in part** (deployment unit becomes an *installation* hosting N collectives, not a VM per collective) |
| [0076](./0076-iac-cd-pipeline-and-portability.md) | IaC + CD pipeline — provider-is-a-detail, tag-driven deploy, portability by drill | Accepted | — | — |
| [0077](./0077-contractors-are-contacts-associates-are-durable-assignments-dissolve.md) | Contractors are contacts, Associates are durable — assignments dissolve into 2-party projects | Accepted — **amended by ADR-0120** (adds the collective-direct **Partner** on-ramp alongside the personal Associate-from-card path; the Partner lane creates no introducer edge). | ADR-0060 (nothing left to rename); ADR-0047 **in part** — the project-engagement mechanics (§4, §5, and the graduate/conclude rows of §6). The single-actor model, the `network_membership` edge, and the nomination path stand. | — |
| [0078](./0078-ask-conversations-read-side-grouping-lens.md) | Ask conversations — a read-side grouping lens over stamped turns | Accepted | — | — |
| [0079](./0079-store-spine-workspace-owned-adapter-backed.md) | The Store spine — workspace-owned, adapter-backed stores with context bindings | Accepted | — | — |
| [0080](./0080-partner-preferences-store.md) | Partner-level preferences store (Phase 5 C3) | Accepted | — | — |
| [0081](./0081-skill-spec-conformance.md) | Skill spec conformance (agentskills.io) at the platform boundary | Accepted | — | — |
| [0082](./0082-store-agent-binding-grounding-crates.md) | Store→agent binding — grounding crates carried in the YNH bundle | Accepted | — | ADR-0085 — the bundle-placement portion only (the `agents/<slug>/references/` materialisation in §4). Agents are single-file orchestrators that INCLUDE skills; only skills carry `references/`, so packaging moves to the skill grain and the flat `skills/<name>/references/` layout. The store→agent BINDING itself survives, narrowed to the RUNTIME grain (material available to the agent live at runtime); the double-ownership guard and owner-private read (§2/§3) stand. |
| [0083](./0083-two-providers-jurisdiction-chooses.md) | Two providers, jurisdiction chooses — AWS joins Hetzner under one module contract | Accepted | — (amends ADR-0075's single-provider posture; Hetzner remains the EU-sovereign default) | — |
| [0084](./0084-party-resolver-bindable-review-consultancy-contexts.md) | The central party resolver — one answer to "who are the parties?", and reviews/consultancies as bindable Store contexts | Accepted | — | — |
| [0085](./0085-store-skill-binding.md) | Store→skill binding — packaging crates carried in the YNH bundle (flat references/) | Accepted | ADR-0082 **in part** — the bundle-placement portion only (the `agents/<slug>/references/<store-name>/...` materialisation in its §4). The store→agent binding itself, its double-ownership guard, and its owner-private read all stand (narrowed in meaning, below). | — |
| [0086](./0086-unified-integration-instances.md) | 0086 — Unified integration instances: one table, two owner scopes | — | — | — |
| [0087](./0087-tickets-domain-authorization.md) | Tickets-domain authorization — the anchor decides the gate | Accepted | — | — |
| [0088](./0088-collective-admin-permission.md) | `collective:admin` — the admin surface gets its own permission | Accepted | — | — |
| [0089](./0089-gateway-party-guards-on-central-resolver.md) | Gateway party-guards ride the central resolver | Accepted | — | — |
| [0090](./0090-archived-forum-retention-sweep.md) | Archived-forum retention sweep — soft delete, then a real one | Accepted | — | — |
| [0091](./0091-collective-instances-bind-admin-only.md) | 0091 — Collective-owned instances bind admin-only | — | — | — |
| [0092](./0092-integrations-tab-one-shared-surface.md) | 0092 — The Integrations tab is ONE shared surface | — | — | — |
| [0093](./0093-personal-inbound-scope-blind-verification.md) | 0093 — Personal inbound: every instance can verify | — | — | — |
| [0094](./0094-collective-owned-agents.md) | 0094 — Agent ownership scopes: collective-owned agents | — | — | — |
| [0095](./0095-seeded-template-agents-copy-on-create.md) | 0095 — Seeded template agents (copy-on-create) | — | — | — |
| [0096](./0096-context-directory.md) | 0096 — Context directory | — | — | — |
| [0097](./0097-unified-integrations-api-edit-in-place.md) | 0097 — Unified integrations API + edit-in-place | — | — | — |
| [0098](./0098-opened-context-ownership-and-agent-contexts.md) | 0098 — Opened-context ownership and agent context pages | — | — | — |
| [0099](./0099-relationship-scoped-associate-visibility.md) | 0099 — Relationship-scoped associate visibility | — | — | — |
| [0100](./0100-c0-at-day-60-narrative-demo-seed.md) | 0100 — "c0 at day 60": a narrative demo seed that drives the real APIs | — | — | — |
| [0101](./0101-secret-source-is-a-detail-ssm-on-aws.md) | Secret-source is a detail — SSM Parameter Store is the AWS implementation; env-file stays the universal interface | Accepted | — | — |
| [0102](./0102-email-instance-typed-integration.md) | 0102 — Email becomes an instance-typed integration | — | — | — |
| [0103](./0103-installation-model.md) | Collective Installation Model | Accepted | ADR-0075 (single-VM framing; the Hetzner-for-EU preference is retained) | — |
| [0104](./0104-multi-realm-oidc.md) | Multi-Realm OIDC — One Shared Stack Verifies Many Realms | Accepted | — | — |
| [0105](./0105-session-token-refresh.md) | OIDC session token refresh and lifetime cap | Accepted | — | — |
| [0106](./0106-platform-agents-born-per-collective-addressed-by-name.md) | Platform agents are born per-collective and addressed by name | Accepted | — | — |
| [0107](./0107-provisioning-self-heal-and-verify.md) | Provisioning self-heal + an end-to-end verify gate | Accepted | — | — |
| [0108](./0108-verified-backups-no-archiving-without-a-proven-repo.md) | Verified backups: a box never archives WAL without a proven repo | Accepted | — | — |
| [0109](./0109-agent-ownership-transfer-by-nomination.md) | 0109 — Agent ownership transfer: a partner agent becomes collective-owned by nomination | — | — | — |
| [0110](./0110-terraform-owns-secret-infra-values-out-of-band.md) | Terraform owns secret *infrastructure*, not secret *values* — values are written out-of-band to SSM | Accepted | — | — |
| [0111](./0111-multi-box-terraform-backend-per-jurisdiction.md) | Many boxes from one backend — per-jurisdiction tfstate bucket, key-per-box | Accepted | — | — |
| [0112](./0112-declarative-tenant-provisioning-and-persistent-data.md) | Declarative tenant provisioning, demo seed, and persistent data: a fresh box converges to *usable* | Accepted | — | — |
| [0113](./0113-in-mesh-mcp-adapter-uses-internal-urls.md) | In-mesh MCP adapters address peers by internal URL | Accepted | — | — |
| [0114](./0114-inbound-channel-message-opens-a-discussion.md) | An inbound channel message opens a new discussion | Accepted | — | — |
| [0115](./0115-per-collective-host-derivation-is-mandatory.md) | Per-collective host derivation is mandatory on user-facing surfaces | Accepted | — | — |
| [0117](./0117-true-cost-metering-llm-usage-ledger.md) | True cost metering: a per-call LLM usage ledger | Accepted | — (deliberately does **not** supersede ADR-0033; see §6) | — |
| [0118](./0118-true-cost-distribution-supersedes-interaction-proxy.md) | True-cost distribution supersedes the interaction-count proxy | Accepted | **ADR-0033 §1** (cost as a live interaction-count proxy). ADR-0033 **§2** (billing RBAC — `collective.admin`, `billing:read`/`billing:configure`, founding-admin seed) **stands unchanged** and still gates this. | — |
| [0119](./0119-provider-adapter-multi-vendor-byok.md) | LLM provider adapter, multi-vendor selection, and partner BYOK | Accepted | — (the gateway's Anthropic-only `llm.go` becomes the first adapter, not a replaced decision) | — |
| [0120](./0120-membership-on-ramp-collective-direct-partner-invite.md) | The membership on-ramp — a collective-direct Partner invite, reconciling ADR-0069 and ADR-0077 | Accepted — **amended by ADR-0121** (the activation mechanism changes: invited members get a real Keycloak login instead of a member-session token; the on-ramp lanes and the no-introducer-edge rule below stand). | ADR-0069 **in part** — the card-less `tier='contractor'` invite *shape* is retired (a Contractor is a card, never invited). ADR-0069's keeper — **invitee self-named activation** — is retained and now applies to the Partner lane too. | — |
| [0121](./0121-invited-members-get-a-real-keycloak-login.md) | Invited members get a real Keycloak login at activation (both tiers) | Accepted | ADR-0045 **in part** — the member-session token (gateway-signed, no refresh) is retired as the *human onboarding* credential; the token type and middleware verification remain for any non-human use. | — |
| [0122](./0122-notification-routing-one-model.md) | Notification delivery is one model: a route is `(adapter, integration, address)` to a polymorphic recipient | — | — | — |
| [0123](./0123-keycloak-durable-postgres-datastore.md) | Keycloak runs on a durable, backed-up Postgres datastore | Accepted | — | — |
| [0124](./0124-adopt-basecoat-ui-component-look.md) | Adopt Basecoat UI for a modern, build-free component look (replacing Pico) | Accepted | ADR-0058 **in part** — the visual design system (Pico CSS v2 base + the hand-rolled `col-*` look) is replaced by Basecoat's shadcn/ui aesthetic. The `col-*` *class vocabulary* and markup are retained; only their styling changes. | — |
| [0125](./0125-operator-capabilities-bootstrap-release-support.md) | Operator capabilities — separating bootstrap, release, and support | Proposed | — | — |
| [0126](./0126-operator-capability-mechanism-aws-assume-role-mfa.md) | Operator capability mechanism on AWS — assume-role + MFA, GitHub OIDC for release | Proposed | — | — |
| [0127](./0127-agents-addressed-by-owner-qualified-name.md) | Agents are addressed by owner-qualified name; names resolve to ids server-side | Accepted | — | — |
| [0128](./0128-private-agent-promotion-does-not-confer-visibility.md) | Promoting a private agent must not, by itself, make it visible | — | — | — |
| [0129](./0129-outbox-dead-letter-and-projection-integrity.md) | Outbox dead-letter + projection-integrity sweep | Accepted | — | — |
| [0130](./0130-durable-data-volumes-are-external.md) | Durable data volumes are `external`; compose never recreates durable data | Accepted | — | — |
| [0131](./0131-bundle-skills-agent-derived-plus-plugin-extras.md) | Bundle skills are agent-derived (read-only) plus plugin extras; both ship | Accepted | — | — |
| [0132](./0132-shared-foundations-plugin.md) | A shared `collective-foundations` plugin: the platform's model, codified once as a skill | Accepted | — | — |
| [0133](./0133-skills-ide-medallion-grades-and-marketplace.md) | The Skills IDE: Medallion grades on a cadence, a security shield, and an internal skills marketplace | Accepted | — | — |
| [0134](./0134-collectives-own-workspaces.md) | Collectives own workspaces; collective fixtures live in a collective workspace | Accepted | ADR-0094 in part — replaces its "a collective-owned agent has `workspace_id = NULL`" mechanism. The `owner_scope` concept and caller-pays metering from 0094 stand. | — |
| [0135](./0135-external-identity-resolution.md) | External identities resolve at read time, per-integration where the adapter is workspace-local | Accepted | — | — |
| [0136](./0136-seed-collective-from-repo-over-api.md) | Seed a collective from the repo over the HTTP API | Proposed | — | — |
| [0137](./0137-notifier-checkpoint-single-snapshot-watermark.md) | Notifier checkpoint advances on the batch it read, not a global MAX | Accepted | — | — |
| [0138](./0138-runtime-skill-injection-sovereign-and-native.md) | Runtime skill injection: Sovereign (on-platform) and Native (vendor) modes, per skill, with an RBAC collective cap | Accepted | — | — |
| [0139](./0139-list-pagination-link-header-standard.md) | List pagination is a single Link-header standard | Accepted | — | — |
| [0140](./0140-silver-grade-on-demand-eval-loop.md) | Silver Grade: on-demand eval loop with LLM-judge scorecard | Accepted | — | — |
| [0141](./0141-forum-live-updates-outbox-signalled-sse.md) | Forum live updates over an outbox-signalled SSE spine | Accepted | — | — |
| [0142](./0142-trigger-evals-and-description-optimization.md) | Trigger-evals + description optimization (Silver, the "reliably triggers" half) | Accepted | — | — |
| [0143](./0143-release-announcement-pipeline.md) | Release Announcement Pipeline | Accepted | — | — |
| [0144](./0144-member-offboarding-deactivate-and-purge.md) | Member offboarding — deactivate (soft) and purge (hard) paths | Accepted | — | — |
| [0145](./0145-security-shield-scanner-adapters.md) | Security shield: scanner-adapter pattern over River fan-out | Accepted | — | — |
| [0146](./0146-gold-continuous-regression-drift-alerting.md) | Gold Grade: continuous regression + drift alerting | Accepted | — | — |
| [0147](./0147-internal-marketplace-copy-on-approve.md) | Internal marketplace: copy-on-approve install | Accepted | — | — |
| [0148](./0148-grade-shield-lifecycle-invalidation.md) | Grade/shield lifecycle: staleness invalidation + CI conformance | Accepted | — | — |
| [0149](./0149-retire-llm-model.md) | Retire an LLM catalogue model, with an independent replacement pointer | Accepted | — | — |
| [0150](./0150-platform-model-admin.md) | Platform model admin: a cross-collective role for LLM catalogue mutation | Accepted | ADR-0149 §Decision 4 ("gated by the existing `integration:manage` permission, no new role") — that was an explicit, accepted-as-temporary scope decision; this ADR is the "revisit if a platform-operator role is ever introduced" it anticipated. | — |
| [0151](./0151-platform-default-model.md) | Platform-wide default model, sourced from the catalogue | Accepted | — | — |
| [0152](./0152-external-skill-import-git-source.md) | External skill import: git-source tracking, static-conformance-gated (S8b slice 1) | Accepted | — | — |
| [0153](./0153-billing-read-broadened-to-collective-member.md) | `billing:read` broadened to `collective.member` (non-admin Partners can read, not configure, billing) | Accepted | ADR-0033 §2's admin-only grant of `billing:read` (its `billing:configure` half is untouched, and ADR-0118's "§2 stands unchanged" note is now superseded on the read half only) | — |
| [0154](./0154-collective-mcp-adapter.md) | Collective MCP Adapter | Superseded | — | ADR-0063 |
| [0155](./0155-service-addressing-convention.md) | Service-addressing convention (PORT / URL / PUBLIC_URL) | Accepted | — | — |
| [0156](./0156-bronze-smoke-run-eval-engine.md) | Bronze smoke run: the in-platform eval engine MVP (🥉 grade) | Accepted | — | — |
| [0157](./0157-http-api-path-conventions.md) | HTTP API path conventions | Accepted | an earlier unmerged draft of the same standard. This ADR keeps its rule text but narrows scope to "state the standard + lint what's lintable"; the renames are a separately-scoped, separately-landed wave. | — |
| [0158](./0158-capture-from-use-transcript-to-skill.md) | Capture-from-use: turning a concierge transcript into a skill (S5) | Proposed | — | — |
| [0159](./0159-eval-proven-smart-model-routing.md) | Eval-proven smart model routing (Concierge-suggested, per-skill fidelity) | Accepted | — | — |
| [0160](./0160-intern-loop-reactive-agents-proactive-concierge.md) | The intern loop: reactive drafting agents + a proactive Concierge | Proposed | — | — |
| [0161](./0161-marketplace-capability-card-fail-closed.md) | Marketplace permission card: real capability derivation, fail-closed on scan gaps, and confirming the imported-grade snapshot | Accepted | — | — |
| [0162](./0162-schedule-spine-availability-booking.md) | Schedule spine: availability + booking (FR8) | Accepted | — | — |
| [0163](./0163-three-layer-box-release-channels-external-idp.md) | Three-layer box: shared infra, release channels, and Keycloak as an external IdP | Proposed | — | — |
| [0164](./0164-platform-model-audit-trail.md) | Audit trail for platform-scoped LLM catalogue & model-admin mutations | Accepted | — | — |
| [0165](./0165-make-it-pay-settlement-spine.md) | Make it pay: the settlement spine (invoices, rate cards, BYO-processor collection) | Proposed | — | — |
| [0166](./0166-public-signup-self-serve-onboarding.md) | Public signup — self-serve onboarding, gated by human approval on both lanes | Proposed — sketch for discussion, not yet accepted | — | — |
| [0167](./0167-concierge-knows-the-user.md) | Concierge knows the user: bio-seeded identity + progressive live context | Proposed | — | — |
| [0168](./0168-concierge-discovery-consent-gate.md) | Ask before you cross: a consent gate on Concierge-discovered agents | Proposed | — | — |
| [0169](./0169-channel-aware-release-announcements.md) | Channel-aware release announcements | Proposed | — | — |
| [0170](./0170-concierge-action-tools-profile-editor-pilot.md) | Concierge can act: an execution-tag split for `.agents/plugins`, and a profile-editor pilot for mutating tools | Accepted | — | — |
| [0171](./0171-concierge-diff-card-generalized-confirm-ui.md) | A generic diff-card UI for confirm-gated Concierge tools | Accepted | — | — |
| [0172](./0172-split-box-state-from-foundation-state.md) | Gate the box behind `terraform.workspace != "default"` | Proposed | — | — |
| [0173](./0173-discussion-backward-pagination-vs-live-poll.md) | Discussion backward pagination coexists with the live-poll cursor via a separate axis | Accepted | — | — |
| [0174](./0174-service-health-status-surface.md) | Service-health status surface: anonymous OK/Bad, admin detail, one endpoint | Accepted | — | — |
| [0175](./0175-collective-settings-store.md) | Collective-level settings store, and a migration plan for the settings sprawl | Proposed | — | — |
| [0176](./0176-two-tier-ci-fast-lane-for-stacked-prs.md) | Two-tier CI: fast lane for stacked PRs, full suite at the consolidation point | Accepted | — | — |
| [0177](./0177-agent-behavioural-evals.md) | Agent behavioural evals: real-dispatch suites for shipped agents | Accepted | — | — |
| [0178](./0178-gateway-domain-moratorium-and-eval-engine-extraction.md) | Gateway domain moratorium, and a shared in-process eval-engine package | Accepted — Part 1 (items 4/5) and all of Part 2 (Slices A/B/C) landed and e2e-verified; Tiers 1/2 remain deliberately deferred scope, tracked on #428, not a blocker to accepting the design delivered here. | — | — |
| [0179](./0179-gateway-tier2-domain-extraction.md) | Gateway Tier 2 domain extraction: breaking the 9-cycle tangle | Proposed | — | — |
| [0180](./0180-credentials-as-spine-capability.md) | 0180 — Credentials as a spine capability: `kind` + `enabled_spines` | — | — | — |
| [0181](./0181-external-skill-import-update-lifecycle.md) | External skill import: update detection, shadow re-scan, foreign eval-suite interop (S8b slices 2-4) | Proposed | — | — |
| [0182](./0182-discover-hybrid-matching-strategy.md) | Discover matching — weighted lexical ranking + embedding search, hybrid, with an unmet-demand floor | Proposed — **deferred** (see §Deferral: the design is settled, the build is explicitly not scheduled; triggers below) | — | — |
| [0183](./0183-litellm-dispatch-transport.md) | LiteLLM as an optional dispatch transport behind the `LLMProvider` seam | Proposed | — | — |
| [0184](./0184-llm-budget-caps-preflight-enforcement.md) | LLM budget caps — pre-flight enforcement on top of the true-cost ledger | Proposed | — | — |
| [0185](./0185-price-book-sync-from-open-price-map.md) | Price-book sync from the open LiteLLM price map — proposed, confirmed, never auto-applied | Proposed | — | — |
| [0186](./0186-immutable-skill-versions.md) | Immutable skill versions — a live pointer, a draft beside it, and a plaintext content identity | Proposed | — | — |
| [0187](./0187-skill-autonomy-ladder.md) | The skill autonomy ladder — per-deployment tiers earned on evidence from real work | Proposed | — | — |
| [0188](./0188-releases-deploy-what-they-can-verify.md) | Releases build and deploy only what they can verify | Proposed | — | — |
| [0189](./0189-one-collective-plugin-flat-folders.md) | One user plugin, flat skill and agent folders | Accepted | ADR-0132 (the plugin layout), ADR-0136 (the starter content path), ADR-0177 (the plugin-seeded fixture home) | — |
| [0190](./0190-a-mail-reply-finds-its-thread-by-its-address.md) | A mail reply finds its thread by the address it is sent to | Accepted | — | — |
| [0191](./0191-publishing-lists-an-agent-its-prompt-stays-with-its-editors.md) | Publishing lists an agent; its prompt stays with its editors | Accepted | ADR-0025 **in part** — the prompt in every exported bundle, and the ACL bridge (Decision, point 2). Building on ynh, the export and the marketplace endpoint stand. | — |
| [0194](./0194-run-control-per-run-limits.md) | Run control — per-run limits and loop detection for agent answers | Accepted | — | — |
| [0195](./0195-a-cancelled-interaction-is-recorded.md) | A cancelled interaction is recorded with the usage it had | Accepted | ADR-0064 **in part** — what the gateway records when a request is cancelled (the Cancellation section). The task tools, the task states and `tasks/cancel` aborting the upstream call stand. | — |
| [0196](./0196-an-approval-or-mention-cut-short-is-recorded.md) | An approved run or a forum reply cut short is recorded | Accepted | — | — |
| [0197](./0197-an-approval-is-claimed-before-its-run.md) | An approval is claimed before its run starts | Accepted | ADR-0054 **in part** — the order of an approval (section 5) and its Atomicity point: the status changes before the run, and the event is written after it. The gate, its table, its endpoints and ownership stand. | — |
| [0198](./0198-an-access-token-that-only-runs-evals.md) | An access token that only runs evals | Accepted | — | — |
