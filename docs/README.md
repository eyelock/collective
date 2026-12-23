<!-- audience: user -->
# Collective

A platform for trusted groups to pool their professional expertise — amplified by AI agents, governed by per-consumer access policies, and metered from day one.

## Where to start

**New to Collective?** Work through the [Tutorials](tutorial/README.md) in order. You will be logged in, have published an agent, and had a real conversation in under 30 minutes.

**Want to understand the model?** The [Concepts](concepts/the-collective-model.md) section explains the cooperative model, how agents work, and the thinking behind access control.

**Need to do something specific?** The [Guides](guides/access-control.md) cover tasks like connecting integrations, managing compliance, and controlling access.

**Building or integrating?** The [API & Contracts](protocol/api.md) section has every HTTP endpoint, event payload, and MCP tool. The [Feature Reference](feature-reference/README.md) has developer walkthroughs paired with E2E test scripts.

**Deploying or operating?** Start with the [Runbooks](runbooks/README.md).

## Setting up the codebase

Covered in the [project README on GitHub](https://github.com/eyelock/collective/blob/main/README.md). The docs here describe the *platform* — what it does, how to use it, and the contracts between its parts.

## Writing docs

Every `.md` file must declare its audience on line 1:

```
<!-- audience: user -->       # production Partners — served by /help
<!-- audience: operator -->   # platform admins — full docsify only
<!-- audience: contributor --> # developers — full docsify only
```

The `/help` embed serves only `audience: user` pages. Missing or wrong tags are blocked at runtime and caught by `TestHelpAudienceTagsCoverage` in CI. Split pages that mix audiences rather than stripping content — see `guides/email-setup.md` (operator) + `runbooks/dev/email-dev.md` (contributor) as the canonical example. Full standards in the `collective-docs` skill.
