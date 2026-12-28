# ADR-0191 — Publishing lists an agent; its prompt stays with its editors

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2026-12-26
**Supersedes:** ADR-0025 **in part** — the prompt in every exported bundle, and the ACL bridge (Decision, point 2). Building on ynh, the export and the marketplace endpoint stand.
**Builds on:** ADR-0068 (profile visibility), ADR-0095 (hidden agents)

---

## Context

ADR-0025 made a published agent discoverable through a marketplace listing and gave it a bundle
holding its prompt and its access contract. It did not say which callers receive which part.

Everywhere else the platform has settled this. An agent's prompt goes only to members who can edit
the agent; being allowed to ask it is not enough. A Partner appears to people outside the collective
only after setting their profile to public (ADR-0068). The published reads should follow the same two
rules.

## Decision

**Publishing makes an agent findable. It does not hand over how the agent works.**

1. **The prompt goes only to members who can edit the agent**: its owner, a member holding
   `agent:edit` on its workspace, or, for a collective-owned agent, `agent:manage_collective`. For
   everyone else the bundle has no `system_prompt` key, rather than an empty one.
2. **Everyone else who may see the agent gets its listing details**: name, description, owner's
   username, publish date and link, and in the bundle the agent's id, type and response field.
3. **Without sign-in, only agents whose owner's profile is `public` exist.** Others are missing from
   the listings, and their bundle answers the same 404 as an agent that was never published.
   Signed-in members see every published agent, whatever the owner's profile.
4. **Hidden agents and agents of deactivated owners are not listed to anyone.** Their bundle answers
   404 except to members who can edit the agent.
5. **The access contract leaves the bundle, for every caller.** ynh does not read it, the live
   collective decides access on every call, and editors can read it in Collective.

| Caller | Listings | Bundle |
|---|---|---|
| Not signed in, owner's profile public | listed | details |
| Not signed in, any other profile | not listed | 404 |
| Signed in, cannot edit the agent | listed | details |
| Signed in, can edit the agent | listed | details and prompt |

The surfaces this covers are `GET /v1/marketplace.json`, `GET /v1/partners/{username}/marketplace.json`,
`GET /v1/agents/{id}/bundle`, and the CLI's `publish -out`, `marketplace` and `bundle verify`.

## Consequences

- One rule for the prompt on every route, and one setting (the profile) for what outsiders see.
- Another member can no longer build a working copy of an agent from its bundle. The owner exports it
  with `collective publish -out` and passes it on, which is a deliberate act.
- Profiles start as `collective`, so a published agent is not listed outside the collective until its
  owner chooses a public profile.
- The bundle depends on the caller. The CLI signs in to fetch it, and the signature covers the
  response that caller received.
- An exported bundle no longer records who may call the agent. A tool that needs to know asks the
  source collective.

## Alternatives considered

- **Require sign-in for all three reads.** Ends discovery from outside the collective, which ADR-0025
  set out to provide.
- **Give the prompt to anyone allowed to ask the agent.** Contradicts the rule the other agent reads
  follow, and turns open access into a readable prompt.
- **Let owners opt each agent in to sharing its prompt.** A new setting to explain and maintain, for
  something `publish -out` already allows.
- **Keep the access contract for editors.** The member ids would leave the platform whenever the
  export is passed on, and nothing reads them.
