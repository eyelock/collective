# ADR-0007: Local-first development

## Status

Accepted — 2026-05-19

## Context

Many platforms start cloud-first — deploy early, develop against staging. This trades faster validation for slower local iteration and more brittle dev workflows.

Collective's Phase 1 was explicitly framed as a "walking skeleton" with no production deployment yet. The target development machine is a macOS laptop with Docker. The goal is a tight inner loop where a contributor can edit code and see consequences in seconds.

## Decision

**Local-first dev.** Every service runs natively on the contributor's machine. The only Dockerised dependencies are infrastructure (Postgres, Keycloak) — never first-party application code.

- `make dev` boots Postgres + Keycloak in Docker, then launches every first-party service via `mprocs` reading `mprocs.yaml`.
- Go services use `air` for hot-reload; the concierge uses `tsx watch`.
- Sub-second feedback on most edits.
- No staging environment is required to validate Phase 1.
- Cloud deployment is deferred (see ADR-0008).

## Consequences

**Positive:**
- Onboarding: `make install && make dev` is ~5 minutes from clone to running stack.
- Debugging: every service's logs land in a dedicated mprocs pane.
- No "works on staging, doesn't work locally" class of bug because the dev environment is the source of truth.
- E2E tests (`make test-e2e`) run against the exact services contributors edit.

**Negative:**
- Multi-machine dev (e.g. two contributors collaborating on shared state) needs ad-hoc setup.
- Production parity is not yet exercised — when cloud lands (Phase 3+), there will be surprises.
- Docker Desktop dependency on macOS introduces occasional friction.

## Alternatives considered

- **Cloud-first dev environment.** Slower iteration, harder onboarding, premature for a walking skeleton.
- **All-Docker dev (every service in Compose).** Hot-reload via Docker volume mounts is finicky in Go; mprocs gives better log streams; native is just faster.

## References

- [`Makefile`](../../../Makefile), [`mprocs.yaml`](../../../mprocs.yaml)
- [`tutorial/README.md`](../../feature-reference/README.md) — boot prerequisites
- ADR-0008 (Cloud target deferred)
