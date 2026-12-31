<!-- audience: user -->
# Connecting JIRA

A task in the Collective can mirror into a JIRA issue — comments flow out, and
closing the task transitions the issue. The integration targets one **JIRA
Cloud site** (`https://yourteam.atlassian.net`).

## Quick start: an API token

The simplest way to connect a site you have access to:

1. Go to **id.atlassian.com → Security → API tokens → Create API token**.
   Choose that button, not **Create API token with scopes**: Atlassian
   [takes a token with scopes at a different address](https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/),
   which the Collective does not call. A token expires after at most a year, so
   note when yours does and enter the new one then.
2. Register it under **Spines → Credentials → Add a credential**, with the type **Jira**:
   - **Display name** — e.g. *"Acme JIRA"*.
   - **Atlassian site URL** — `https://yourteam.atlassian.net`.
   - **Account email** — the email of the Atlassian account you made the token
     with. Jira signs the token in together with it.
   - **API token** — the token you just created.

![The Add a credential form with type Jira: Atlassian site URL, account email, API token and webhook secret](images/jira-setup-add-credential.png)

> **Upgrading:** a Jira credential saved without an account email does not have
> one yet. Under **Spines → Credentials** it says so: open **Manage**, enter the
> email and save. The other fields can stay blank. An API token made with scopes
> needs replacing with one made without.

The token acts as you: it can do whatever your JIRA user can. The platform
needs to read projects and issues, create and update issues, manage their
comments, and run workflow transitions (in OAuth-scope terms:
`read:jira-work` + `write:jira-work`).

## Production alternative: an OAuth app

For a longer-lived connection that survives password changes, a site admin can
create an OAuth 2.0 app in the Atlassian developer console with the same two
scopes (plus offline access) and register the integration with the app's
client id, client secret, and a refresh token instead of an API token. The
platform refreshes access tokens automatically.

## Inbound (comments and status coming back)

Mirroring out needs no webhook. For JIRA events to flow back in, set a
**Webhook secret** on the integration (Generate, then Copy) and use the same
value as the secret of a JIRA webhook pointing at:

```
<gateway public URL>/v1/inbound/jira/events?collective_id=<your collective slug>
```

An unsigned delivery, or one for an integration with no secret, is refused with
`401`. A collective-owned integration reaches any JIRA binding; a personal one
reaches only the bindings recorded against it, and shows only your own JIRA
account as you (ADR-0093). Senders are matched by JIRA account id.

On the JIRA webhook, select the issue events (created, updated, deleted) and
the comment events (created, updated, deleted). A comment made, edited or
deleted on a bound issue then does the same on the task.

To have your JIRA comments show as yours, open **your profile → Integration
identities**, pick the JIRA integration and enter your Atlassian account id:
in JIRA, open your profile and copy the last part of the page address, after
`/people/`. Then [prove it](/guides/channels.md#prove-it): click **Prove it**
and post the line shown as a new comment on a JIRA issue the webhook covers.

> **Watch out:** it is not yet confirmed against a live site that this id is the
> one Jira sends with a comment. If the line does not prove your id, or your
> comments still show as external afterwards, check the id first.

## Connect and verify

Open a task → external bindings → pick your JIRA integration. The project
picker lists your site's projects live — that listing is your proof the
credentials work. Bind to a project, and the task mirrors as an issue
(`PROJ-123`); comment on the task and the comment appears on the issue;
close the task and the issue transitions to done.

If the picker is empty: check the site URL (it must be the
`*.atlassian.net` base, no trailing path), the account email (the one the token
was made with), that the token has not expired, and that your JIRA user can see
the projects you expect.
