# ADR-0030: Extract domain logic and a repository seam from HTTP handlers

**Status:** Accepted
**Implementation:** Implemented — notifier inbound (`inboundStore`) + logger drain (`outboxStore`) seamed; registry RBAC/identity (`rbacStore` + `collectiveResolver`) + workspaces (`workspaceStore`, incl. members + workspace-agents) + agent ACLs (`aclStore` + extracted pure `explainAccess`/`buildACLDiff`/`buildEffective`, incl. ADR-0019 audit-snapshot tx) + channels (`channelStore`) + agent drafts (`draftStore`, incl. ADR-0019 save tx) + agent publications (`publicationStore` + pure `buildBundle`/`buildMarketplaceEntries`) slices seamed — **registry fully seamed (~60%, all concerns)**; **gateway fully seamed (~58%, all concerns)** — `collectiveResolver` + `accessResolver` + `notificationStore` + `questionStore` + `outboxStore` + `reviewStore`: notifications, questions (get/answer/submit/inbox), `handleInteract` engagement-level routing, and the full reviews surface (open/turn/resolve/list/get + consultancy-intent) seamed and unit-tested against fakes; remainder is `main()` boot + pgx stores (E2E-covered); **web seamed (~63%)** — web is an HTTP proxy (0 DB), so the seam is the upstream client: its three peer-call styles unified onto an injectable `svcclient.Caller` (ADR-0029) and the builder/billing/agents/reviews/settings/welcome handlers table-tested against a fake; remainder is `main()` boot + the OIDC redirect flow. **All reducible services now seamed** (meter deferred — its projection is irreducible tx code, already ~30%)
**Date:** 2026-05-23
**Supersedes:** —
**Superseded by:** —

## Context

Across the Go services, business logic lives **inside** HTTP handlers — `(s *server)
handleX(w, r)` methods where `server.db` is a concrete `*pgxpool.Pool`. Registry alone has
~50–70 inline `db.Query/Exec/QueryRow` calls spread through its handler files
(`main.go`, `workspaces.go`, `agent_acls.go`, `channels.go`). Handlers interleave request
parsing, authorization, multi-statement SQL, and response shaping in functions over 100
lines (`gateway/handleInteract` ~144, `registry/handleCreateWorkspace` ~110,
`gateway/postReviewTurn` ~115).

The consequence is a coverage gradient that maps exactly onto **whether logic was extracted
into a pure function**:

- `registry/access.go` `decideAccess` — deliberately extracted "so it can be unit-tested
  without a database" — *is* tested.
- `meter` `buildGroupedQuery`, `gateway` `verifyJWT`/`invokeAgent`/`applySafeguards` —
  extracted, *tested* (gateway sits at ~13%).
- Everything still embedded in DB-bound handlers — **untested** (registry ~1%, web 0%).

Overall coverage is ~6%. The `domain/` and `policy/` directories exist but are README-only;
the domain layer named in ADR-0004 was never built. The architectural review names this
theme T2/T4, and identifies it as the single thing blocking the coverage push.

Note `web` is a *different* shape: it has **zero** DB calls (it's an HTTP proxy to
registry/gateway). Its blocker is direct `http.DefaultClient`/`http.Get` coupling, not SQL.

## Decision

Adopt a **thin layered pattern**, applied incrementally per service — the minimum seam to
make logic testable, not a wholesale rewrite:

1. **Handlers do only edge work** — parse, authorize, shape responses. No SQL, no multi-step
   business rules in the handler body.
2. **Business rules become pure functions** over plain structs, in a service-local domain
   package (and the repo-level `domain/` for genuinely *cross-service* rules: ACL resolution,
   engagement-level semantics, tenant scoping). `decideAccess` is the precedent.
3. **Data access goes behind a narrow `store` interface** per service (e.g. registry's
   handlers depend on a `Store` interface, satisfied by a `pgxStore` in prod and a fake in
   tests). For services that proxy rather than query (web), the equivalent seam is an
   injected `svcclient` interface (ADR-0029), not a DB store.
4. **Introduce a seam only where there is logic worth testing.** Mechanical single-statement
   CRUD may stay inline initially; we don't abstract for its own sake.

This is explicitly **not** full hexagonal/clean-architecture. The bar is: "can the decision
and shaping logic be exercised in a `go test` without Postgres or a network?"

## Consequences

- **Unlocks the coverage push** — the per-service plan in the review doc becomes possible.
  Targets and ordering live there (notifier → meter/logger → gateway → web → registry → cli).
- Some added boilerplate (interface + a prod impl + a fake). Accepted: it is the cost of
  testability and it is bounded.
- `domain/` and `policy/` stop being empty placeholders and start carrying the cross-service
  rules — finally realising ADR-0004's intent.
- E2E tests (which need a live stack) remain the contract-level safety net; this ADR is about
  adding the *unit* layer beneath them, not replacing them.
- Risk of over-abstraction; mitigated by rule 4 and by doing registry (the hardest) last,
  once the pattern is proven on smaller services.

## Alternatives considered

- **Integration tests against a throwaway test Postgres, instead of seams.** Rejected as the
  *primary* mechanism — slow, doesn't isolate logic, and we already have E2E for full-stack
  behaviour. Useful as a complement for the thin `store` impls, not a substitute for unit
  tests of the rules.
- **Full hexagonal / clean architecture (ports & adapters everywhere).** Too heavy for the
  service sizes here; would add ceremony disproportionate to the payoff.
- **Leave handlers as-is and accept ~6% coverage.** Rejected — directly contradicts the
  "consolidate foundations, don't build on shortcuts" principle and leaves the largest
  service (registry) effectively unverified at the unit level.

## References

- [ADR-0004 — Partner Workspace as core domain concept](./0004-partner-workspace-as-core-domain-concept.md)
- [ADR-0029 — Shared Go library module](./0029-shared-go-library-module.md)
- `services/registry/access.go` — `decideAccess`, the extraction precedent
