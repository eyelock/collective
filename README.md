# Collective

Infrastructure for trusted groups to pool, protect, and selectively share their professional expertise — amplified by AI agents, governed by per-consumer access policies, and metered from day one.

> **Licence.** Collective is open source under the [Apache License 2.0](./LICENSE) (Apache-2.0). Contributions are accepted under the [Developer Certificate of Origin](./CONTRIBUTING.md#sign-off-dco).

## Where to find the current state

This README deliberately avoids restating anything that moves. The canonical sources:

| What | Where |
|---|---|
| Current architecture & decisions | [`docs/architecture/adr/INDEX.md`](./docs/architecture/adr/INDEX.md) — the decision log; each ADR carries an **Implementation** field saying whether/where it shipped |
| Architecture overview | [`docs/architecture/overview.md`](./docs/architecture/overview.md) |
| What works, demonstrably | [`docs/tutorial/`](./docs/tutorial/README.md) — every chapter has an executable twin in [`tests/e2e/`](./tests/e2e/) |
| Release history | git tags (`git tag -l`) — versioning is tag-only, no VERSION file |
| API / protocol | [`docs/protocol/`](./docs/protocol/) |

Issue and pull request numbers in the text and history notes refer to the earlier private repository.

## Repo layout

```
collective/
├── services/          Long-running services (one dir per service, each with a README)
├── adapters/          Inbound channel + MCP adapters
├── clients/           Partner-facing clients (cli)
├── domain/            Core domain contracts
├── libs/              Shared Go libraries
├── policy/            Shared policy bundle
├── agents/, skills/   Platform agent + skill artifacts (seeded content)
├── infra/             Docker, dev keys
├── tools/             Dev tooling (migrations, sensors, scripts)
├── tests/e2e/         Executable tutorial twins (one script per chapter)
└── docs/              The docsify site: architecture, ADRs, tutorials, protocol, runbooks
```

## Quick start (local dev)

Prerequisites and one-time setup are kept current in [`docs/runbooks/dev/dev-setup.md`](./docs/runbooks/dev/dev-setup.md).

```bash
make install   # one-time: toolchain + deps
make dev       # everything: infra + all services under mprocs, hot-reload
make smoke     # verify the loop end-to-end
```

The full service set, ports, and boot order live in [`mprocs.yaml`](./mprocs.yaml) — that file *is* the authoritative list. While the stack runs: `make ps` (what's listening), `make interactions` (recent traffic), `make usage` (rollups), `make psql` (DB shell).

## Tests

```bash
make test        # per-service unit tests
make test-e2e    # full e2e suite (tests/e2e/run-all.sh)
make test-e2e-NN # one tutorial chapter by number
make check       # fmt-check + lint + test — local rehearsal of the CI gates
```

A failed e2e assertion prints its test ID (e.g. `T46.8c`); the same ID appears in the matching tutorial chapter under [`docs/tutorial/`](./docs/tutorial/).

## Browsing the docs

The repo doubles as a docsify site — tutorials, contracts, ADRs, and runbooks from one sidebar:

```bash
make docs   # serves on http://localhost:3000
```

## Contributing

See [CONTRIBUTING.md](./CONTRIBUTING.md) — branching (Gitflow, squash to `develop`), the quality gate, ADR and tutorial conventions, and schema-change rules.
