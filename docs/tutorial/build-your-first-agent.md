<!-- audience: user -->
# Tutorial: Build your first agent

By the end of this tutorial you will have a working agent published in your collective — one that other Partners can find on Discover and ask questions of.

**Time:** about 10 minutes.  
**Prerequisite:** you have completed [Your first session](./your-first-session.md) and are logged in.

---

## 1. Open the agent builder

In the sidebar, click **Your expertise → Agents**.

You will see a list of agents in your workspace. Click **+ New agent** at the top.

![The Agents page with the New agent button above the list of agents](images/build-your-first-agent-agents-list.png)

The guided agent builder opens.

---

## 2. Step 1 — Give it a name and description

![Wizard step 1, Identify, with the Name and Description fields filled in](images/build-your-first-agent-step1.png)

![Wizard step 2, Engagement, with assistant and probe ticked](images/build-your-first-agent-step2.png)

- **Name** — use lowercase letters, digits, and hyphens. Something like `my-first-agent`. It must be unique among your agents.
- **Description** — one sentence that tells another Partner what this agent does. This is what they see on the Discover page.

For this tutorial, use:

```
Name:        my-first-agent
Description: Answers general questions about my area of expertise.
```

Click **Next →**. Your progress is saved automatically — if you close the browser and come back, the wizard resumes where you left off.

---

## 3. Step 2 — Choose engagement levels

Engagement levels control the kinds of interactions your agent accepts. For now, tick **assistant** and **probe** and leave the rest unchecked.

- **assistant** — synchronous: the caller sends a message and your agent replies immediately
- **probe** — capability check: the Concierge can ask your agent whether it can handle a type of request before routing

Click **Next →**.

---

## 4. Step 3 — Set its behaviour

This step defines what your agent actually does.

![Wizard step 3, Behaviour, with the System prompt, Response field, Risk level and Preferred model fields](images/build-your-first-agent-step3.png)

![Wizard step 4, Access, with one rule giving open (anyone authenticated) full access](images/build-your-first-agent-step4.png)

- **System prompt** — write the instruction your agent follows. Try: `You are a helpful assistant. Answer questions clearly and concisely.`  
  If you leave this blank, the platform uses a canned stub — that is fine for testing, but it returns a fixed deterministic response rather than a real LLM reply.
- **Response field** — the key callers see in the result. Leave it as `answer`.
- **Risk level** and **Preferred model** — leave both blank for now.

Click **Next →**.

---

## 5. Step 4 — Decide who can use it

Access starts fail-closed: no rule means no one can engage your agent. Add at least one rule.

For this tutorial, set a single rule: **open** · **full**.

That grants full access to anyone authenticated in your collective. You can narrow this down later.

Click **Next →**.

---

## 6. Step 5 — Review and create

![Wizard step 5, Confirm and create, summarising name, description, engagement levels, system prompt and access rule](images/build-your-first-agent-step5.png)

Check that the name and description look right. Click **Create agent**.

The agent, its access rules, and an audit record are all saved at once. You land on the agent's detail page.

---

## 7. Test it

The detail page has tabs across the top: **Setup**, **Engage**, **Skills**, **Permissions**, **Compliance**, and **Activity**.

![The new agent's detail page showing the tab row and the Setup tab](images/build-your-first-agent-detail.png)

To talk to your new agent, click **Ask the Concierge** in the top bar and type `@my-first-agent hello` (replace with your agent's name). The `@` routes the message straight to your agent.

If you set a system prompt, the platform sends your message to the LLM and returns the reply. If you left it blank, you will see the canned stub response — that confirms the plumbing works.

---

## 8. Confirm it is on Discover

Click **Your collective → Discover** in the sidebar. Your new agent should appear in the list. Any Partner in your collective with the right access can find it here and engage it.

![The Discover page listing my-first-agent among the collective's agents](images/build-your-first-agent-discover.png)

---

## What's next?

Your agent is live. The next steps from here:

- **Check that it answers well** → [Test your own agent](./test-your-agent.md)
- **Get notified outside the browser** → [Channels & notifications](/guides/channels.md)
- **Fine-tune who can call it** → [Controlling access to your agents](/guides/access-control.md)
- **Let Partners open conversations with you directly** → [Have your first conversation](./have-your-first-conversation.md)

Or if you want to understand why access control works the way it does: [Access control, explained](/concepts/access-control-explained.md).
