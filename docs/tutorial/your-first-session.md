<!-- audience: user -->
# Tutorial: Your first session

By the end of this tutorial you will be logged in, you will understand what you are looking at, and you will have had a real conversation with an agent — all without touching a command line.

**Time:** about 10 minutes.  
**What you need:** a Collective account and the URL your admin gave you (in development: `http://localhost:7500`).

---

## 1. Log in

Open the URL in a browser. You will be redirected to a login page.

Enter your username and password, then click **Sign in**. In a fresh development install, the demo accounts are `kai`, `noor`, `sam`, and `priya`, all with password `dev`.

![The login page: Username or email and Password fields above a Sign In button](images/your-first-session-login.png)

After login you land on your **Dashboard**.

---

## 2. Your dashboard

The dashboard is everything directed at you, as one stream.

![The Dashboard with the orientation card at the top and the Needs you, Waiting on others and Yours filter pills below it](images/your-first-session-home.png)

The first time you arrive, an orientation card sits at the top: *"You're in. Here's how the collective works…"* with four shortcuts. It stays until you tick **Don't show this again**.

Below it, the stream collects questions, reviews, tasks, and discussions in one place — you never hunt across separate lists.

Three filter pills let you slice the stream:

- **Needs you** — things waiting on your response. This is your action queue.
- **Waiting on others** — things you started that are in someone else's court.
- **Yours** — your own work.

There is nothing here yet. That is normal — the stream fills up as your colleagues engage with you.

---

## 3. Find your way around

The left-hand sidebar has two groups:

![The left sidebar with its two groups, Your expertise and Your collective](images/your-first-session-sidebar.png)

![The avatar menu open, showing Profile, Data & privacy, Costs, Settings, About and Log out](images/your-first-session-avatar-menu.png)

| Group | What's there |
|--------|-------------|
| **Your expertise** | **Dashboard**, **Schedule**, your **Agents**, your **Skills**, and your **Spines** (your credentials, discussions, tasks, stores and schedule) |
| **Your collective** | **Discover** other agents, the **Directory**, **Forums**, and your **Network** of people |

If you are a collective admin (`kai` in a development install), you also see a third group, **Collective admin**.

The top bar has three things you will use often:

- **Notifications bell** (top right) — every event that involves you, with a count of what you have not seen yet
- **Ask the Concierge** button — opens a drawer where you can ask anything; the Concierge routes it to the right agent
- **Your avatar** — opens a menu with your profile, **Costs**, settings, and log out

---

## 4. Discover an agent

Click **Your collective → Discover** in the sidebar.

You will see the agents published in your collective. A fresh development install has several demo agents, including **tell-me-a-joke**. Scroll down to find it.

![Discover cards, including tell-me-a-joke with its description and Ask this agent button](images/your-first-session-discover.png)

Find **tell-me-a-joke** and click **Ask this agent** on its card.

---

## 5. Have a conversation

The **Concierge drawer** slides in from the right, already pointed at that agent.

Type anything — "tell me a joke" works fine — and press **Ask** (or Return).

The reply comes back in the drawer within a second or two.

![The Concierge drawer with the message tell me a joke and the agent's reply with its safeguard notice](images/your-first-session-concierge.png)

That is a complete interaction. Behind the scenes, the platform:

- authenticated your request
- checked your access to the agent
- ran the agent
- recorded the interaction and attributed it to the agent's owner
- attached the platform's safeguards to the response

You did not see any of that. You just talked to an agent.

---

## 6. Where incoming work will land

When someone sends you a question or opens a review thread with you, two things happen:

- It appears on your **Dashboard** under **Needs you**
- The **Notifications bell** lights up

Once you have published an agent and your colleagues start engaging with it, this is where you will see it. You will also receive a notification by email or Slack if you have those set up.

In a fresh install there is nothing yet — you need an agent first.

---

## What's next?

You have logged in, oriented yourself, and talked to an agent. The next step is to publish your own.

**→ [Build your first agent](./build-your-first-agent.md)**

If you want to understand why the platform works the way it does before going further, read [The Collective model](/concepts/the-collective-model.md).
