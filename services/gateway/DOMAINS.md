# services/gateway domains

The allow-list `make gateway-domain-check` diffs new top-level
`services/gateway/*.go` files against, per ADR-0178 Part 1 §4. One line per
existing domain: the filename-prefix(es) that identify it, and (once
extracted) the `internal/` package it lives in.

This is a living document, append-only, reviewed whenever the check flags a
miss — same pattern as `docs/architecture/adr/README.md`'s guardrails list.
Extending an *existing* domain (a new file under a listed prefix) is not a new
domain and needs no edit here. A genuinely new domain gets both a new row here
and an `internal/<name>/` package (ADR-0178 Part 1 §2) — never a new flat
top-level file group.

| Prefix(es) | Domain | internal/ package |
|---|---|---|
| `agent_invoke` | agent invocation | — |
| `approval` | approval workflow | — |
| `auth`, `jwks`, `keycloak`, `identity_provider` | authentication | `authctx` (partial — Tier 0) |
| `bindings_wrapper`, `bindings_fake` | bindings | `bindings` |
| `concierge_` | concierge settings/confirmation | — |
| `consultancy_wrapper`, `consultancy_fakes_test` | consultancy | `consultancy` |
| `containers_integrations_adapter` | containers | `containers` |
| `dataexport` | data export | `dataexport` |
| `demand` | demand | `demand` |
| `echo`, `echo_store` | echo | `echo` (partial) |
| `external_authors_wrapper` | external authors | `externalauthors` |
| `forums_wrapper`, `forums_fake` | forums | `forums` |
| `integrations_wrapper`, `partner_integration_fake` | integrations | `integrations` |
| `interact`, `internal_deliver`, `internal_dispatch` | interaction runtime | — |
| `invitations` | invitations | — |
| `llm`, `llm_config`, `llm_dispatch_store`, `llm_resolve`, `openai`, `provider` | LLM dispatch/provider | — (registry_client, a clean leaf, is Tier 0-eligible) |
| `main`, `registry_client` | composition root / Tier 0 leaves | — (Tier 0 — `respondJSON`/`callerCollectiveUUID`/`emitOutbox`/`emitLLMUsage` extraction in flight) |
| `memberoffboard` | member offboarding | `memberoffboard` |
| `notifications` | notifications | `notifications` |
| `onboarding` | onboarding | `onboarding` |
| `platform_model_admin_wrapper`, `platform_model_audit_test` | platform model admin | `platformmodeladmin` |
| `projectsuggest` | project suggestion | `projectsuggest` |
| `questions`, `questions_fake`, `handlers_questions` | questions | `questions` (partial — Tier 1; `handleInbox`/fakes stay flat by design, see #428) |
| `recognition_reviews_adapter` | recognition | `recognition` |
| `review_wrapper`, `review_fakes` | review | `review` |
| `runtime`, `runtime_dispatch` | agent runtime dispatch | — |
| `safeguards_wrapper`, `safeguards_registry_adapter` | safeguards | `safeguards` |
| `schedule_partner_integrations_adapter` | schedule | `schedule` |
| `seam` | skills marketplace seam | — |
| `skill_capture`, `skill_injection`, `skill_runtime_store`, `skill_trigger` | skill definitions | — |
| `skill_eval`, `skill_gold`, `skill_security`, `skill_silver` | skill-eval ladder (Bronze/Silver/Gold/Shield) | `evals` (Part 2 of this ADR — Slice A onward) |
| `slack_mirror` | Slack mirror | `slackmirror` (partial) |
| `spine_writers` | spine writers | `spinewriters` |
| `status` | status/health | — |
| `tickets_wrapper` | tickets | `tickets` |
| `transitions_test`, `transitions_wrapper` | transitions | `transitions` |
| `usage` | usage metering | `usage` |
| `visibility`, `visibility_client`, `visibility_guard` | visibility | `visibility` (partial) |
| `webhooks_wrapper` | webhooks | `webhooks` |
| `workspacekey` | workspace key | `workspacekey` |
| `apitypes`, `collective`, `dateparam`, `inbound`, `interactions`, `outbox`, `outboxemit`, `partyclient`, `pending`, `perms` | (already `internal/`-only — no top-level prefix to track) | see column 3 |

**Tier 2 (the 9-domain cycle tangle) is fully resolved** as of ADR-0179's
implementation stack (#812) — every domain that carried a "Tier 2 — tangled
with…" note in prior versions of this file now has its own `internal/`
package. See ADR-0179 for the extraction order and per-pair resolution that
got there.

See `docs/architecture/adr/0178-gateway-domain-moratorium-and-eval-engine-extraction.md`
for the policy this list enforces, and the coupling data behind the Tier 0/1/2
migration order set by ADR-0178.
