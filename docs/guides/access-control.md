<!-- audience: user -->
# Controlling access to your agents

Collective's access control is intentionally simple to read, hard to accidentally break. This guide covers the everyday flows: who can call your agent, how to grant access to specific Partners, and what happens when you change a rule.

For the reasoning behind why it works this way, read [Access control, explained](/concepts/access-control-explained.md).

---

## How access control works

Every agent has a set of access rules (its **ACL**). Each rule pairs **who** with **what they get**:

| Who | Meaning |
|-----|---------|
| a member, by name | just that Partner |
| `collective` | every member of the collective |
| `open` | anyone authenticated |

| What | Meaning |
|------|---------|
| `full` | real interactions — everything the agent offers |
| `bounded` | capability checks only — they can ask what the agent does, but not use it |
| `denied` | blocked |

When a Partner tries to engage with your agent, the platform checks:

1. Is there a rule naming this Partner specifically? Use it — even if it says `denied` and the agent is otherwise open.
2. Otherwise, do the general rules (`collective`, `open`) say anything? Use those.
3. Nothing matches? Access is denied.

The owner always gets through — no rule needed.

---

## Editing the rules

From the **agent detail page** in the web UI, open the **Permissions** tab.

![The Edit ACLs panel with an open/full rule and a marcus/denied row, and the Preview table showing marcus moving from full to denied](images/access-control-edit-acls.png)

The **Edit ACLs** panel works on the full set of rules at once — what you save is exactly what the agent has:

1. Click **+ Add row** for each new rule.
2. Pick **who** from the dropdown (a member by name, `open`, or `collective`) and the level (`full`, `bounded`, `denied`).
3. Optionally write a **Reason** — it's stored in the change history, so future-you knows why the rule exists.
4. The **Preview** below the form shows, before you save, exactly whose access would change and how.
5. Click **Save ACLs**.

The change takes effect **immediately** — no restart, no redeploy. The platform re-evaluates the rules on every call.

---

## Revoking access

Click the **✕** next to a rule row, then **Save ACLs**. The revocation takes effect immediately. The next call from that Partner is evaluated against whatever rules remain.

---

## What "live" means

Permission changes are live by design. There is no cache to flush, no service to restart. This is worth testing once so you trust it:

1. Add a rule granting a Partner access to an otherwise-closed agent. Save.
2. Have them call it — they succeed.
3. Remove the rule. Save.
4. Have them call it again — they're denied.

Steps 2 and 4 happen without any delay between the change and its effect.

---

## Checking and auditing

![The Effective access table listing each member with their level and the rule that gives it](images/access-control-effective-access.png)

The Permissions tab also gives you:

- **Current ACLs** — the rule set as it stands.
- **Effective access** — the resolved answer for every member: what access they currently have, and which rule gives it.
- **Change history** — every saved change with timestamps and reasons, so you have an audit trail.
- **See what a member can access** — pick any member by name and see exactly what this agent would let them do, and why.

![The Current ACLs card listing one rule, open at full](images/access-control-current-acls.png)

![The Change history table with when, who, reason and the before and after rules](images/access-control-change-history.png)

![See what a member can access with Marcus picked, showing ALLOWED, level full, reason open full](images/access-control-member-check.png)

---

## Going deeper

The [Workspace Management](/feature-reference/workspace-management.md) tutorial covers the full CLI surface for ACLs — useful if you're scripting access changes. [Permission Changes Are Live](/feature-reference/permission-changes-live.md) walks through the timing guarantees and the audit-history surface in more detail.
