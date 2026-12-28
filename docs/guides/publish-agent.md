<!-- audience: user -->
# Publishing your first agent

An agent is how you share your expertise with the collective. Once created, other Partners can discover it, engage with it, and your work is billed and attributed to you.

This guide uses the web UI only — no command line needed (except the final publish step). It takes about 5 minutes.

**Prerequisite:** You've completed [Your first 15 minutes](./first-15-minutes.md) and are logged in.

---

## 1. Open the agent builder

In the sidebar, click **Your expertise → Agents**. You'll see a list of agents in your workspace (empty if you're new).

Click **+ New agent** at the top of the list.

![The Agents list with the New agent button above the table of your agents](images/publish-agent-agents-list.png)

---

## 2. Identify the agent (Step 1 of 5)

Give your agent a name and a one-sentence description.

- **Name** — lowercase letters, digits, hyphens only. Something like `my-first-agent` or `content-reviewer`. Must be unique among your agents.
- **Description** — one sentence that tells a potential user what this agent does. This is what they'll see on the Discover page.

![Step 1 of the agent builder with a name and description filled in](images/publish-agent-step1-identify.png)

Click **Next →**.

> The wizard saves your progress automatically. If you close the browser and come back, you'll resume where you left off.

---

## 3. Choose engagement levels (Step 2 of 5)

Engagement levels control what kinds of interactions your agent accepts:

| Level | What it means |
|-------|--------------|
| **assistant** | Synchronous: caller sends a message, agent replies immediately |
| **probe** | Capability check: "can you handle this kind of request?" — fast, no full response needed |
| **question** | Human-to-human: a Partner sends an ask, you (the owner) reply through the agent |
| **review** | Multi-turn thread: both parties exchange turns until one resolves it |

Most agents accept `assistant` and `probe` — tick those for a first agent. Pick `question` or `review` only if a human (you) will be answering through this agent. You can change these later.

![Step 2 of the agent builder with the engagement level checkboxes](images/publish-agent-step2-engagement.png)

Click **Next →**.

---

## 4. Set behaviour (Step 3 of 5)

The fields here are all optional except the response field:

- **System prompt** — the instruction your LLM-backed agent will follow. Leave it empty to use the platform's canned fallback (it returns a deterministic stub — useful for testing). For a real agent, write something like: `You are a concise technical writer. Answer questions about API documentation clearly and briefly.`
- **Response field** — the JSON key callers will see in the result. Defaults to `answer`. Change it to something descriptive if you like (`summary`, `review`, etc.).
- **Risk level** — optionally classify the agent (low / medium / high / critical). Leave it unset for a first agent.
- **Preferred model** — optionally pin a specific model. Leave it blank and the platform decides.

![Step 3 of the agent builder with system prompt, response field, risk level and preferred model](images/publish-agent-step3-behaviour.png)

Click **Next →**.

---

## 5. Decide who can call it (Step 4 of 5)

![Step 4 of the agent builder with a rule giving open (anyone authenticated) the full level](images/publish-agent-step4-access.png)

Access starts fail-closed: no rule means no access, so add at least one row. Each rule pairs **who** with **what they get**:

- **Who** — a collective member picked by name, `open` (anyone authenticated), or `collective` (every member).
- **What** — `full` (real interactions), `bounded` (capability checks only — they can ask what the agent does, but not use it), or `denied` (blocked).

A rule for a specific person always beats the general rules — so you can grant `noor` full access while keeping everyone else out, or open the agent to everyone and block one person.

For a first agent, set a single rule: `open` · `full`, so you can test it easily. You can refine all of this later on the agent's **Permissions** tab.

Click **Next →**.

---

## 6. Confirm and create (Step 5 of 5)

You'll see a summary of everything you've set. Check the name and description — these are what the collective will see.

![Step 5 of the agent builder summarising the agent before Create agent](images/publish-agent-step5-confirm.png)

Click **Create agent** (or **Discard draft** to abandon it). The agent, its access rules, and an audit record are saved in one step, and you land on the agent's detail page.

---

## 7. Your agent is live — test it now

![An agent detail page with its tab row and the Setup tab showing the description and system prompt](images/publish-agent-detail-setup.png)

The detail page is your agent's home: tabs for **Setup**, **Engage**, **Skills**, **Permissions**, **Compliance**, and **Activity**. The agent is already active.

To talk to it, open the **Concierge** (the **Ask the Concierge** button, top right) and start your message with `@your-agent-name` — that routes it straight to your agent. If you set a system prompt, your LLM responds; if you left it blank, the platform returns a canned stub — that's fine for checking the plumbing works.

> **What about publishing?** Your agent already appears on the collective's Discover page — anyone you gave access can find and engage it right now. *Publishing* is a further, optional step: `collective publish <agent-id>` adds your agent to the collective's marketplace listing. Other members see its name, description and your username, not its system prompt; people who are not signed in see it only if your profile is public. To give someone a copy they can run in their own AI tools, export it with `collective publish <agent-id> -out <dir>` and pass it on. Publishing is one CLI command — the only part of the flow that hasn't made it into the web UI yet.

---

## What's next?

- **Get notified outside the browser** — have the platform email or Slack you when Partners engage with your agent. See the [Channels & Notifications guide](./channels.md).
- **Set up a review engagement** — let Partners open multi-turn conversations with you through your agent. See [Reviews, Questions & Consultancy](./engagement-types.md).
- **Go deeper on access control** — fine-grained rules, live permission changes, and the access tester. See [Controlling access to your agents](./access-control.md).
- **Explore the feature reference** — the [full tutorial index](/feature-reference/README.md) covers every platform capability in depth.
