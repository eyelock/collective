# infra/terraform/github — GitHub integration repos

Creates the GitHub repos the Collective platform uses as adapter backends for
tasks (Issues), forum discussions (Discussions), and the Store spine (ADR-0079).
One module run manages all repos for one collective slug (`c0`, `c1`, …). This
root is **standalone** — its own provider, its own state, no dependency on the
AWS or Hetzner provider roots.

## Prerequisites

A GitHub fine-grained PAT (or classic token) with:
- `repo` scope — create/update repos
- `admin:repo_hook` scope — register webhooks later via the platform UI

Export it as `GITHUB_TOKEN` (preferred — never lands in state) or pass it via
`-var="github_token=<pat>"`.

## Quickstart

```bash
cd infra/terraform/github

# If the repos already exist, import them before applying.
# (See "Importing existing repos" below.)

GITHUB_TOKEN=<pat> tofu init
GITHUB_TOKEN=<pat> tofu apply          # defaults: org=eyelock, collective_slug=c0
```

For a different collective slug, use a separate workspace so state stays isolated:

```bash
GITHUB_TOKEN=<pat> tofu workspace new c1
GITHUB_TOKEN=<pat> tofu apply -var="collective_slug=c1"
```

## Variables

| Name | Type | Default | Description |
|------|------|---------|-------------|
| `org` | string | `"eyelock"` | GitHub organisation that owns the repos. |
| `github_token` | string (sensitive) | `null` | PAT — prefer `GITHUB_TOKEN` env var. |
| `collective_slug` | string | `"c0"` | Collective identifier prefixed in repo names. |
| `default_visibility` | string | `"private"` | `private`, `public`, or `internal`. |

## Webhooks

Webhook resources are **not** managed here. Webhook URLs are
`GATEWAY_PUBLIC_URL/integrations/{id}/inbound` — the gateway must be live before
the URL is known. Register webhooks via the platform UI after deploy:
**Settings → Integrations → Connect webhook**.

## Importing existing repos

If the repos already exist, import them first so OpenTofu can manage them without
trying to create (and failing on) them:

```bash
GITHUB_TOKEN=<pat> tofu init

tofu import 'github_repository.collective_repos["collective-c0"]'        collective-c0
tofu import 'github_repository.collective_repos["c0-collective-ghAll01"]' c0-collective-ghAll01
tofu import 'github_repository.collective_repos["c0-kai-ghIssues01"]'     c0-kai-ghIssues01
tofu import 'github_repository.collective_repos["c0-kai-ghDiscuss01"]'    c0-kai-ghDiscuss01
tofu import 'github_repository.collective_repos["c0-kai-ghStore01"]'      c0-kai-ghStore01
tofu import 'github_repository.collective_repos["c0-noor-ghAll01"]'       c0-noor-ghAll01

# After import: expect zero diff for the imported resources.
# Any diffs shown are settings the module wants to normalise (e.g. has_wiki).
tofu plan
```

## Adding repos

To add a new persona or kind to an existing collective, add an entry to the
`locals.repos` map in `main.tf` following the naming convention and run
`tofu apply`. The `for_each` key is the stable state identity — renaming an
entry destroys and recreates that repo, so choose names carefully.
