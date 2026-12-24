---
name: collective-guide
description: The front door for people using Collective, the platform where a trusted group shares professional expertise through AI agents. Use it for "how do I" questions: installing and logging in to the collective CLI, pointing it at a hosted server, finding a member's agent and asking it something, publishing an agent, controlling who can call it, connecting Slack, GitHub, Jira or email, bringing your own model key, using it from MCP, sharing a skill, offboarding a member, consent and deletion, and finding the right docs page, plugin or skill. For a command cheatsheet on routine tasks use collective-user. Not for developing Collective's own code, releases or LLM model catalogue: that is collective-dev.
---

# Use Collective

Collective lets a group of people who trust each other put their expertise to work
for one another. Each Partner publishes agents that answer in their name. An agent
starts closed, and its owner decides who can call it. People use it through the web
app or the `collective` CLI.

This skill is for people **using** a collective. It sends you to the right source.

## Run first

```bash
collective help       # every command, on stderr
collective whoami     # who the cached login is, or "not logged in"
```

There is no `doctor` or `status` command. A command that takes flags of its own
prints them with `-h`, for example `collective discover -h`. Command groups such
as `workspace` and `review` do not: use `collective help` for them.

If `collective` is not found, it is built from a checkout of
https://github.com/eyelock/collective with `make install-cli`, which installs it
to `~/.collective/bin/`. Someone without the CLI can do the work in the web app.

## Where the answer is

Order of truth: the CLI's own help, then the published docs. Open the page before
you answer from it. Every path below is under `https://eyelock.github.io/collective/`
as raw Markdown.

| They want to | Read | Start with |
|---|---|---|
| Get oriented | `guides/first-15-minutes.md`, `concepts/the-collective-model.md` | |
| Find an agent and ask it something | `tutorial/your-first-session.md` | `collective discover`, `collective ask` |
| Choose between a question, a review and a consultancy | `guides/engagement-types.md` | `collective review`, `collective consultancy-intent` |
| See what is waiting for them | `guides/finding-your-way.md`, `guides/channels.md` | `collective inbox`, `collective notifications` |
| Publish an agent | `guides/publish-agent.md` | the web app's agent builder |
| Control who can call an agent | `guides/access-control.md`, `concepts/access-control-explained.md` | `collective workspace agent acl` |
| Write, grade or share a skill | `guides/editing-skills.md`, `guides/skills-ide.md`, `guides/skill-marketplace.md` | `collective plugin skill` |
| Connect Slack, GitHub, Jira, S3 or email | `guides/integrations.md` | `collective channels` |
| Choose a model or bring their own key | `guides/model-and-byok-setup.md` | |
| Handle consent, deletion or a member leaving | `guides/compliance.md`, `guides/member-offboarding.md` | |
| Use it from an MCP client | `protocol/mcp-tools.md` | |
| Anything else | `_sidebar.md` is the page list | |

For a person, give the browser form: `https://eyelock.github.io/collective/#/guides/access-control`.

## Deeper help from the other skills

The `collective-guide` plugin carries more than this skill. Hand a job to the one
that owns it instead of working the steps out here. Someone who picked only this
skill does not have them: use the table above.

| Job | Skill |
|---|---|
| Day-to-day CLI commands and their web equivalents | `collective-user` |
| A primer for a new Partner | `partner-essentials` |
| A tour, tutorial by tutorial | `collective-explorer` |
| Deciding how to set up a workspace, agents and access | `collective-configuration` |
| Writing skills and a persona for an agent | `agent-builder` |
| Why the platform works the way it does | `collective-concepts` |
| Reporting a fault or giving feedback | `report-a-problem` |

Sub-agents walk through asking, answering, reviews, consultancy and workspace
setup (`ask-a-question`, `answer-a-question`, `create-review`,
`create-consultancy`, `audit-setup`, `setup-agents`, `setup-skills`). Starter
agents and the `collectives-*` skills are there to try or to copy.

## Known traps

- `collective login` does not open a browser. It sends a username and password, and
  defaults to the local demo account `kai` with password `dev`. On a real
  installation pass `-user` and `-password`. Let the person run it themselves: do
  not ask them to paste a password into the chat.
- Every service URL defaults to `localhost`. For a hosted collective, set
  `KEYCLOAK_URL`, `REALM`, `CLIENT_ID`, `CONCIERGE_URL`, `REGISTRY_URL`,
  `GATEWAY_URL` and `METER_URL`. Ask the collective's admin for the values.
- The login token is cached under `~/.collective`. `COLLECTIVE_CONFIG_DIR` moves it.
- `consultancy` is not a level for `collective interact`, although its help lists
  it. Use `collective consultancy-intent submit`.
- A command that changes access, members or published agents affects other people.
  Say what it will do, and get a yes, before running it.
- Seeing another member's data, or access that looks wrong, is urgent. Tell the
  collective's admin directly. Do not open a public issue.
- A platform bug goes to https://github.com/eyelock/collective/issues. A wrong
  answer from someone's agent goes to that agent's owner.
