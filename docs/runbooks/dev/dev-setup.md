# Dev Setup

The local all-in-one flow. `make dev` boots Postgres + Keycloak + GreenMail, applies migrations, and
launches every service under `mprocs`. For running services **individually** (staging, production,
or one at a time) and the full secret inventory, see
[secrets-setup.md](/runbooks/lifecycle/secrets-setup.md).

## Prerequisites

- Docker with Docker Compose, running
- Go 1.26 or later, with `$(go env GOPATH)/bin` on your `PATH`
- Node.js 24 or later
- On macOS, [Homebrew](https://brew.sh) (`make install` uses it for `mprocs`); elsewhere, install `mprocs` first

## Setting up after cloning

### 1. Install tooling (one time)

```bash
make install
```

Installs the Go tooling (`air` for hot-reload), `mprocs`, pnpm and the node deps (`pnpm install`).

### 2. Boot the stack

```bash
make dev
```

This runs `make dev-infra` (Postgres, Keycloak, GreenMail, the security scanner and migrations) and then
launches all services via `mprocs`. It first stops whatever is listening on ports 3000, 7100, 7101,
7200, 7201, 7300, 7400 and 7500.

### 3. Add demo data

In a second terminal, once every process but `seed` shows `UP`:

```bash
make demo-seed
```

### 4. Sign in

Open <http://localhost:7500> and sign in as `kai` with the password `dev` (a local demo account).

The frontend assets under `services/web/static/vendor/` are committed. Run `make vendor-assets` only
when you change a version in `scripts/vendor-assets.sh`.

---

## Do I need to set any secrets?

**No — `make dev` works out of the box.** The security-critical dev secrets are inlined in
`mprocs.yaml`, and everything else falls back to localhost defaults baked into each service (DB URL,
OIDC issuer/audience, ports, SMTP→GreenMail).

The dev secret that `mprocs.yaml` sets inline (dev-only value — **never** use it anywhere else):

- **`COLLECTIVE_ROOT_KEY`** — the all-zero dev key, set on **both** the registry **and** the gateway
  so they share the per-workspace encryption in `workspace_keys` (ADR-0062 / ADR-0070). This is what
  makes partner integration credentials survive a restart. Don't unset it on either service — the
  gateway would fall back to a random ephemeral key, and credentials sealed under the old key become
  unreadable.

The notifier→gateway dispatch hop's trust key is also supplied by `mprocs.yaml` for dev — see
[secrets-setup.md](/runbooks/lifecycle/secrets-setup.md#2-shared-trust-material--what-must-match) for what it
is and how it works in a real deployment.

> **`.env` is NOT auto-loaded by `make dev`.** The Makefile runs `mprocs` directly and never sources
> `.env`; the dev vars come from `mprocs.yaml` inline plus in-code defaults. The repo's
> `.env.example` is a **template for running services individually** (see
> [secrets-setup.md](/runbooks/lifecycle/secrets-setup.md)). To use it in a manual run, load it into your
> shell yourself: `set -a; . ./.env; set +a`.

## Adding an optional secret for dev

`mprocs` child processes inherit your shell environment, so any var **not** already inlined in
`mprocs.yaml` can be injected by exporting it before `make dev`:

```bash
export ANTHROPIC_API_KEY=sk-ant-...   # enable live LLM agents (canned agents work without it)
make dev
```

Vars that `mprocs.yaml` sets inline (like `COLLECTIVE_ROOT_KEY`) can't be overridden from the shell
this way — edit `mprocs.yaml` for those.

---

## Resetting the dev database

To start over with a clean database (drops all data, re-runs migrations from scratch):

```bash
docker compose down -v && make dev-infra
```

The `-v` flag drops the Postgres data volume. `make dev-infra` then recreates the containers and runs all migrations, leaving you with a fresh c0 and the seeded cast.

## Demo seed — "c0 at day 60" (ADR-0100)

After a clean stack, you can populate c0 with a lived-in 60-day history:

```bash
docker compose down -v && make dev-infra   # clean slate
make dev                                    # bring up all services
make demo-seed                             # run the narrative builder
```

`make demo-seed` drives the real gateway and registry APIs to mint associates, create projects, open reviews and consultancies, post tasks and forum threads — then does a thin backdating pass to spread timestamps across ~60 days. It takes about a minute.

Each associate the seed mints gets a random password, which is not printed. To log in as one, set its password before the first seed, for example `DEMO_TOM_PASSWORD` for `ds_tom` (the refs are under `mint_associates` in `tools/demo-seed/scenario.yaml`).

Once done, log in as any partner (kai, sam, marcus, etc.) and browse a collective that has real history.

> **Note:** `make demo-seed` requires the full service stack to be running (`make dev`), not just the infra (`make dev-infra`). It talks to the gateway on `:7100` and the registry on `:7101`.

## Key rotation (COLLECTIVE_ROOT_KEY)

> 🔴 **This key is irrecoverable.** It wraps every per-workspace key in `workspace_keys`, which in
> turn encrypt all skill bodies and partner integration credentials. Lose the key, or rotate it
> *without* the re-wrap below, and **every encrypted value at rest is permanently destroyed** — no
> recovery. Back it up in a secret manager before anything else.

The root key wraps all per-workspace keys in `workspace_keys`. Rotating it requires:

1. Generate a new key: `openssl rand -hex 32`
2. For each row in `workspace_keys`: decrypt `key_ciphertext` with the old root key, re-encrypt
   with the new root key, update the row.
3. Update the env var on **both** the registry and gateway, then restart them.

To rotate it, use `tools/rewrap-root-key` ([rotation steps](../lifecycle/secrets-setup.md)).
