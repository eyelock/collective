# Tutorial 47: The Store spine — everyone brings their stores (ADR-0079)

A collaboration is made of three kinds of material: the **talk** (questions, reviews, the conversation),
the **tasks** (the work to do), and the **store** — the *things* you share: files and links. Two of the
three already lived in the stream as media chips (💬 talk, ☑ tasks). This chapter lands the third:
**🗃 store**.

The metaphor is **stores**. A **store** is a workspace-owned, named container — you have as many as you
like — that holds **items** (a file, or a link). You **bind** a store to a **conversation, a project, a
review, or a consultancy**, and its items become live-readable to that context's parties. Slack-style:
the store stays yours; binding just grants a context a window into it. On a two-person context (a review
or a consultancy) **either side may bring their own crates** — you each bind stores from your own
workspace, and the other party reads them.

The decisive design choice (the *adapter* reframe of
[ADR-0079](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0079-store-spine-workspace-owned-adapter-backed.md)):
a store is **adapter-shaped, like a channel**. The platform brokers access to where your material already
lives — it does not warehouse it. Three backends ship today:

- **native** — zero setup. Bytes live here, **encrypted at rest** (the same per-workspace AES-256-GCM
  substrate that protects skill bodies). Read-write. A default `General` store is auto-created the first
  time you share something, so there is no setup ceremony.
- **github-repo** — references **your own** repository (using your GitHub integration credentials). The
  platform reads and references the files; it never copies them in. Read/reference only at rung 1.
- **s3** — connects **your own** S3-compatible bucket (MinIO, Hetzner Object Storage, Backblaze B2, or
  AWS S3). **Full read-write**: you upload through Collective and the bytes go straight into *your*
  bucket; listing, streaming, and deleting all broker through to it. Collective never keeps a copy — the
  object lives in your bucket, and the store row records only its key and size.

The automated twin is [`tests/e2e/47-store-spine.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/47-store-spine.sh).

## Where it lives

| Surface | What you do |
|---------|-------------|
| **Stores** (under *Your expertise* in the sidebar) | List your stores; create one (native by default); open a store to upload a file, add a link, or delete an item; rename or delete a store. |
| A **conversation** or **project** page | The **🗃 Store** section shows the bound stores' items and any single items referenced into the thread. If you own the context, controls let you **share a store** (store-grain) or **reference one item** (item-grain) — both picked **by name**. |
| The home + person streams | The **🗃 store** chip filters to collaborations carrying store payload, beside 💬 talk and ☑ tasks. |

No UUID ever shows: stores, items, and GitHub integrations are all picked by **name**.

## Walk it (web)

Stores page with a store list and Create a store form.

![Stores page with a store list and Create a store form](images/store-spine-stores.png)

Store detail with items, file upload and link forms.

![Store detail with items, file upload and link forms](images/store-spine-store.png)

1. **Make a store.** Sidebar → **Stores** → *Create a store* → name it `Renovation plans`, backend
   *native*. It appears in the list with a `native` badge and an item count of 0.
2. **Fill it.** Open the store. *Upload a file* (up to **25 MB** — the cap is stated on the form and
   enforced) and *Add a link* (title + URL). Both appear in the items table with their kind, size/URL, and
   the date added.
3. **Share it into a conversation.** Open an ask your agent answered (`/collab/ask/{id}`). Because you own
   that context, the **🗃 Store** section shows *+ Share a store* and *+ Reference one item*. Share
   `Renovation plans`. (Behind the scenes the binding keys on the ask's **public interaction id** — the
   same id the gateway hands callers, never an internal primary key.)
4. **The other party sees it.** When the asker opens the same ask, the **🗃 Store** section now lists the
   store's items with download/open links — streamed through the registry's content endpoint (native files
   decrypt on the way out). A **non-party** sees **no Store section at all** — silent denial, no hint the
   store exists.
5. **The chip lights up.** Back on your dashboard, the ask row now carries the **🗃** medium icon, and the
   **🗃 store** chip filters the stream to rows carrying store payload.

## Walk it (CLI)

The `collective store` verbs are the API parity for the same model:

```sh
collective store create -name "Renovation plans"          # native by default
collective store list                                     # your stores + item counts
collective store upload -store <store_id> -file plan.pdf  # native, ≤25MB
collective store link   -store <store_id> -url https://example.com/spec -title "Spec site"
collective store items  -store <store_id>
# share the whole store into an ask (collaboration = the public interaction id):
collective store bind   -store <store_id> -context-kind collaboration -context-id <interaction_id>
# or reference a single item:
collective store bind   -store <store_id> -context-kind collaboration -context-id <interaction_id> -item <item_id>
collective store bindings -store <store_id>
collective store unbind  -binding <binding_id>
```

A `github-repo` store needs your integration and the repo:

```sh
collective store create -name "Design repo" -backend github-repo -repo octocat/hello -integration <id>
```

## Connect your own S3 bucket

The **s3** backend is *partner-brings-their-bucket*: you point Collective at an S3-compatible bucket you
already run, and it brokers reads and writes — your bytes never leave your storage.

1. **Add an S3 integration.** *Settings → Integrations → Add an integration* → **S3 bucket**. Fill in the
   **endpoint URL** (your provider's S3 API endpoint — e.g. `https://s3.eu-central-1.amazonaws.com`, or
   `http://minio:9000` for a self-hosted MinIO, whose host the installation must list in
   [`OUTBOUND_ALLOWED_HOSTS`](../runbooks/lifecycle/secrets-setup.md)), **access key**, **secret key**, and optionally a default
   **bucket** and **region** (region defaults to `us-east-1`, which is fine for MinIO and most providers).
   The secret key is stored **encrypted** and is **never shown again** after you save it.
2. **Make a bucket store.** *Stores → Create a store* → backend **S3 bucket** → pick the integration
   (by name), name the **bucket**, and optionally a **prefix** (a folder inside the bucket — one set of
   keys can back several stores at different buckets/prefixes).
3. **Fill it.** Upload a file just like a native store (still capped at 25 MB) — except the bytes travel
   *through* Collective and land in **your** bucket. The store's listing comes **live from the bucket**, so
   objects you put there by other means show up too.
4. **Share + delete behave identically.** Bind the store to a conversation or project and its parties read
   the bucket's objects through the same content endpoint; a non-party is silently denied. Deleting a file
   removes the object **from your bucket** as well as the store row.

**What stays where:** with an s3 store, the **bytes live in your bucket** — Collective only brokers access
and stores the object key + size. (Contrast native, where bytes live encrypted inside Collective.)

```sh
# connect a bucket you own (the integration supplies the endpoint + keys):
collective store create -name "Renovation bucket" -backend s3 -integration <id> -bucket renovation-store -prefix 2026/plans
collective store upload -store <store_id> -file plan.pdf   # goes INTO your bucket
collective store items  -store <store_id>                  # listed live FROM your bucket
```

## Package a store with a skill (ADR-0085)

Skill editor, Resources tab with packaged stores, references and scripts.

![Skill editor, Resources tab with packaged stores, references and scripts](images/store-spine-skill-res.png)

Binding a store to a **conversation** or **project** shares it with that context's parties. Binding a store
to one of **your own skills** does something different: it **packages** with the skill. The store's items
become that skill's reference material and **travel in every `ynh` bundle that carries the skill**, under
`references/` — exactly the way a hand-authored [agentskills.io](https://agentskills.io) skill carries its
reference docs. This is what makes a Collective skill *materially equal* to a full agentskills.io skill: a
body **and** real references. (Agents are single-file orchestrators that *include* skills; only skills carry
`references/ scripts/ assets/`, so packaging lives on the skill.)

Packaging is **curation, not sharing**. Only you (the skill's owner) see a skill's packaging set. You bind a
store so the *exported harness's* skill carries the material; the guard flows through the workspace you own.

On the **web**, open a skill you own → the **Contents** tab → **Packaged stores**: pick one of your stores by
name to package it with the skill, and unbind from the same panel. The **References & Assets** note points
here as the recommended way to fill `references/` (hand-authored files via git still work).

On the **CLI**, the `bind` verb has a `-skill` flag (resolved by **name**, no UUID):

```sh
collective store bind   -store <store_id> -skill "property-law"   # package this store with the skill
collective store bindings -store <store_id>                       # shows the binding
collective store unbind  -binding <binding_id>                    # remove the packaging
```

**In the bundle**, each packaged store's **files** land **flat** at `skills/<skill-name>/references/<filename>`
(streamed through the adapter at export time — native decrypts, s3/github fetch). The **store name never
appears in the path** — a skill body cites `./references/<filename>`, and renaming a store must not break that;
provenance lives in the binding record, not the path. If two stores packaged with one skill carry the same
filename, the export **fails loudly**, naming both stores and the file (rename one). Each store's **links**
merge into **one** `references/links.md`, sectioned by source store inside the file (links carry no bytes). The
export is **size-capped** (64 MiB across a skill's stores) and never ships partial: an unreachable backend fails
the bundle with an error naming the store. Unbind the store and its `references/` material disappears from the
next bundle.

## Make a store available to an agent at runtime (ADR-0082, runtime grain)

Binding a store to one of **your own agents** marks it **available to the agent at runtime** — not in the
bundle download. (Runtime consumption — an agent consulting the items mid-answer — is on the way.) Open an
agent you own → the **Skills** tab → **Runtime stores** to bind/unbind by name, or `collective store bind
-store <id> -agent "Property Advisor"`. It's owner-private curation, same as packaging.

## Visibility, exactly

| Who | Sees |
|-----|------|
| The **owner** (the store's workspace) | Everything — every store, item, and binding; full CRUD. |
| A **bound-context party** (the asker on a bound ask, a member of a bound project) | The bound stores' items and referenced items, read-only — list, open, and download. |
| The **skill's / agent's owner** (for a store packaged with a skill or bound to an agent) | The packaging/runtime set — owner-private; nobody else can enumerate it (curation, not sharing). |
| **Everyone else** | Nothing. The read **404s** (no Store section, no item) — existence is never confirmed. |

## Deleting never strands silently

Deleting an item reports how many **references** it removed (any conversation it was referenced into).
Deleting a store cascades its items and every binding it carried — the confirm dialog says so up front, so
a delete is never a silent severing of someone else's access.

## What's deferred (named, not built)

**Deliverables** (a referenced item + acceptance state on a consultancy — this closes the gap
[ADR-0072](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0072-unify-tasks-and-tickets.md)
left open), and **OneDrive** and **Google Drive** adapters (one OAuth each) slot in as future rungs — new
backends behind the same adapter seam, no change to this model. The **s3** backend already proved the write
half of that seam (the first external backend you can upload into), so a drive adapter is the next natural
step. iCloud Drive is recorded as **not viable** (no workable third-party API).

**Skill read-access** has landed as *curation + export* ([ADR-0085](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0085-store-skill-binding.md):
packaging a store carries its items into every bundle that ships the skill, flat under `references/`, above).
What's still deferred is **runtime retrieval** — an agent *consulting* the items **during** an answer (search /
inline-context injection). That's the D1/evals-era follow-up, and it's what the agent **runtime grain**
([ADR-0082](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0082-store-agent-binding-grounding-stores.md))
records the intent for. Until then, both the packaging set and the runtime set are owner-private.
