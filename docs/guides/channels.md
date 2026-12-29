<!-- audience: user -->
# Notifications: delivery routes & identities

Collective always notifies you inside the web UI — the bell at the top right. That bell is the home for everything that involves you, and it needs no setup.

![The Notifications page reached from the bell, listing unseen events](images/channels-notifications.png)

If you'd rather also be reached **outside** the browser — by email or in Slack — you add a **delivery route**. And if you take part in connected external systems (a GitHub issue, a Slack channel the collective has wired up), you can add an **identity** so those posts are recognised as yours.

These are two separate things, set up on two different pages:

| | Where | Direction | Question it answers |
|---|---|---|---|
| **Delivery routes** | Workspace settings → Delivery | Outbound | "Where else should the platform reach me?" |
| **Identities** | My profile → Integration identities | Inbound | "When I post over there, who am I here?" |

---

## Delivery routes — being reached outside the bell

A delivery route has three parts:

- **Channel** — `email` or `slack`.
- **Carrier** — the integration that actually carries the message. This is the honest dependency: the platform doesn't have its own mailbox or Slack bot — it sends *through* an integration. The carrier is either **one you registered yourself** (under Spines → Credentials) or **one your collective offers** to everyone.
- **Address** — where the message lands: your email address, or a Slack channel id like `C0123456789`.

![Spines, Credentials tab, with one personal email credential that can carry a delivery route](images/channels-credential.png)

### Add a route

Open your avatar menu → **Workspace settings** → the **Delivery** tab. Choose a **carrier** (the dropdown lists the integrations available to you, by name), enter the **address**, and click **Add route**. Use **Send test** to confirm it works.

![Workspace settings, Delivery tab, with one email route showing address, carrier and status, and the Add a delivery route form below](images/channels-delivery-routes.png)

From then on, every notification you'd see in the bell is also delivered there.

### The carrier dependency, stated plainly

- **Email** is broad — a collective email carrier can reach *any* address, so if your collective offers one, it just works.
- **Slack** is bounded — a Slack carrier can only post into its own workspace. So a collective Slack carrier won't be offered for an address it can't reach; to get Slack notifications you generally register **your own** Slack integration and route through that.
- **No carrier, no delivery.** If a route loses its carrier (or none was ever picked), it can't send — it shows as needing a carrier, and its attempts are recorded as failed rather than silently dropped. The fix is always: pick a carrier that can reach the address.

> New to Slack apps? [Setting up a Slack app](/guides/slack-app-setup.md) has a copy-paste manifest and shows where the bot token comes from.

---

## Replying by email

Where your collective has turned on [inbound mail](./email-setup.md#inbound-mail-optional), you can reply from your mail app to a notification of a review opened or a new turn on it, a question you received, or a discussion message or mention. Other notifications, such as a resolved review or an answer to your question, take no reply by email. Reply from an address you have proven as your email [identity](#identities--being-recognised-on-inbound), keep the address the reply is sent to and leave the `[ref …]` mark in the subject. Only the plain text you write is posted, without the quoted message. Otherwise, use the **View in Collective** link and answer in the web UI.

Replying to a mirrored discussion message from your mail app does not reach the discussion.

---

## Identities — being recognised on inbound

When you post in a connected external system — a comment on a bound GitHub issue, a reply in a bound Slack channel — the platform needs to know that "alice over there" is *you* here. An **identity** is that mapping, and it **counts only once you have proven the handle is yours**.

### Link a handle

Open **My profile** → the **Integration identities** tab. Under **Link a handle**, choose **Where** (**Email address**, or an integration your collective offers or you registered), enter **Your id there**, and click **Link handle**. It shows as **Not proven**.

### Prove it

Click **Prove it** beside the handle. What happens depends on the system:

| Handle | What to do | How long you have |
|---|---|---|
| Email address, Slack member id (`U…` or `W…`) | A code is sent to the handle. Enter it and click **Confirm code**. **Send a new code** replaces it | 15 minutes, five tries |
| GitHub login, Jira account id | Copy the line shown and post it, alone, as a **new** comment from that account, on a GitHub issue or discussion (or a Jira issue) the integration covers. Then click **Check again**. **Get a new line** replaces it | 60 minutes |

- An email code needs the collective to have a notification sender. A GitHub or Jira line needs the integration to have a webhook secret. If either is missing, the page says so.
- A proof counts only on the integration you made it through. If you use two Slack workspaces, link and prove your id in each. If an integration is pointed somewhere else, you are told, and you prove your handle again.
- If another member has already proven the handle, you are told once you have shown you control it. They must remove their link first, or, if they have left, an admin releases it.
- Whoever holds an integration's secrets could prove a handle on it.

Until a handle is proven, what you post there shows the outside name, and email replies from the address are refused. Once it is proven, messages you sent there earlier show as yours too, except those stored before v0.9.0, which keep the outside name.

**Remove** unlinks a handle. Messages already credited to you stay yours; new ones are not.

![My profile, Integration identities tab, with a proven handle, a handle not yet proven and the Link a handle form](images/channels-identities.png)

> An identity is *not* a delivery route. The Slack **channel** a route posts to is a place; your Slack **user id** is who you are. They're different values, which is exactly why they live on different pages.

---

## Doing it from the CLI

The web UI is the primary surface, but every action has a CLI verb:

```
collective channels carriers -adapter email          # see your carrier choices
collective channels add -adapter email -carrier <id> -address you@example.com
collective channels list                             # your delivery routes
collective channels test <route_id>
collective channels remove <route_id>

collective channels carriers -adapter slack          # integration ids to link a handle in
collective channels link -adapter slack -address U12345678 -integration <id>   # an inbound identity
collective channels prove <identity_id>              # sends a code, or shows the line to post
collective channels prove <identity_id> -code <code> # Slack and email
collective channels identities                       # proven, not proven, waiting, or held by another member
collective channels unlink <identity_id>
```

An email identity names no `-integration`: `collective channels link -adapter email -address you@example.com`.

---

## Going deeper

- [Channel Adapters](/feature-reference/channels.md) — delivery, retries, and the adapter contract
- [Inbound Channels](/feature-reference/inbound-channels.md) — what inbound email accepts today
- [Notifications](/feature-reference/notifications.md) — what triggers a notification and the notifier lifecycle
