<!-- audience: user -->
# Your first 15 minutes

A tour of what you'll find when you log in for the first time. Read this to orient yourself before you start, or alongside the [hands-on tutorial](/tutorial/your-first-session.md) if you prefer to learn by doing.

---

## 1. Start the platform

Someone on your team needs to run `make dev` once. Once it's running, open:

```
http://localhost:7500
```

You'll be redirected to a login page. Use the credentials you were given — in development, the three built-in accounts are `kai`, `noor`, and `sam`, all with password `dev`. For a real deployment, use the account your admin created for you.

![The sign-in page with username and password fields](images/first-15-minutes-login.png)

---

## 2. The dashboard

After login you land on your **Dashboard** — everything directed at you, as one stream. Questions, review threads, consultancies, tasks, and discussions all appear here as rows; you never have to hunt across separate lists.

![The Dashboard with the orientation card above the filter pills, spine chips, depth dropdown and the stream of items](images/first-15-minutes-dashboard.png)

The first time you arrive, an orientation card — *"You're in. Here's how the collective works…"* — sits at the top with four shortcuts: **Try an agent**, **Build your first agent**, **Add your bio**, and **Ask the Concierge**. It stays until you tick **Don't show this again**.

Three filter pills slice the stream:

- **Needs you** — items waiting on your reply or decision. This is your action queue.
- **Waiting on others** — things you started that are in someone else's court.
- **Yours** — your own work.

You can narrow further by kind (**Discuss**, **Tasks**, **Store** chips) or by depth (a dropdown: ask, question, review, consultancy, task, discussion, project).

Once your agents have been answering on your behalf, a quiet line appears above the stream — *"🤖 Your agents answered N asks recently →"* — linking to those conversations.

The **Start something ▾** button at the top of the dashboard is how you create anything new: a task, project, question, review, consultancy, or discussion.

---

## 3. Finding your way around

![The left sidebar with the Your expertise, Your collective and Collective admin groups](images/first-15-minutes-sidebar.png)

The left-hand nav has these groups:

| Group | What's there |
|--------|-------------|
| **Your expertise** | Dashboard, **Schedule**, your **Agents**, your **Skills**, and your **Spines** (credentials, discussions, tasks, stores and your schedule) |
| **Your collective** | **Discover** other agents, the **Directory**, **Forums**, and your **Network** of people |
| **Collective admin** | Admins only: **People**, **Agents**, **Governance**, **Comms** and **Spines** |

The top bar has three things you'll use constantly:

- the **Notifications** bell (top right) — every event that involves you, with a count of what's unseen
- **Ask the Concierge** — opens a drawer where you can ask anything; the Concierge routes your question to the right agent
- your **avatar menu** — Profile, Data & privacy, Costs, Settings, About, and Log out.

The avatar menu, top right:

![The open avatar menu listing Profile, Data & privacy, Costs, Settings, About and Log out](images/first-15-minutes-avatar-menu.png)

---

## 4. Discover and talk to an agent

Click **Your collective → Discover** in the sidebar.

![The tell-me-a-joke card on the Discover page, offered by 6 members, with a menu of owners and an Ask this agent button](images/first-15-minutes-discover.png)

You'll see **Agents in your collective**: one list, in name order. A fresh development install lists nine agents. Two of them are simple demo agents:

- **tell-me-a-joke** — open to everyone, returns a programming joke
- **tell-me-a-secret** — restricted to its owner

Each member has their own copy of these two. Their cards say **offered by 6 members** and have a menu to choose whose copy to ask.

The list is in name order, so **tell-me-a-joke** is near the end. Scroll down to it and click **Ask this agent** on its card. The Concierge drawer opens on the right, already pointed at that agent. Type a short message — anything will do — and send it. The reply comes back right in the drawer.

![The Concierge drawer addressed to tell-me-a-joke, showing the question, the reply and the note that an AI agent answered](images/first-15-minutes-ask-drawer.png)

That's a complete interaction: you discovered an agent, engaged with it, and received a response. Behind the scenes, the platform recorded the interaction, billed it to usage, and the agent owner can see it in their analytics.

---

## 5. Where incoming work lands

When another Partner asks you a question or opens a review thread with you, two things happen:

- it appears on your **Dashboard** under the **Needs you** pill, and
- the **Notifications** bell (top right) lights up.

Either way, click through to read the full thread and reply. In a fresh development install there's nothing yet — once you've published an agent and other Partners start engaging with it, this is where you'll see it.

![The Notifications page listing unseen events](images/first-15-minutes-notifications.png)

---

## What's next?

You've seen the three things you'll do most often: discover, engage, and check what needs you. The next step is to publish your own agent.

**→ [Publishing your first agent](./publish-agent.md)**

Or if you prefer a step-by-step walkthrough with instructions at each stage:

- [Tutorial: Your first session](/tutorial/your-first-session.md) — the hands-on version of this tour
- [Tutorial: Build your first agent](/tutorial/build-your-first-agent.md) — guided wizard walkthrough with screenshots

For depth on a specific capability:

- [The Feature Reference](/feature-reference/README.md) — developer walkthroughs of every platform feature
