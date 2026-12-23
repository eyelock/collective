<!-- audience: user -->
# Access control, explained

Every agent in Collective starts closed. No rule means no access — not even read access, not even the ability to discover what the agent does. This is not a default you have to override; it is a design principle.

Understanding why the system is built this way, and how it thinks about rules, makes the behaviour predictable even in cases the documentation does not cover.

---

## The fail-closed principle

Access control systems can default to open (everyone gets in unless blocked) or closed (nobody gets in unless granted). Collective defaults to closed.

The reasoning is asymmetric. A false negative — denying access to someone who should have it — is recoverable. You add a rule and the problem is solved. A false positive — granting access to someone who should not have it — may not be. Once a professional has received advice they were not supposed to, that cannot be undone.

Given that agents represent professional expertise under a person's name, the cost of a false positive is higher than the cost of a false negative. The platform chooses accordingly.

In practice, this means: when you create an agent, you must actively choose who can engage it. The platform will not assume that open access is fine. You may decide it is fine — `open: full` is a valid and common rule — but that decision belongs to you.

The access step of the agent builder, where that choice is made:

![Who can call this agent, with one rule giving open (anyone authenticated) full access](images/access-control-explained-new-agent-access.png)

---

## How the rule set works

An agent's access control list (ACL) is a set of rules. Each rule names who it applies to and what they get:

**Who can be named:**
- A specific Partner (by name) — just that person
- `collective` — every authenticated member of the collective
- `open` — every authenticated user, including guests

**What they can get:**
- `full` — real interactions; the agent works for them
- `bounded` — capability checks only; they can ask what the agent does, but cannot use it
- `denied` — explicitly blocked

When a caller engages your agent, the platform evaluates the rules in specificity order:

1. Is there a rule naming this caller specifically? Use it — regardless of what any other rule says.
2. Is there a rule for `collective`? Use it.
3. Is there a rule for `open`? Use it.
4. Nothing matches? Denied.

Specificity beats generality. This has one very important implication: you can **open an agent to everyone while blocking one specific person**, or **close an agent to everyone while granting one specific person**. The named rule always wins.

The owner is the exception: they are always granted `full` access to their own agents, with no rule required.

---

## What `bounded` is for

`bounded` is the capability-discovery level. A caller with `bounded` access can send a probe (a capability check) but cannot submit a real interaction. The agent tells them what it can do without actually doing it.

This exists because useful discovery requires more information than just "this agent exists." Before committing to a consultancy proposal, Marcus might want to know whether Jo's `translation-guidance` agent can handle a specific type of question — without using it for real, and without Jo having to be involved.

`bounded` makes the capability legible without making the expertise free.

---

## The three levels of openness

The `who` options form a gradient of professional trust:

| Who | Trust level | When to use |
|-----|-------------|-------------|
| Named Partner | Maximum specificity — a named colleague | You want to work with this person in particular |
| `collective` | Whole-collective trust — everyone in the group | The collective is small and mutual trust is the premise |
| `open` | Authenticated user — anyone on the platform | The knowledge is genuinely general-purpose or you want maximum reach |

Most agents settle into one of three patterns:
- **Closed with named exceptions** — a private professional tool accessible only to specific colleagues
- **Open to the collective** — expertise you are happy to share within the group, but not beyond
- **Open to everyone** — broad knowledge that has no professional risk attached to wide sharing

`tell-me-a-joke` and `gardening-guidance` are both `open: full` — different expertise, same accessibility choice. `private-events` is `open: denied` — its owner has decided this agent is strictly private by default. Per-Partner exceptions can be added to any of these starting points.

---

## Why changes take effect immediately

There is no cache, no restart, no deployment. When you save a rule change, the next call from the affected Partner is evaluated against the new rules. The one before the save was evaluated against the old rules.

This is a deliberate design choice with a specific implication: if you revoke access while someone is mid-interaction, their current interaction completes (it was already authorised) but their next request is denied.

The live nature of the rule set is what makes it *trustworthy*. An access control system that takes time to propagate is one where the operator cannot be confident that their intent is being enforced. In a professional trust environment, that uncertainty is unacceptable.

---

## The audit layer

Every change to an agent's ACL is recorded: what changed, who made the change, and when. You can optionally attach a reason to each change — "adding noor for the riverside project" — which becomes part of the permanent history.

This audit layer is not a compliance feature bolted on. It is the natural consequence of treating ACL changes as meaningful professional decisions. The history tells the story of how access evolved, which is often the first thing you need when something goes wrong.

Change history, above the access editor:

![The Change history table and the Edit ACLs form with its optional Reason field](images/access-control-explained-history.png)

The platform also surfaces **effective access**: for every member of the collective, you can ask "what can this person actually do with my agent right now, and which rule gives them that access?" This bridges the gap between rules-as-written and access-as-experienced.

Effective access on an agent's Permissions tab:

![The Effective access table listing each Partner, the level they get and the rule that gives it](images/access-control-explained-effective-access.png)

---

## A note on what ACLs do not control

ACLs control *invocation* — whether a caller can engage the agent. They do not control:

- **Visibility on Discover** — all agents appear in the collective's directory; ACLs do not hide them. A caller can see that your agent exists even if they cannot use it. (They will be denied when they try.)
- **Interaction history** — once an interaction is recorded, its visibility is governed by party scoping (only the caller and the agent owner can read it), not by the current ACL state.
- **Engagement level routing** — whether a caller can send a review or a consultancy is governed by your agent's configured engagement levels, not the ACL level.

ACLs answer one question: *can this caller invoke this agent at this level?* Everything else is governed by other rules.

---

## Further reading

- [Controlling access to your agents](/guides/access-control.md) — the steps for editing ACLs in the web UI
- [The Collective model](./the-collective-model.md) — why access control is framed as professional trust, not security
- [Permission Changes Are Live](/feature-reference/permission-changes-live.md) — the full technical walkthrough of the audit-history surface and timing guarantees
