# Tutorial 16: Downloadable plugins (YNH export)

Take an agent you've built in Collective and turn it into a YNH plugin that another Partner — or any YNH user anywhere — can install. The original ACL contract travels with the bundle. Discovery happens via a `marketplace.json` endpoint at the collective root.

The point of the export: **agents you build in Collective aren't trapped there**. They become first-class plugins in the broader YNH ecosystem.

## What's actually happening

Two surfaces:

1. **`agent_publications` table** — one row per agent that's marketplace-visible. Lightweight; just makes the agent discoverable.
2. **Bundle materialised on demand** — the `plugin.json` is generated fresh each time someone hits `/v1/agents/{id}/bundle`, reading from the live agent + its current ACLs. We don't store bundle bytes.

The ACL contract in the bundle is a **snapshot at fetch time**. A YNH user who installs the bundle sees the contract as it was, but actual access remains gated by the live collective's `agent_acls` — the bundle is a documentation artefact + routing manifest, not a sovereign permission.

## Walkthrough

Agent Skills tab listing enabled skills and the ynh install command.

![Agent Skills tab listing enabled skills and the ynh install command](images/ynh-export-agent-skills.png)

Personal access tokens page with the Create a token form.

![Personal access tokens page with the Create a token form](images/ynh-export-tokens.png)

Use Kai's seeded `tell-me-a-joke` agent as the example. Confirm the dev stack is running (`make dev`).

### 1. Publish

```bash
collective login -user kai
collective publish 10000000-0000-0000-0000-000000000001
# → Published 10000000-….
#   Marketplace entry visible at /v1/marketplace.json
#   Bundle: http://localhost:7101/v1/agents/10000000-…/bundle
```

Or via curl:

```bash
curl -s -X POST \
  "http://localhost:7101/v1/agents/10000000-0000-0000-0000-000000000001/publish?collective_id=c0&caller=00000000-0000-0000-0000-000000000001" \
  | jq
```

### 2. See it in the marketplace

```bash
collective marketplace
# → Marketplace: c0 (1 plugins)
#     - kai/tell-me-a-joke
#       Tells programming jokes.
#       http://localhost:7101/v1/agents/10000000-…/bundle

collective marketplace -partner kai
# → Marketplace: kai (1 plugins)
#     - kai/tell-me-a-joke
#       ...
```

Or curl:

```bash
curl -s "http://localhost:7101/v1/marketplace.json?collective_id=c0" | jq
curl -s "http://localhost:7101/v1/partners/kai/marketplace.json?collective_id=c0" | jq
```

Both endpoints are **unauthenticated** — by definition, anything in the marketplace is discoverable.

### 3. Fetch the bundle

```bash
curl -s "http://localhost:7101/v1/agents/10000000-0000-0000-0000-000000000001/bundle?collective_id=c0" | jq
```

You'll see the bundle as JSON, shaped like a ynh manifest with one extra block:

```json
{
  "$schema": "https://eyelock.github.io/ynh/schema/plugin.schema.json",
  "name": "tell-me-a-joke",
  "version": "1.0.0",
  "description": "Tells programming jokes.",
  "author": { "name": "kai", "url": "http://localhost:7101/v1/partners/kai" },
  "collective_agent": {
    "origin": {
      "collective_url": "http://localhost:7101",
      "collective_slug": "c0",
      "agent_id": "10000000-0000-0000-0000-000000000001",
      "owner_username": "kai",
      "published_at": "2026-05-23T..."
    },
    "behaviour": {
      "system_prompt": "Tell programming jokes.",
      "response_field": "joke",
      "classification": "assistant"
    },
    "acl_contract": [
      { "subject": "open", "level": "full" }
    ]
  }
}
```

The `collective_agent` block is Collective's own. ynh refuses a manifest with a field it does not know, so this JSON is not a manifest you can install as it stands: `collective publish -out` (next step) splits it.

### 4. Materialise to disk

```bash
collective publish 10000000-… -out ./bundles
# → Published … (idempotent — refreshes published_at)
#   Marketplace entry visible at /v1/marketplace.json
#   Bundle: ...
#   Wrote bundle to ./bundles/tell-me-a-joke/
```

You get:

```
./bundles/tell-me-a-joke/
├── .agents/
│   └── harness/
│       └── plugin.json      # ynh's manifest: name, version, description, author
├── AGENTS.md                # the agent's system prompt, where ynh reads instructions
├── collective-agent.json    # the collective_agent block: origin, behaviour, ACL contract
└── README.md
```

Install it with released ynh:

```bash
ynh install ./bundles/tell-me-a-joke
```

An agent whose name ynh would refuse is written under a converted name (`My Agent` becomes
`my-agent`). ynh does not read `collective-agent.json`; the file travels with the harness for
tools that route back to the source collective.

The signature that `collective bundle verify` checks covers the JSON the registry returns, not
the files written here.

### 5. Tap an external collective

```bash
collective marketplace -url http://collective.example.com
# → Marketplace: <name> (N plugins)
#     - ...
```

This is the cross-collective discovery story. A YNH user can follow specific Partners they trust without registering an account on every collective.

### 6. Unpublish

```bash
collective unpublish 10000000-…
# → Unpublished 10000000-….
```

The agent disappears from `marketplace.json`. The bundle URL returns 404. **Anyone who already installed the bundle keeps it** — they have their snapshot. If they try to invoke back to the source collective, the live `agent_acls` is what gates them; the snapshot in their installed bundle doesn't grant access.

## Manual test plan

1. **Publish round-trip.** Publish an agent. Confirm `agent_publications` has one row. Confirm `marketplace.json` lists it.
2. **Per-Partner filtering.** Publish from two different Partners. Confirm `partners/X/marketplace.json` shows only X's plugins.
3. **Bundle shape.** Fetch the bundle. Confirm `$schema`, `name`, `version`, `author`, and `collective_agent` are all present and well-formed.
4. **ACL contract travels.** Set a non-trivial ACL set on an agent (e.g. `open=bounded` + `partner:<sam>=full`). Publish. Fetch the bundle. Confirm both ACL rows appear in `collective_agent.acl_contract`.
5. **Re-publish is idempotent.** Publish twice; confirm there's still one row in `agent_publications` and `published_at` has advanced.
6. **Non-owner can't publish.** As Sam, try to publish one of Kai's agents. Expect 403.
7. **Unpublish drops listings.** Unpublish. Confirm `marketplace.json` no longer includes it and the bundle URL returns 404.

The E2E (`tests/e2e/16-ynh-export.sh`) covers all of these automatically.

## What's not here (Phase 3+)

- **Bundle hosting elsewhere** — bundles are served from the live collective. If it's offline, the bundle is unreachable. Mitigation: `-out` writes a local copy.
- **Multi-version publish** — re-publishing refreshes the timestamp; doesn't fork versions. Versioning is a Phase 3 concern.
- **Approval workflow** — publish is unilateral by the agent owner. No collective-admin review.
- **YNH harness Collective adapter** — the bundle has the routing info, but invoking a published agent from a YNH harness needs a Collective client on the YNH side. That's YNH-side work.

## Under the hood

- **Schema:** `agent_publications(id, collective_id, agent_id, owner_partner, published_at)` with `UNIQUE (collective_id, agent_id)` so re-publish updates rather than duplicates.
- **Registry:** `services/registry/agent_publications.go` — 5 endpoints (3 unauthenticated read, 2 owner-gated write).
- **CLI:** `clients/cli/publish.go` — `publish`, `unpublish`, `marketplace` verbs.

## Where to go next

- [Tutorial 15](./agent-builder.md) — build an agent via the wizard, then publish it via this flow.
- [Tutorial 11](./workspace-management.md) — the workspace + ACL primitives behind every agent.
- [ADR-0014](../architecture/adr/0014-multi-collective-tenant-isolation-in-code.md), [ADR-0019](../architecture/adr/0019-acl-audit-snapshots-not-diffs.md) — fail-closed ACLs + audit snapshots; both underpin why "ACL travels with bundle" is honest at publish time.
