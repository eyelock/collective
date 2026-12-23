---
name: collective-configuration
description: Helps a Partner work out how to configure Collective to match their needs. Covers workspace shape, agent boundaries, ACL strategies, role choices, engagement-level selection, and when each pattern fits. Load this when the Partner asks "how should I set this up" / "what's the right ACL for X" / "should I use questions or reviews here".
---

# Collective — configuration guide

Most Collective concepts have a "default safe" and "default useful" answer. Knowing when to deviate is the skill. This is a decision aid, not a tutorial — it doesn't walk you through commands, it helps you choose.

## Workspace shape

You get one workspace per Partner per collective (ADR-0017). Decisions inside it:

| Question | Default | When to deviate |
|---|---|---|
| Solo or shared? | Solo — just you | Add a co-admin if someone else needs to edit ACLs without owning the space |
| Public-listed or private? | Public-listed | Private if your agents are sensitive and you'd rather not advertise them |
| Display name | Your username | Set a friendlier name when other Partners need to recognise it ("Sam's Tools") |

Trap: don't add co-admins as a courtesy. Roles are real authority — every co-admin can grant/revoke ACLs on every agent in the workspace. Use viewer if the person just needs to see what's there.

## Agent boundaries

When should you make one big agent vs several small ones?

- **One agent per coherent capability.** `tell-me-a-joke` and `tell-me-a-secret` are separate because they have different ACLs and different audiences. `joke-and-secret` would force one ACL set to cover both.
- **Capabilities, not workflows.** "What's my schedule today" is one agent; "tell me about my day and what I should focus on" is a workflow that composes multiple agents.
- **Separate by audience, not by topic.** If Partners A+B should call X but only A should call Y, make X and Y two agents — even if topically related.

Rule of thumb: if you'd ever want two ACL sets for what you're considering, it's two agents.

## ACL strategies

Four patterns, in order of how often each fits:

### 1. Allowlist by Partner (most common)
- Use when: you know who you want to grant access to and the list is short / stable.
- Pattern: `partner:<username>:full` for each.
- Pro: explicit, easy to audit, easy to revoke.
- Con: doesn't scale beyond ~15 Partners.

### 2. Role-based
- Use when: the audience is "anyone who already has role X on workspace Y".
- Pattern: `role:workspace.co_admin:full` (or any defined role).
- Pro: scales; new members automatically get/lose access as roles change.
- Con: indirect — you have to trust whoever manages the role.

### 3. Open
- Use when: agent is genuinely public, anyone in the collective can call it.
- Pattern: `open:full` (or `open:probe` for capability-discoverable-but-not-callable).
- Pro: zero ongoing management.
- Con: easy to forget. Make explicit by adding a `-reason` like "intentionally open for collective-wide use".

### 4. Probe-only
- Use when: you want the agent to be DISCOVERABLE (others can ask "can you do X") but not actually CALLABLE.
- Pattern: any subject with level `probe` instead of `full`.
- Pro: signals "I have this capability, ask me first".
- Con: surprises Partners who try to call and get denied — pair with a clear description.

You can mix: `open:probe + partner:alice:full` means "anyone can probe, only Alice can actually call".

## Engagement-level selection

For each agent, also think about which engagement levels apply:

| Level | Configure when… | Notes |
|---|---|---|
| `assistant` (synchronous) | Agent has a canned response or LLM behind it | Default for "give me X" agents |
| `probe` | Capability discovery matters | Free; doesn't bill LLM tokens |
| `question` | You're a human who answers — agent is YOU, async | Fires `question_received` notification to owner |
| `review` | You expect back-and-forth on this agent's topic | Heavier; fires per-turn notifications |

You don't pick engagement level when configuring an agent — callers pick it per invocation. But your agent's nature should match what callers will reasonably try. A purely LLM-driven `tell-me-a-joke` doesn't make sense as a `question` (there's no human to ask).

## When to add a co-admin vs go solo

Add a co-admin **only** when:
- Another Partner needs to edit ACLs on your agents AND
- That Partner is trusted with the same audit visibility you have AND
- The relationship is durable (not one-off)

For one-off help, prefer: temporarily grant the helper specific Partner-level ACLs on the agents in question, then revoke after.

## When to escalate to consultancy intent

Don't reach for consultancy until both of:
- You've tried `question` or `review` and the shape isn't right (too async for `question`, too narrow for `review`)
- The engagement would span multiple sessions or need formal scoping

Capturing a consultancy **intent** doesn't auto-match — a consultant has to see it and propose terms. The full engagement flow (propose → accept/decline → resolve, with optional SLA) is live; `@create-consultancy` logs the initial intent and a consultant drives the proposal.

## Tutorial pointers

For the actual commands behind these patterns (Feature Reference — each has a runnable E2E twin):
- [Workspace management](../../../../../docs/feature-reference/workspace-management.md)
- [Permission changes are live](../../../../../docs/feature-reference/permission-changes-live.md)
- [Review engagement level](../../../../../docs/feature-reference/review-level.md)
- [The web UI](../../../../../docs/feature-reference/web-ui.md)

## ADRs worth knowing as a Partner

- [ADR-0014](../../../../../docs/architecture/adr/0014-multi-collective-tenant-isolation-in-code.md) — fail-closed ACLs; nothing defaults to open
- [ADR-0015](../../../../../docs/architecture/adr/0015-rbac-schema-permission-slugs-not-roles.md) — permissions are checked by slug, role labels are display-only
- [ADR-0019](../../../../../docs/architecture/adr/0019-acl-audit-snapshots-not-diffs.md) — every ACL change is captured as before/after JSONB
