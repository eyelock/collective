<!-- audience: user -->
# Setting up a Slack app

To connect a Slack workspace as one of your **integrations**, you create a small Slack app, install
it to your workspace, and copy two values back into the Collective:

- a **Bot User OAuth Token** (`xoxb-…`)
- a **Signing Secret**

You only do this once per Slack workspace. The app belongs to you, not the collective — the platform
posts and reads as your bot using your token.

## Quick start — from a manifest

A manifest pre-configures the scopes and event subscription so you don't have to click through every
setting.

1. Go to **[api.slack.com/apps](https://api.slack.com/apps)** → **Create New App** → **From a manifest**.
2. Choose the workspace to install into.
3. Switch the manifest box to **JSON** and paste the manifest below. **Better: use the copy in your
   Collective's Integrations form** (the **Copy** button there) — it fills in `request_url` with this
   deployment's real gateway URL and the integration's display name automatically. If you're working
   from this doc, replace `<your-gateway-public-url>` with your gateway's public base URL.
4. **Create** the app → **Install to Workspace** → **Allow**.

```json
{
  "display_information": {
    "name": "Collective"
  },
  "features": {
    "bot_user": {
      "display_name": "collective",
      "always_online": true
    }
  },
  "oauth_config": {
    "scopes": {
      "bot": [
        "chat:write",
        "chat:write.customize",
        "users:read",
        "channels:read",
        "channels:history",
        "groups:read",
        "groups:history"
      ]
    }
  },
  "settings": {
    "event_subscriptions": {
      "request_url": "https://<your-gateway-public-url>/v1/inbound/slack/events?collective_id=<your-collective-slug>",
      "bot_events": [
        "message.channels",
        "message.groups"
      ]
    }
  }
}
```

> Slack's manifest box accepts JSON or YAML, but the JSON tab is the reliable default — paste this
> JSON there.

The `oauth_config` block is everything you need to **post** to Slack. The `event_subscriptions` block
is for **receiving replies** back into the Collective — it only works once that `request_url` is
internet-reachable (see [Receiving replies](#receiving-replies-optional)). It does no harm if it
isn't reachable yet; outbound posting is unaffected.

## Copy two values into the Collective

| In Slack | Copy into the Collective form |
|---|---|
| **OAuth & Permissions** → **Bot User OAuth Token** (`xoxb-…`) | **Bot token** |
| **Basic Information** → **App Credentials** → **Signing Secret** → *Show* | **Signing secret** |

![The Add a credential form with type Slack, showing the Bot token and Signing secret fields](images/slack-app-setup-add-credential.png)

## Required scopes — and why

| Scope | Why the platform needs it |
|---|---|
| `chat:write` | Post messages to channels on your behalf |
| `chat:write.customize` | Mirror messages under the member's own name/avatar instead of the bare app |
| `users:read` | Resolve a member's real Slack display name + avatar (native attribution) |
| `channels:read` | List public channels so you can pick one when binding a context |
| `groups:read` | List and use **private** channels the bot has been added to |
| `channels:history` | Receive `message.channels` events — replies in public channels (inbound) |
| `groups:history` | Receive `message.groups` events — replies in private channels (inbound) |

> Slack requires the `*:history` scope that matches each `message.*` event subscription — without
> them, creating the app from the manifest fails with *"message.groups is missing scope
> groups:history"*. If you only ever post **outbound**, you can drop the `event_subscriptions` block
> and the two `*:history` scopes.

> **Provisioning** (letting the platform create a brand-new private channel for an engagement) will
> additionally need `channels:manage` / `groups:write`. That flow isn't enabled yet, so you can leave
> those scopes out for now.

## Receiving replies (optional)

Posting **out** to Slack needs no public URL — the platform calls Slack's API. Receiving replies
**in** is the opposite: Slack has to POST events to your gateway, so your gateway must be reachable
from the internet.

To enable it, add an **Event Subscriptions** block to the app and point its Request URL at your
gateway:

```
https://<your-gateway-public-url>/v1/inbound/slack/events?collective_id=<your-collective-slug>
```

and subscribe the bot to `message.channels` (public channels) and `message.groups` (private). That
endpoint answers Slack's URL-verification challenge automatically, so the subscription verifies as
soon as the URL is reachable.

> **"Verified" is not "receiving".** Slack's green **Verified** badge only proves the URL-challenge
> round-trip — that your gateway answered once. Events still only land in the Collective when (1) the
> **signing secret** is stored on a registered instance and (2) a **binding** exists for the channel
> that this instance may reach (see below).
> For discussions, replies must also be posted **in the mirrored thread** (see
> [How a discussion looks in Slack](#how-a-discussion-looks-in-slack)).

### Testing this locally

`make dev` runs the gateway on `http://localhost:7100`, which Slack **cannot** reach. Two options:

- **Outbound only (simplest):** skip event subscriptions entirely. Register the integration with your
  bot token, bind a channel, and watch messages post to Slack. This is the whole loop except inbound
  replies, and it needs nothing extra.
- **Full round-trip:** start dev with the bundled tunnel:

  ```bash
  make dev-tunnel                                    # random ngrok URL, or:
  COLLECTIVE_TUNNEL=<your-reserved-domain> make dev  # a stable reserved domain
  ```

  The `ngrok` pane prints the public URL — use `<url>/v1/inbound/slack/events?collective_id=c0` as the Request URL.
  The web pane detects the tunnel automatically, so the Integrations tab's **Inbound setup** rows
  and the Slack app manifest show copy-ready URLs; no env editing needed. (An ngrok you started
  yourself is detected and reused the same way.)

> Outbound posting works with your **bot token**. Inbound events are verified against the signing
> secret of **every registered Slack instance — yours or the collective's** (ADR-0093): the platform
> tries each one, so several Slack workspaces can coexist. A collective-owned instance reaches any
> Slack binding. A personal one reaches only the bindings recorded against it, and shows only your
> own Slack id as you; other senders appear as external authors.
> Each instance's **Inbound setup** row on the Integrations tab shows its webhook URL and whether
> the signing secret is in place.

## Gotchas

- **Invite the bot by its Slack handle** — `/invite @collective` (the bot's `display_name` from the
  manifest), **not** the display name you gave the integration inside the platform. Slack answers
  *"A valid member name is required"* if you try the integration's name.
- Private channels only appear in the channel picker after the bot is a member — add the bot
  first, then search again.
- The channel picker searches your **whole** workspace as you type (it pages through Slack's
  channel list behind the scenes). The first few suggestions shown before you type are just a
  sample — type part of the name and the right channel will surface even in large workspaces.

## How a discussion looks in Slack

A bound discussion mirrors as **one channel message** — the topic in bold with the opening post —
and every later message lands as a **threaded reply** under that anchor. Replies people write in
the Slack thread flow back into the same discussion (inbound is live — see above).

> **Reply in the thread.** A reply only comes back if it's posted **in the thread** under the mirrored
> anchor message. A new **top-level** channel message has no thread anchor to attach to, so the
> platform can't tell which discussion it belongs to and drops it.

> **Inbound replies appear after a page refresh** — reload the discussion to see them. There's no
> live update yet.

> **One Slack app per bound channel.** If two registered apps both have their bots in the same
> channel, each one delivers the same message and you get **duplicates**. Keep a single app bound to
> any given channel.

## Whose integration backs a binding?

- On a forum **you own**, you bind one of **your own** registered Slack integrations.
- On **another member's** forum, personal integrations are refused — a collective admin binds one
  of the **collective-owned** integrations instead (Admin → Integrations). That way a member's
  forum never depends on credentials some other individual could remove.

![A forum Spines tab, where a binding to a channel is added once a credential exists](images/github-setup-forum-spines.png)

## Related

- [Connecting your external systems](/guides/integrations.md) — the integration model: instances, ownership, and which one a binding may use
- [Channels & notifications](/guides/channels.md) — how channels and bindings fit together
- Workspace settings → **Integrations** — where you paste the token and secret
