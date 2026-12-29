<!-- audience: user -->
# Connecting GitHub

One GitHub account can back three different things in the Collective, each with
its own integration type:

| Type | What it does | Spine |
|---|---|---|
| **GitHub Discussions** | a forum or discussion mirrors into a repository's Discussions | Discuss |
| **GitHub Issues** | a task mirrors into a repository's Issues (status + comments flow both ways) | Tasks |
| **GitHub repo (Store)** | a Store serves reference files straight from a repository you own | Store |

All three authenticate with a **personal access token (PAT)**. Register each
type you need as its own integration (**Spines → Credentials**, or **Collective admin → Spines** for a collective-owned one — see
[Connecting your external systems](/guides/integrations.md)).

## 1. Create the token

GitHub → Settings → Developer settings → Personal access tokens.

**Fine-grained token (recommended)** — scope it to just the repositories
you'll connect, with these permissions:

| You're setting up | Repository permissions needed |
|---|---|
| GitHub Discussions | **Discussions: Read and write**, Metadata: Read |
| GitHub Issues | **Issues: Read and write**, Metadata: Read |
| GitHub repo (Store) | **Contents: Read**, Metadata: Read |

**Classic token** — the single `repo` scope covers all three (it is broad;
prefer fine-grained). For public repositories only, `public_repo` suffices for
Issues and read-only Stores.

> The platform never writes to a Store-backing repository — repo-backed Stores
> are read/reference only. Issues and Discussions are written to, by design.

## 2. Register it in the Collective

**Spines → Credentials → Add a credential**:

- **Type**: the one you're setting up (register separately per type — they can
  share the same PAT value).
- **Display name**: how it'll appear in pickers, e.g. *"My GitHub"*.
- **Token**: the PAT.
- **Organization or user** (Discussions/Issues): the account that owns the
  repositories, so repo pickers list the right ones.

![The Add a credential form with type GitHub: token, organization, webhook secret and the spines it can be used for](images/github-setup-add-credential.png)

## 3. Connect and verify

- **Discussions**: open one of your forums → **Spines** tab → pick the credential →
  the container is `owner/repo#<category>` — type `owner/repo` and the picker
  enumerates that repository's discussion categories live (your first proof
  the token works). Bind, post a message in the forum, and watch it appear as
  a comment in the GitHub Discussion.
- **Issues**: open a task → external bindings → pick the integration → the
  repo picker lists repositories visible to your token. Bind to
  `owner/repo/<issue-number>`, comment on the task, and the comment lands on
  the issue.
- **Store**: **Spines → Store** tab → **Create a store** → *GitHub repo* backend → pick the credential
  and type the `owner/repo` to serve from. Opening the store lists the
  repository's files — fetched live with your token, nothing copied.

![The Create a store form with the GitHub repo backend selected and no credential added yet](images/github-setup-new-store.png)

![A forum Spines tab before any credential exists, linking to Spines, Credentials](images/github-setup-forum-spines.png)

If a picker stays empty or errors, the token is missing a permission above —
fix the PAT's repository access and try again; there's no need to re-register.

## Inbound (replies coming back)

Mirroring **out** needs no public URL. For GitHub events flowing **back in**
(issue comments, discussion replies), add a **repository webhook** that POSTs to
your gateway. Store the matching secret on **the instance your binding uses**, or
on a collective-owned one (ADR-0093). A collective-owned instance's secret reaches
any binding of its type. A personal instance's secret reaches only the bindings
recorded against that instance, and shows only your own handle as you; other
senders appear as external authors. A handle shows as its member only once
[proven](/guides/channels.md#prove-it); for GitHub the proof is a comment that
this webhook delivers, so the instance needs the secret and the comment events.

Repo → Settings → Webhooks → **Add webhook**:

- **Payload URL** — the gateway's inbound endpoint for the type, with your
  collective slug:

  ```
  <gateway public URL>/v1/inbound/github-issues/events?collective_id=<your collective slug>
  ```

  and the Discussions twin:

  ```
  <gateway public URL>/v1/inbound/github-discussions/events?collective_id=<your collective slug>
  ```

  Build it from your gateway's public address and your collective slug, as shown.
- **Content type** — must be `application/json`. GitHub's default
  (`application/x-www-form-urlencoded`) is **not** parsed and deliveries will
  fail.
- **Secret** — the same value you stored as the integration's **Webhook secret**
  (the field on the add form).
- **Which events** — choose **"Let me select individual events"**:
  - GitHub Issues → **Issues** + **Issue comments**
  - GitHub Discussions → **Discussions** + **Discussion comments**
  - GitHub repo (Store) → **none today** — store reads go live through the
    PAT every time an item is opened or downloaded (the platform never keeps
    a copy, ADR-0079), so there is no cached content to keep fresh and
    nothing consumes change events yet. The token + owner is the complete
    setup, so it needs no webhook. When
    store-change awareness lands (notify owners / refresh agent grounding
    when repo content changes), a push webhook will plug in here.
- For the Discussions type, the repository must have **Discussions enabled**
  (repo Settings → General → Features).

> GitHub's initial **`ping`** delivery gets a `200` (unknown events are no-ops),
> so the webhook shows green immediately — that only proves the URL is reachable.
> The real proof is a **comment landing in a bound task or forum**. Use the
> webhook's **Recent Deliveries** panel to debug: it shows our response code for
> each delivery and has a **Redeliver** button to replay one.

