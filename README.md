# Collective

Infrastructure for trusted groups to pool, protect, and selectively share their professional expertise — amplified by AI agents, governed by per-consumer access policies, and metered from day one.

> **Licence.** Collective is open source under the [Apache License 2.0](./LICENSE) (Apache-2.0). Contributions are accepted under the [Developer Certificate of Origin](./CONTRIBUTING.md#sign-off-dco).

## What Collective does

A collective is a group of people who already trust each other and want to put their expertise to work for one another. See [The Collective model](./docs/concepts/the-collective-model.md).

- **[Agents](./docs/concepts/agents-and-engagement-levels.md)**: each Partner publishes what they know as agents that answer in their name.
- **[Engagement levels](./docs/guides/engagement-types.md)**: from a quick automated answer to a question, a review thread or a paid consultancy.
- **[Access control](./docs/concepts/access-control-explained.md)**: every agent starts closed, and its owner decides who can use it.
- **[Concierge and discovery](./docs/feature-reference/concierge-orchestration.md)**: find which agent can help, or ask the collective's front door.
- **Skills**: [write and check](./docs/guides/editing-skills.md) what an agent knows, [grade it with test runs](./docs/guides/skills-ide.md), and [share it in an internal marketplace](./docs/guides/skill-marketplace.md).
- **Working together**: [forums](./docs/guides/forums.md), [tasks](./docs/feature-reference/tasks.md), [file stores](./docs/feature-reference/store-spine.md) and a [schedule](./docs/feature-reference/schedule-spine.md).
- **[Integrations](./docs/guides/integrations.md)**: Slack, GitHub, Jira and S3, with [notifications](./docs/guides/channels.md) by email or Slack.
- **[Usage and billing](./docs/feature-reference/billing-reports.md)**: every interaction is metered and attributed from the start.
- **[Your own model and key](./docs/guides/model-and-byok-setup.md)**: choose a model, or pay a vendor directly.
- **[Consent and deletion](./docs/guides/compliance.md)**: controls over your data and your agents.

## Screenshots

All three show the local demo data.

![The dashboard for the demo user kai: a list of questions, reviews, consultancies, tasks and a booking waiting for them, beside the navigation sidebar](./docs/assets/readme/dashboard.png)

*The dashboard: everything directed at you.*

![The Discover page: cards for agents published in the collective, each with its owner, a description and an Ask this agent button](./docs/assets/readme/discover.png)

*Discover: the agents in your collective and the people behind them.*

![A review thread titled Studio fit-out, between kai and sam, with a Resolve button, an offer to propose a consultancy and the messages so far](./docs/assets/readme/review-thread.png)

*A review: a conversation that can grow into a consultancy.*

## Use it with your AI assistant

This repository is a plugin marketplace named `eyelock-collective`. `collective-guide` is for using Collective: a front-door skill, the Partner skills and sub-agents, the platform's model and the starter agents. `collective-dev` is for working on Collective itself.

```bash
# Claude Code
claude plugin marketplace add eyelock/collective
claude plugin install collective-guide@eyelock-collective

# GitHub Copilot CLI
copilot plugin marketplace add eyelock/collective
copilot plugin install collective-guide@eyelock-collective

# OpenAI Codex
codex plugin marketplace add eyelock/collective
codex plugin add collective-guide@eyelock-collective
```

`collective-guide` replaces the `collective-partner`, `collective-foundations` and `collective-starter` plugins. If you have any of them, remove it and install `collective-guide`:

```bash
claude plugin marketplace update eyelock-collective
claude plugin uninstall collective-partner@eyelock-collective
claude plugin install collective-guide@eyelock-collective
```

On Copilot CLI use `copilot plugin uninstall` and `copilot plugin install`; on Codex, `codex plugin remove` and `codex plugin add`.

To put only the guide skill in your own [ynh](https://github.com/eyelock/ynh) harness (pick any other skill under `.agents/skills/` the same way):

```bash
ynh include add <harness> github.com/eyelock/collective --path .agents --pick skills/collective-guide
```

## Developer quick start

### How the pieces fit

You use Collective through the **web** app. Agent calls go through the **gateway**, which checks access against the **registry** and records each call as an event. The **logger** turns events into history and the **meter** into usage. The **notifier** delivers notifications, and the **concierge** answers discovery questions. Command-line and MCP clients use the same platform.

| Piece | What it does | Port |
|---|---|---|
| `services/web` | Web app | 7500 |
| `services/gateway` | Authorises and routes calls | 7100 |
| `services/registry` | Workspaces, agents, access rules | 7101 |
| `services/concierge` | Discovery and brokering | 7200 |
| `services/logger` | Interaction history | none |
| `services/meter` | Usage accounting | 7300 |
| `services/notifier` | Notifications | 7400 |
| `services/mock-runtime` | Stand-in for a Partner-hosted runtime | 7600 |
| `services/security-scanner` | Scans skills (container) | 7700 |
| `adapters/collective-mcp` | MCP server | 7201 |
| Postgres, Keycloak (sign-in), GreenMail (test mail) | Containers | 5432, 8080, 1025 and 3143 |

[`mprocs.yaml`](./mprocs.yaml) is the authoritative list of what `make dev` runs.

### Prerequisites

- Docker with Docker Compose, running
- Go 1.26 or later, with `$(go env GOPATH)/bin` on your `PATH`
- Node.js 24 or later
- On macOS, [Homebrew](https://brew.sh) (`make install` uses it for `mprocs`); elsewhere, install [`mprocs`](https://github.com/pvolok/mprocs) first

### Run it

```bash
make install   # one-time: air, mprocs, pnpm and node dependencies
make dev       # infra, migrations and all services, with hot reload
```

`make dev` stays in the foreground. It first **stops whatever is already listening** on ports 3000, 7100, 7101, 7200, 7201, 7300, 7400 and 7500. The first run takes longer because it pulls and builds container images.

When every process shows `UP` (`seed` stays `DOWN`: it is for `make dev-seeded`), open a second terminal and add demo data. A fresh stack has no demo agents or history.

```bash
make demo-seed
```

Then open <http://localhost:7500> and sign in as `kai` with the password `dev`. `sam`, `priya`, `marcus`, `noor` and `jo` use the same password. These are local demo accounts only.

Live model answers need an `ANTHROPIC_API_KEY` exported before `make dev`; without one, the demo's canned agents still answer.

`make ps` shows what is listening, and `make psql` opens a database shell. To stop, press `q` in `mprocs`, then `x` to confirm. The containers are removed; the database is kept.

More on secrets, resetting the database and the demo data: [dev setup](./docs/runbooks/dev/dev-setup.md).

## Where to find the current state

The canonical sources for anything that moves:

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
├── .agents/           Agent content: skills, agents and the dev harness
├── infra/             Docker, dev keys
├── tools/             Dev tooling (migrations, sensors, scripts)
├── tests/e2e/         Executable tutorial twins (one script per chapter)
└── docs/              The docsify site: architecture, ADRs, tutorials, protocol, runbooks
```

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
make docs   # serves on http://localhost:3000 (make dev already serves it)
```

## Contributing

See [CONTRIBUTING.md](./CONTRIBUTING.md) — branching (Gitflow, squash to `develop`), the quality gate, ADR and tutorial conventions, and schema-change rules.
