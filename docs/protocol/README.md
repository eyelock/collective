<!-- audience: contributor -->
# Protocol

Cross-service contracts. The wire formats and schemas that services produce / consume bindings from.

| File | Covers |
|---|---|
| [`api.md`](./api.md) | Every HTTP endpoint across gateway / registry / concierge / meter / notifier — request and response shapes, status codes, auth |
| [`events.md`](./events.md) | Outbox event payloads carried through `outbox_events` → `interactions` |
| [`mcp-tools.md`](./mcp-tools.md) | The twelve MCP tools + resource catalogue — shared package served by both stdio and HTTP transports |
| [`openapi/`](./openapi/) | Machine-readable Swagger 2.0 specs per service — generated from handler annotations via `make generate-api-spec`. Consume these with any OpenAPI tooling or browse them in the [API Explorer](../api-explorer.html ':ignore'). |

The database schema reference lives one directory over at [`architecture/schema.md`](../architecture/schema.md) — it's organisationally "architecture" not "protocol", but you'll usually read it alongside the API doc.

## Why this directory exists

For a polyglot stack, the *seam* between languages is the protocol. Today everything is in Go or TypeScript and shares a Postgres database — but the contracts described here would survive a rewrite of any service in any language. The aim is that a future agent (or contributor) can read these docs in one pass and know:

- What every HTTP route accepts and returns
- What every outbox event means
- What every MCP tool does
- What every database table holds

…without grepping through code.

## Format

The docs use two layers, which serve different audiences:

**Prose (`api.md`, `events.md`, `mcp-tools.md`)** — the human-readable layer. Covers auth models, silent denial, pagination conventions, and the *why* behind response shapes. This is what a developer reads to understand the contracts.

**OpenAPI specs (`openapi/<service>.yaml`)** — the machine-readable layer. Generated from handler annotations using `swaggo/swag`; run `make generate-api-spec` to regenerate. Consume these for:
- Interactive API explorers (Scalar, Swagger UI)
- Client code generation (`oapi-codegen`, etc.)
- Contract testing and linting
- MCP tool discovery

Both layers are maintained together. The prose is the source of narrative truth; the spec is the source of machine truth. Neither replaces the other.

### OpenAPI generation setup

Each Go service declares its API using `swaggo/swag` annotations on handlers. The generation target:

```bash
make generate-api-spec   # regenerate gateway spec (only service annotated so far)
```

Output goes to `docs/protocol/openapi/<service>.yaml`. These files are committed to the repo so consumers can access them without running the generator.

### Interactive API explorer

Open **[API Explorer](../api-explorer.html ':ignore')** — the docs site hosts a standalone Scalar viewer pre-loaded with the gateway spec. Try-it-out works against `localhost:7100` in local dev.

## Contract evolution

Same policy as the database schema (see [`schema.md#schema-evolution`](../architecture/schema.md#schema-evolution)):

- **Additive changes are safe** — new optional fields, new endpoints, new event types. Existing clients ignore what they don't know about.
- **Breaking changes** — removing a field, tightening a type, renaming a route — require a coordinated multi-service deploy. Phase 1: avoid them. Phase 2: bump a `/v1/` → `/v2/` and run both side by side.
- **The README in each service** is the secondary index — every endpoint listed there should appear here too. Inconsistency is a documentation bug.

## When you change a contract

1. **Code first**: change the actual handler in `services/.../main.go` (and its tests).
2. **Update the relevant doc here**: `api.md` for HTTP, `events.md` for outbox payloads, `mcp-tools.md` for MCP tools.
3. **If the change is observable in a tutorial step**: update the matching `docs/feature-reference/NN-*.md` and `tests/e2e/NN-*.sh`.
4. **If the change touches the DB schema**: add a goose migration under `tools/migrate` (ADR-0053) and update [`architecture/schema.md`](../architecture/schema.md).

A future linter could check that every route in code appears in `api.md` and vice versa. Not yet built — Phase 2 candidate.
