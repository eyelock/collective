<!-- audience: user -->
# Connecting your external systems

The Collective talks to the tools you already use — Slack, GitHub, JIRA, your
own object storage — through **integrations**. This guide explains the model:
what an integration is, who owns one, and which one a forum, task, or store may
depend on. The per-system setup details live in their own guides:

- [Setting up a Slack app](/guides/slack-app-setup.md)
- [Connecting GitHub](/guides/github-setup.md) — Discussions, Issues, and repo-backed Stores
- [Connecting an S3 bucket](/guides/s3-store-setup.md)
- [Connecting JIRA](/guides/jira-setup.md)

## Integrations are named instances

An integration is one named credential for one external system — *"Acme Corp
Slack"*, *"My personal GitHub"*. You can register several of the same type
(two Slack workspaces, two GitHub accounts); each is its own instance, picked
by name wherever you connect something to the outside world. Credentials are
encrypted at rest and never shown again after you save them.

## Two owners: yours, or the collective's

| | **Your integrations** | **Collective integrations** |
|---|---|---|
| Where | Workspace settings → Integrations | Admin console → Integrations |
| Owned by | you — only you see and manage them | the collective itself — admins manage them |
| Used for | connecting **your own** forums, tasks, and stores | anything, anywhere — they outlive any one member |
| Who can register | every Partner | collective admins |

Both pages use the same form: pick a type, give it a name, paste the
credentials it asks for.

![The Add a credential form on the Spines, Credentials tab, filled in for Slack](images/slack-app-setup-add-credential.png)

![Admin console, Spines, Credentials: a collective email credential with its Validate, Set as sender, Manage and Remove buttons](images/integrations-admin-collective.png)

## Which integration may back a binding?

A forum (or task) binding should never depend on credentials its owner can't
see or control — otherwise your forum breaks the day someone else removes
their token. So the platform enforces a simple rule:

- **On something you own**, you can attach **your own** integrations.
- **Collective-owned** integrations are attached by a **collective admin** —
  on any member's forum. Personal integrations never bind another member's
  forum. The picker only offers what's allowed; for admins, collective
  instances are labelled `· collective`.

This is also the path for members who don't want to set up external systems
themselves: an admin registers the integration once at collective level and
connects it on their behalf.

## Verifying an integration works

- **Collective instances** have a **Test** button right in the admin table — it
  makes one live call with the stored credentials and tells you the verdict in
  plain words ("Connected — found 6 containers." / "Token rejected: …").
- **Your own instances** have the same **Test** button on Workspace settings →
  Integrations — and prove themselves at first use anyway: the channel/repo
  picker in a binding form lists live data fetched with your credentials.

![Your own credential list with the Validate, Manage and Remove buttons](images/channels-credential.png)

## Removing an integration

Removing an integration stops every binding that used it — the platform warns
you before it does. Prefer replacing credentials (remove + re-add under the
same name) over leaving dead tokens registered.
