# ADR-0079: The Store spine — workspace-owned, adapter-backed stores with context bindings

**Status:** Accepted
**Implementation:** Partial — slices 1–2 shipped (registry domain + web/CLI surfaces). Backends:
**native** (read-write, inline-encrypted), **github-repo** (read/reference), and
**s3** (read-write, partner-brings-bucket, S3-compatible via endpoint URL — MinIO/
Hetzner/Backblaze/AWS). The s3 backend is the first external backend with
`CanWrite=true`: uploads stream THROUGH Collective INTO the partner's bucket (an
s3 item carries no `content_encrypted`; bytes live in the bucket, the row records
the object key + size). Creds ride ADR-0070 `partner_integrations` (adapter_type
`s3`; JSON map: `endpoint_url/access_key/secret_key/bucket`, optional
`prefix/region`). Client: a hand-rolled minimal AWS SigV4 over `net/http` (the
registry module keeps two direct deps; no SDK pulled in). e2e chapter 47 gains an
s3 section gated on MinIO reachability (skips on dev stacks without it); the
acceptance overlay seeds a MinIO bucket.
**Date:** 2026-06-05
**Builds on:** ADR-0003 (external tools stay external), ADR-0062 (workspace git endpoint + per-workspace AES-256-GCM encryption — the native backend's storage substrate), ADR-0066 (spine-and-adapter pattern), ADR-0070 (partner integration credentials, context-scoped bindings), ADR-0072 (deliverables deferred to Consultancy/Store), ADR-0073 (spine domains)
**Superseded by:** —

> **Substrate note.** The workspace git endpoint and per-workspace encryption are defined in
> **ADR-0062** (the YNH/skills plugin model): the registry's `githttp.go` serves a *synthetic, read-only* git tree assembled
> on the fly from DB rows, and per-workspace AES-256-GCM encryption lives in
> `libs/skills` (`Encrypt`/`Decrypt`) backed by the `workspace_keys` table and the
> `pgxKeyStore`. ADR-0066 in this repo is the spine-and-adapter pattern for Discuss/Track.
> The decision is unchanged; the native backend reuses the **`libs/skills` encryption +
> `workspace_keys`** substrate (the same bytes-at-rest model as skill bodies), not a new
> blob store. The git endpoint itself stays read-only and synthetic — store item bytes are
> a sibling encrypted-BYTEA column, not new git objects.

## Context

ADR-0073 names three spine domains — Discuss, Tasks, Store — "the materials a collaboration
is made of." Two exist (the stream's talk/tasks media); the third has been deferred twice:
ADR-0066 parked Store/Skills, and ADR-0072 pushed Deliverables into "a future ADR in the
Consultancy/Store space," leaving an acknowledged gap (no Deliverables UI).

The deciding observation: the Store is
**adapter-shaped, like channels**. GitHub Discussions and Issues are external backends for
the Discuss and Tasks spines; OneDrive, Google Drive, and a partner's own repos are external
backends for the Store spine. The platform brokers access to where a partner's material
already lives — it does not warehouse it. "Everyone brings their crates," literally.

## Decision

- A **Store** is a workspace-owned, named container — **plural per workspace** — with a
  **backend**. Items (kind: file or link) live in stores. A default native store is
  auto-created on first use, so sharing a file requires no setup ceremony.
- **Rung-1 backends**, proving the adapter seam with two real implementations:
  **native** — zero-setup, implemented atop the existing per-workspace encryption
  substrate (ADR-0062: `libs/skills` + `workspace_keys`), reusing its storage and
  encryption model; and **github-repo** — the partner's own repository, riding ADR-0070
  credentials (`partner_integrations`). Adapters expose capability flags; native is
  read-write, github-repo is read/reference.
- **Bindings, both grains**: a store binds to a context (collaboration or project —
  agents and forums later), making its items live-readable to that context's parties,
  Slack-style; and a single item can be referenced into a conversation. Visibility:
  owner full; bound-context parties read; everyone else, silent denial.
- The stream gains the third medium (`store`) when the web slice lands; collaborations
  carrying store payload become filterable alongside talk and tasks.

## Future rungs (named, not built)

**Deliverables** — a referenced item + acceptance state on a consultancy; closes
ADR-0072's gap. **OneDrive** and **Google Drive** adapters — one OAuth integration each.
**Agent read-access** — agents consulting bound reference material; the bridge to the
scripts/skills work. **Library-level ACL sharing** — browsing a partner's public crates.
**iCloud Drive: recorded as not viable** — Apple exposes no workable third-party API for
iCloud Drive; revisit only if that changes.

## Alternatives considered

- **Platform-warehoused blobs** (Postgres bytea or an S3 bucket) as *the* model — rejected
  as un-Collective (ADR-0003: external tools stay external). The native backend exists
  only as the zero-setup default and reuses the encryption substrate the platform already
  runs.
- **Collaboration-payload ownership** (plain attachments) — rejected: it would be the only
  unowned workspace-scoped material in the platform, with a remodel owed the moment
  Deliverables or Skills arrive.
- **One store per workspace** — rejected: assigning different stores to different contexts
  (the channel-binding pattern) is the point.

## Consequences

- Channels and stores converge on one mental model: external systems adapt in; bindings
  scope them to contexts. New OAuth surface arrives only when a drive rung lands.
- The portability drill's one-archive property holds exactly as far as the workspace
  encryption substrate is covered — the native backend adds no new stateful system (item
  bytes are an encrypted-BYTEA sibling of skill bodies, in the same Postgres).
- Slice 1 ships the domain (registry, adapters, API, e2e); the web surfaces (library page,
  attach UX, the third chip) follow as slice 2 behind the conversation-lens work.

## The adapter interface (rung-1 shape)

    // A StoreBackend is the seam every store backend satisfies. Native is read-write;
    // github-repo is read/reference. Capability flags let the API reject a write to a
    // read-only backend up front rather than discovering it at the adapter.
    type StoreBackend interface {
        Type() string          // "native" | "github-repo"
        Caps() BackendCaps     // capability flags — checked before dispatch

        List(ctx, StoreRef) ([]BackendItem, error)               // file items the backend knows about
        Get(ctx, StoreRef, key string) (io.ReadCloser, FileMeta, error)  // stream item content
        Put(ctx, StoreRef, key string, r io.Reader, FileMeta) (BackendItem, error)  // ErrUnsupported if !CanWrite
        Delete(ctx, StoreRef, key string) error                  // ErrUnsupported if !CanWrite
    }

    type BackendCaps struct {
        CanList, CanGet, CanWrite bool   // native: T/T/T   github-repo: T/T/false (rung 1)
    }

Link items (`kind = link`) are backend-independent — a URL + title row, never dispatched to a
backend. OneDrive/GDrive/Deliverables slot in as new `StoreBackend` implementations with their
own `Caps()`; nothing in the contract changes.

The **s3** backend (added after slices 1–2) proved the write half of the contract: it is the
first external backend with `Caps().CanWrite=true`. Like github-repo it is constructed per-call
from resolved `partner_integrations` creds (not via `backendFor`, which only returns the inline
native backend); unlike github-repo it accepts `Put`/`Delete`, so the create-item handler routes
an s3 upload's bytes through `Put` into the partner's bucket and records a byte-less row. Listing
an s3 store reads live from the bucket (ListObjectsV2), exactly as github-repo reads the repo
contents — the DB row exists to give a Collective-uploaded object a stable id for bindings.

## Obligations

- Goose migration (never edit baseline): the `store_spine` migration adds `stores`,
  `store_items`, `store_bindings`.
- E2E: chapter **47** (`47-store-spine.sh`); the github-repo backend is exercised with a
  faked client at the unit level.

## References

- ADR-0062 — per-workspace AES-256-GCM encryption + the workspace git endpoint (the native substrate)
- ADR-0066 — spine-and-adapter pattern (the channels mental model this mirrors)
- ADR-0070 — partner integration credentials (`partner_integrations` — the github-repo cred source)
- ADR-0067 — composite (collective_id, id) FKs for tenant integrity
- ADR-0073 — the three spine domains; Store is the third
- ADR-0074 — party-guard idiom (a collaboration's parties; asks are `interactions` rows)
