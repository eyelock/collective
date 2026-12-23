# ADR-0139 — List pagination is a single Link-header standard

**Status:** Accepted
**Date:** 2026-06-27
**Relates:** ADR-0030 (domain logic and repository seam — where the SQL `LIMIT`/keyset lives), ADR-0014 (multi-collective tenant isolation — `collective_id` scoping survives filtering), ADR-0122 (notification one-model — the `has_more` body flag this ADR removes)

---

## Context

A sweep of the web UX (`services/web`) against the backend list APIs found that
nearly every collection is fetched **unbounded**: the handler issues a
`SELECT … ORDER BY …` with no `LIMIT`, loads the whole table into memory, and
ranges over all of it in a template. Of ~60 list-render call sites, only three
endpoints accept any bound at all — `/v1/agents`, `/v1/admin/members`, and the
meter's `/v1/usage` (each `limit`/`offset`, default 50 / max 100) — and the web
layer passes a page to **none** of them, so even those silently truncate at the
API default with no "next page" affordance.

Two distinct risks fall out of this:

- **Unbounded growth → memory/latency.** Append-only, high-churn collections —
  interactions, inbox, discussions, tickets, usage, audit, ACL history, recent
  errors, forum posts, network messages — grow without limit. Rendering all of
  them on page load is a latency cliff that worsens with tenure.
- **Silent truncation → correctness.** Where an API *does* default a limit and
  the caller passes no page, rows simply vanish from the UX with no signal
  (`/v1/agents`, `/v1/admin/members`). A collective that crosses 50 agents loses
  agents from the directory.

There is no published IETF standard that mandates *how* a REST API paginates, but
there is one for how it **advertises** the next page: **RFC 8288 (Web Linking)**
and the IANA Link Relations registry define `next`/`prev`/`first`/`last`. This is
the model GitHub, and the wider hypermedia/HTMX community, use. It fits us
unusually well: `services/web` is server-rendered `html/template` + HTMX (50
templates, no client build), so the browser never consumes the API envelope
directly — it calls the web BFF, which returns HTML. The API envelope is read
only by **our own Go code** (the web BFF and the `collective` CLI, both over
`libs/svcclient`), so a header-based signal costs no client-side JS.

The codebase already carries one ad-hoc body convention — the notifications badge
reads a `has_more` boolean from the response body (`handlers_other.go:110`). A
single standard is worth more than backwards-compatibility with one call site.

---

## Decision

### 1. Pagination is advertised via RFC 8288 `Link` headers; the body stays a bare array

A list response returns its rows as the JSON body **unchanged** (no envelope, no
row wrapping) and carries pagination in headers:

```
Link: </v1/interactions?filter[partner]=priya&sort=-created_at&limit=50&after=eyJ0Ijoy…>; rel="next"
```

- **Presence of `rel="next"` is the "has more" signal.** Its absence means last
  page. No separate boolean is needed or returned.
- `rel="prev"` / `rel="first"` are emitted where cheap. `rel="last"` is emitted
  only for offset endpoints that already know the total; keyset endpoints omit it.
- The `next` URL is **opaque** to clients. Whether it encodes offset or a keyset
  cursor is an implementation detail behind the URL (see §4).

### 2. The query contract: page + sort + filter

- **Page:** `?limit=N` (default 50, hard max 100) plus opaque `?after=<cursor>`.
- **Sort:** `?sort=-field,field2` — JSON:API syntax, `-` prefix = descending.
  Sortable fields are an **allowlist per endpoint**, each backed by an index, and
  every sort carries a mandatory `id` tiebreaker so the total order is
  deterministic (pagination over a non-total order skips/duplicates rows).
- **Filter:** named, allowlisted params per endpoint (the shape `/v1/usage`
  already uses — `partner`, `since`, `to`, …), mapped to known columns; never
  client strings spliced into SQL. `collective_id` scoping is always enforced
  server-side regardless of filter input (ADR-0014).
- **Cursor invariant:** a cursor is valid only for the `(sort, filter)` set it was
  issued under. Changing either invalidates it and restarts from page one.

### 3. One shared helper pair in `libs/svcclient` — page, or exhaust

The standard ships as two helpers so "apply it everywhere" cannot reintroduce
silent truncation inside the mesh:

- **Single-page read** surfaces the response `Link` header to the caller (the web
  BFF stamps the `next` URL onto an HTMX "Load more" button; the CLI prints a
  "more" hint or follows it on demand). This requires widening only the
  **list-read path** to carry `http.Header` — not `svcclient.Call`'s signature
  for all callers. Non-list calls (POST/PUT) are untouched.
- **`ListAll` auto-follow** walks `rel="next"` to exhaustion and returns the full
  set. **Background/internal consumers that need every row** — reconciliation
  jobs, notifier sweeps, meter aggregation — call this, never the single-page
  read. Interactive surfaces page; batch jobs exhaust. Same standard, two helpers.

### 4. Mechanism (offset vs keyset) is per-endpoint, hidden behind the opaque URL

Because the `next` URL is opaque, an endpoint may start on `limit`/`offset` and
move to keyset later **without a contract change**. Guidance:

- **Keyset** (`WHERE (sort_key, id) < (…) ORDER BY … LIMIT n`) for the append-only
  firehose lists — interactions, inbox, discussions, tickets, usage, audit, ACL
  history, recent errors, forums, messages. Stable under concurrent inserts and
  index-fast at any depth.
- **Offset** is acceptable for small, bounded, randomly-addressable lists where
  "page 7 of 12" is wanted and depth stays shallow.

### 5. Scope: which lists get this, which stay bounded

From the audit, the standard is **required** on the unbounded/append-only
collections above, plus the two silent-truncation correctness fixes (`/v1/agents`,
`/v1/admin/members`). Domain-bounded lists — an agent's ACL entries, a workspace's
tokens/plugins/stores, a project's members/shares, roles, pending invitations —
take at most a **defensive cap** (e.g. `LIMIT 500`) and need not implement the
full page/sort/filter contract until they demonstrate growth.

### 6. `has_more` is removed in favour of the standard

The notifications response drops its `has_more` body flag and its
`{caller, notifications, …}` wrapper, becoming a bare array; the badge
(`handlers_other.go:110`) instead checks for a `rel="next"` link. Each migrated
endpoint must be cut over in lockstep with **all** its consumers — for
notifications those are `services/web`, the `collective` CLI (which only prints
the JSON, so unaffected by the shape), and `adapters/mcp-tools` (see §7).

### 7. `/v1` is internal; the MCP adapter translates to MCP cursors

`/v1` is **not** a partner-facing contract — partner runtimes reach our list data
through `adapters/mcp-tools`, which is the public face. MCP has its own pagination
standard ([MCP spec, Pagination](https://modelcontextprotocol.io/specification/2025-06-18/server/utilities/pagination)):
an **opaque `cursor` / `nextCursor`** that clients **MUST** treat as opaque and
**MUST NOT** parse, with server-determined page size. Protocol-level pagination
covers only `resources/list` and friends — our list endpoints are exposed as
custom *tools*, so the adapter hand-rolls the same opaque-cursor convention in the
tool result (`nextCursor`) and tool arg (`cursor`).

The two standards therefore **compose at the adapter, they do not conflict**: the
`Link` header is the internal wire format; the adapter consumes it and re-expresses
it as an MCP opaque cursor. The `Link` header is never exposed to MCP clients (the
spec wouldn't allow a parseable cursor anyway). When an endpoint migrates, the
adapter's one generic pagination helper reads the `Link` header (preferring it,
falling back to `has_more` during the transition) and handles a bare-array body;
the partner-facing MCP cursor contract is unchanged. The adapter remains agnostic
to our offset-vs-keyset choice by round-tripping the opaque cursor rather than
doing offset arithmetic.

### 8. Total counts are an opt-in header, omitted on firehoses

The `Link` header advertises *navigation* (next/prev), not *size* — RFC 8288 has
no "total" relation, and the bare-array body carries no metadata. A total, when a
UI needs "Showing 50 of 120" or numbered pages, is **collection-level metadata**
and rides its **own response header**, consistent with keeping pagination metadata
in headers and the body a bare array:

- **`X-Total-Count`** — total matching rows (after filters, before the page limit).

This follows the de-facto convention popularised by [GitLab's pagination
headers](https://docs.gitlab.com/api/rest/) (`X-Total`, `X-Total-Pages`, `X-Page`,
`X-Per-Page`); `X-Total-Count` is the most widely recognised single header across
the ecosystem. (The `X-` prefix is discouraged by
[RFC 6648](https://www.rfc-editor.org/rfc/rfc6648) for new headers, but the
installed-base recognition of `X-Total-Count` outweighs prefix purity here.)
`X-Total-Pages` / `X-Page-Size` are **reserved** for a future numbered-page UI and
need not be emitted for the "Load more" pattern.

Two firm rules:

1. **Opt-in, never required.** A total is emitted only where a UI asks for it
   **and** the count is cheap — i.e. bounded/offset lists (members, agents) where a
   `COUNT(*)` over the filtered set is inexpensive.
2. **Omitted on keyset firehoses and large sets.** Computing an exact `COUNT(*)`
   on every page request is the precise cost keyset pagination exists to avoid, so
   the append-only firehoses (interactions, inbox, tickets, usage, audit) **do not**
   emit `X-Total-Count`; they use "Load more" (next-link presence) or the capped
   "50+" indicator. This mirrors GitLab, which
   [omits `X-Total` / `X-Total-Pages` above 10,000 rows for performance](https://gitlab.com/gitlab-org/gitlab-foss/-/merge_requests/23931) —
   so endpoints that could exceed a threshold drop the total rather than pay for it.

A total **must not** be smuggled onto the `Link` header as an extension target
attribute: although RFC 8288 permits private `link-params`, a target attribute
describes the link's *target*, not the *collection*, and no client parses a custom
`total` param — it would invent private semantics on a standard header. The shared
helpers set/read `X-Total-Count` next to the `Link` header; `svcclient.CallResp`
already surfaces it.

---

## Consequences

- One citable standard (RFC 8288 + IANA relations) governs every list endpoint,
  for every consumer class — web BFF, CLI, and service-to-service over
  `svcclient` — with the pagination signal in one place (the header), the rows
  untouched in the body.
- The migration is incremental: the opaque-URL rule lets endpoints adopt the
  header with offset first and convert to keyset under the same contract later.
  No big-bang rewrite, no row reshaping.
- The plumbing edit is contained to the `svcclient` list-read path (surface
  `http.Header`) plus the new `ListAll`; the ~100 non-list callers are unaffected.
- HTMX cost is near-zero: the browser never reads the header — the Go BFF does,
  and renders the "Load more" button server-side into the HTML fragment.
- Internal batch correctness is protected by construction: anything needing the
  full set uses `ListAll`, so "paginate everywhere" does not silently cap a
  reconciliation or sweep at page one.
- **Out of scope:** retrofitting the full contract onto domain-bounded lists;
  exposing `/v1` as a stable public third-party contract (treated as internal —
  web + CLI — so "conventions, applied", not formal JSON:API conformance).

---

## Alternatives considered

- **Body envelope** (`{items, links, meta}`, JSON:API-inspired). Reads with a
  plain `json.Unmarshal` field — no header plumbing — and keeps metadata visible
  in `curl | jq`. Rejected in favour of the citable RFC-8288 standard and an
  unchanged body shape; the header cost is a small parser in our own Go clients,
  not client-side JS, given the server-rendered architecture.
- **Full JSON:API conformance** (`type`/`attributes` row wrapping, `included`,
  relationships). A real community spec, but the document model wraps every row
  and would rewrite all ~60 handlers for ceremony neither consumer needs.
  Rejected for an internal API.
- **OData** (`$top`/`$skip`/`$filter`/`$orderby`, `@odata.nextLink`). The only
  ratified standard covering paging+sort+filter together, but the `$filter`
  grammar is a heavy implementation burden. Rejected as overkill.
- **Keep `has_more` and add `Link` alongside.** Backwards-compatible, but ships
  two pagination conventions in one codebase, defeating the single-standard goal.
  Rejected; notifications migrates.
- **Offset/limit everywhere** (extend the existing three endpoints' pattern).
  Simplest mental model, but offset skips/duplicates rows under the concurrent
  inserts that define our firehose lists, and degrades at depth. Rejected as the
  *default*; retained as a permitted per-endpoint mechanism behind the opaque URL.
