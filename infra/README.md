# Infrastructure

Operational artifacts — Docker, Terraform, environment configs.

| Subdirectory | Purpose |
|---|---|
| `docker/` | Per-service Dockerfiles + Postgres init scripts |
| `terraform/` | OpenTofu provider module — the ADR-0076/0083 box contract + the AWS implementation, state bootstrap, and the portability drill. See `terraform/modules/README.md` and `docs/runbooks/lifecycle/provision.md`. |
| `env/` | Environment-specific config templates (local, dev, prod) |

## Phase 1 Posture

Local-first. The dev experience uses `docker-compose.yml` at the repo root (Postgres + Keycloak) plus native processes orchestrated by `mprocs` reading `Procfile`.

Per-service Dockerfiles exist from day one so the eventual cloud transition is cheap, but we don't *develop* through Docker.
