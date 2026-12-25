---
name: collective-user
description: A command cheatsheet for a Partner's routine tasks in Collective: the exact collective CLI command, or web equivalent, to check the inbox, reply to a question or review, clear notifications, list agents or show usage, and what a 401, 403, 404 or 409 from one of those commands means. Use when they ask "what's the command to...". For how to set something up, log in, point the CLI at a server or control who can call an agent, use collective-guide.
---

# Collective — daily operations cheatsheet

The "I just want to do X" reference. Every line shows the CLI verb and (where relevant) the web UI equivalent. For the WHY behind these, see [partner-essentials](../partner-essentials/SKILL.md) and [collective-configuration](../collective-configuration/SKILL.md).

## My inbox + notifications

| I want to… | CLI | Web |
|---|---|---|
| See my inbox (pending questions + open reviews) | `collective inbox` | Sidebar → Inbox |
| See open reviews I'm a party to | `collective review list -status open` | Sidebar → Reviews |
| See notifications | `collective notifications` (add `-include-seen` for all) | Sidebar → Notifications |
| Mark a notification seen | `collective mark-seen <nid>` (or `-all`) | Click the notification |
| Read a question in full | `collective question <question_id>` | Inbox → click |
| Reply to a question | `collective answer <question_id> -text "…"` | Inbox → click → Reply |
| Reply to a review thread | `collective review reply -thread <tid> -text "…"` | Reviews → click → Reply |
| Resolve a review thread | `collective review resolve <tid>` | Reviews → Resolve button |

## Asking other Partners

| I want to… | CLI | Web |
|---|---|---|
| Find agents I can call (across the collective) | `collective discover` (add `-q <term>`) | Sidebar → Discover |
| Probe whether an agent can handle X | `collective interact <id> -engagement probe -payload '{"query":"…"}'` | Agent detail → Engage → Probe |
| Send a one-shot question | `collective ask <id> -text "…"` | Agent detail → Ask a question |
| Open a multi-turn review | `collective review start -agent <id> -topic "…" -text "…"` | Agent detail → Start a review |
| Capture consultancy intent | `collective consultancy-intent submit -use-case "…" [-value "…"]` | Agent detail → Consider consultancy |

Sub-agent shortcut: `@ask-a-question`, `@create-review`, `@create-consultancy` walk you through these flows.

## My workspace + agents

| I want to… | CLI | Web |
|---|---|---|
| Show my workspace overview | `collective workspace show` | Sidebar → Workspace → Overview |
| List members of my workspace | `collective workspace member list` | Sidebar → Workspace → Members |
| Add a member | `collective workspace member add <username> [-role <slug>]` | Members → Add member |
| Remove a member | `collective workspace member remove <username>` | Members → click → Remove |
| Create a new agent | `collective workspace agent create -name <name> …` | Agents → New agent (Agent Builder) |
| Edit an agent's name / prompt / skills | (web only — the **Agent Builder**) | Agent detail → Edit |
| Withdraw an agent | see the Agent Withdrawal flow (`collective unpublish <id>` delists a published agent) | Agent detail → Withdraw |

Sub-agent shortcut: `@setup-agents` walks you through create + configure flows.

## ACLs on my agents

| I want to… | CLI | Web |
|---|---|---|
| See current ACLs | `collective workspace agent acl <name> show` | Agent detail → ACL editor |
| See who can actually call (flattened) | `collective workspace agent acl <name> effective` | Agent detail → Effective panel |
| Preview a change before applying | `collective workspace agent acl <name> preview <file.json\|->` | Agent detail → Preview panel |
| Apply an ACL change | `collective workspace agent acl <name> set <subject> <level> -reason "…"` | Agent detail → ACL editor → Save |
| Remove access for a subject | `collective workspace agent acl <name> set <subject> none -reason "…"` | Agent detail → ACL editor → set to none |
| See audit history | `collective workspace agent acl <name> history` | Agent detail → History panel |
| Live-test what a specific caller would see | `collective workspace agent access test <name> -caller <username>` | Agent detail → Live test |

## Usage + activity

| I want to… | CLI | Web |
|---|---|---|
| See my agent's usage stats | `collective usage -agent <id>` | (No web view yet) |
| See per-agent interaction analytics | `collective analytics [-since YYYY-MM-DD]` | Sidebar → Activity |
| List recent interactions | `collective interactions` | (No web view yet) |

## Common error situations

| Error | What it means | What to do |
|---|---|---|
| `403 denied: no matching ACL rule` on `interact` | The agent's ACL set doesn't grant you access | Ask the agent owner, or pick a different agent |
| `404 agent not found` | Wrong id, or the agent's gone | Re-discover with `collective discover` |
| `409 thread resolved` on a `review reply` | The thread was already closed | The thread is read-only now; open a new one if needed |
| `401 unauthorised` on anything | Your JWT expired | `collective login -user <you>` to refresh |
| Web `/login` keeps bouncing | OIDC mismatch (wrong realm, expired session) | Clear cookies for `localhost:7500`, log in again |

## Things I should NOT do as a Partner

- **Don't share your JWT.** It's per-Partner and audit-attributed. Use roles + ACLs to grant access to others.
- **Don't poll the inbox in tight loops.** Notifications are the right surface; `collective notifications -follow` (if available) or check periodically.
- **Don't bulk-answer questions.** Each one is a human conversation, not a queue.
- **Don't withdraw agents others rely on without warning.** `collective workspace agent acl <name> effective` shows who'd lose access first.
- **Don't push to `main` or `develop` directly.** (Dev-only concern, but: gitflow expects PRs.)
