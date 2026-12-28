<!-- audience: user -->
# Tutorial: Change a skill safely

By the end of this tutorial you will have changed a skill without your agents noticing, made the change live, and rolled it back.

**Time:** about 5 minutes.  
**Prerequisite:** you have completed [Your first session](./your-first-session.md) and are logged in.

---

## 1. Create a skill

In the sidebar, click **Your expertise → Skills**, then **New skill**.

The wizard has four steps. Fill in these values and leave everything else as it is:

```
Name:        greeting-style
Description: How to greet someone who asks a question.
Body:        Start every answer with a short, warm greeting.
```

Click **Next →** to move between steps, then **Create skill** on the last one.

In the list of skills, click **greeting-style** to open it. Above the tabs you see:

> Live · v1 — agents run what you see here.

**Live** is the version your agents use. A new skill starts with version 1 live.

---

## 2. Change it

Open the **Contents** tab. Replace the text with:

```
Start every answer with a short, warm greeting, and end by asking if that helped.
```

Click **Save contents**. The line above the tabs changes to:

> **Unpublished changes.** Agents still run v1.

Your new text is saved, but no agent uses it yet. You can leave it here, come back tomorrow and keep editing.

---

## 3. Make it live

In the same notice, click **Make live**.

You see a confirmation that **v2 is live**, and the line above the tabs now reads:

> Live · v2 — agents run what you see here.

Agents use the new text from their next request.

---

## 4. Look at the history

Open the **Activity** tab.

- **Versions** lists v2, marked **Live**, and v1.
- **Live history** shows that you switched from v1 to v2, and when.

---

## 5. Roll back

Suppose the new ending gets in the way. Under **Versions**, on the v1 row, click **Roll back to this**, then confirm.

v1 is live again, and **Live history** has a second entry for the switch from v2 to v1.

The notice above the tabs says **Unpublished changes** again. That is expected: rolling back changes what agents run, not what is in your editor. Your newer text is still on the **Contents** tab, ready for you to fix and make live when you are happy with it.

---

## What's next?

- **Put the skill to work** → [Build your first agent](./build-your-first-agent.md), then attach the skill on the agent's **Skills** tab
- **Test a draft before you make it live** → the skill's **Tests** tab; see [Silver evals](/feature-reference/silver-evals.md)
