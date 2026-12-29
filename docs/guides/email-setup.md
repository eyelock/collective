<!-- audience: operator -->
# Setting up email

Email is configured once, by whoever runs the platform. You create a collective email integration,
test the credentials, and designate it as the notification sender. After that, all outbound
notifications route through it. With [inbound mail](#inbound-mail-optional) turned on, members can
also reply from their mail app to a notification they can answer.

## Step 1 — Add the integration

Go to **Collective admin → Spines** (the **Credentials** tab). Under **Add a credential**, choose the type **Email (SMTP)**.

Fill in the SMTP details:

| Field | What to enter |
|---|---|
| **Display name** | Anything — e.g. `Primary mailer` |
| **Host** | Your SMTP server hostname |
| **Port** | Usually `587` (STARTTLS) or `465` (TLS) |
| **Security** | Match your server — STARTTLS is recommended |
| **Username** | Your SMTP login (often the same as the from address) |
| **Password** | Your SMTP password or app password |
| **From address** | The address notifications are sent from |
| **From name** | Display name — e.g. `Collective` (optional) |
| **Reply-to** | Optional — can be left empty. Used on mirrored discussion messages; see [inbound mail](#inbound-mail-optional) |

![The collective Add a credential form filled in for Email (SMTP) with the Inbound IMAP section open](images/email-setup-add-credential.png)

Click **Add credential**. The credentials are encrypted at rest and never shown again.

![The collective credential list with a saved email credential and its Validate and Set as sender buttons](images/integrations-admin-collective.png)

## Step 2 — Test the credentials

Click **Validate** on the row. The platform dials your SMTP server and checks auth. You'll see
`Connected` or an error message from the server — fix any credential issues before proceeding.

## Step 3 — Designate as notification sender

Click **Set as sender** on the row. The row badge changes to
**📧 Notification sender**. Only one integration can hold this designation — setting a new one
clears the previous.

The notifier picks up the credentials within a minute and begins sending from that address.

## Inbound mail (optional)

The integration has an **Inbound** section with an **IMAP poll** mode. With it on, the platform reads
replies from that mailbox. A notification the member can answer (a review opened or a new turn on it, a
question they received, a discussion message or mention) carries a
`Reply-To` address made from the From address, such as `noreply+<tag>@example.com`, and a member who
presses Reply in their mail app reaches that thread. Check two things first:

- the mailbox supports **plus-addressing** and receives mail for the From address;
- the From address has **13 characters or fewer before the `@`**. With a longer one notifications are
  still sent, but without a `Reply-To`, and **Validate** says so.

The notification's `Reply-To` replaces the **Reply-to** field. Messages from discussion mirroring keep
the **Reply-to** field, and replying to one of those from a mail app does not reach the discussion.

The reply must come from an address the member has linked as their email identity and
[proven](/guides/channels.md#prove-it), and the sender's
domain must sign it with DKIM. See [Inbound Channels](/feature-reference/inbound-channels.md) for
everything a message must meet.

To turn it on, set **Inbound mode** to **IMAP poll** when creating or editing the integration, then
fill in:

| Field | What to enter |
|---|---|
| **IMAP host** | Your IMAP server hostname (often the same as SMTP) |
| **IMAP port** | Usually `993` |
| **IMAP username** | The mailbox to poll |
| **IMAP password** | IMAP password (may differ from SMTP) |

## Common providers

| Provider | SMTP host | Port | Security | Notes |
|---|---|---|---|---|
| Google Workspace / Gmail | `smtp.gmail.com` | 587 | STARTTLS | App Password required — see [Gmail / Google Workspace](#gmail-google-workspace) below |
| Microsoft 365 | `smtp.office365.com` | 587 | STARTTLS | Basic SMTP AUTH must be enabled for the mailbox |
| Postmark | `smtp.postmarkapp.com` | 587 | STARTTLS | Server API token as password |
| Mailgun | `smtp.mailgun.org` | 587 | STARTTLS | — |
| Self-hosted (Postfix/Exim) | your hostname | 587 or 465 | STARTTLS or TLS | — |

> **Note:** Microsoft will disable basic SMTP AUTH for consumer accounts in December 2026.
> XOAUTH2 support for M365 and Google is on the roadmap.

## Gmail / Google Workspace

Gmail (both consumer `@gmail.com` and Google Workspace accounts) connects over standard SMTP for
sending and IMAP for the optional inbound mailbox. The only Gmail-specific work is on the Google side: with
2-Step Verification on — which it should be — Gmail rejects your normal account password for SMTP and
IMAP and requires an **App Password** instead.

### Step A — Generate an App Password

1. Open **Google Account → Security** and turn on **2-Step Verification** if it isn't already.
2. Still under Security, open **[App passwords](https://myaccount.google.com/apppasswords)**.
3. Create one named e.g. `Collective`. Google shows a **16-character password** — copy it now, you
   won't see it again.

Use this App Password as **both** the SMTP and IMAP password below. The username is always your full
Gmail address.

> **Workspace admins:** if App passwords don't appear, an admin must allow them under
> Admin console → Security → Less secure apps / 2-Step Verification. XOAUTH2 (which avoids App
> Passwords entirely) is on the roadmap but not yet supported.

### Step B — Sending (SMTP)

Fill in the integration's SMTP fields (Step 1 above) with:

| Field | Value |
|---|---|
| **Host** | `smtp.gmail.com` |
| **Port** | `587` (STARTTLS) — `465` (TLS) also works |
| **Security** | STARTTLS |
| **Username** | Your full Gmail address |
| **Password** | The 16-character App Password |
| **From address** | The same Gmail address |

Then **Validate** and **Set as sender** as described in Steps 2 and 3.

### Step C — Inbound mail (IMAP, optional)

Gmail supports plus-addressing; the address before the `@` still has to be 13 characters or fewer
(see [Inbound mail](#inbound-mail-optional)). First enable IMAP in Gmail: **Gmail → Settings (gear) → See all
settings → Forwarding and POP/IMAP → Enable IMAP → Save**. (Workspace admins can enable it
org-wide under Admin console → Apps → Google Workspace → Gmail → End User Access.)

Then expand the integration's **Inbound** section, set **Inbound mode** to **IMAP poll**, and fill in:

| Field | Value |
|---|---|
| **IMAP host** | `imap.gmail.com` |
| **IMAP port** | `993` |
| **IMAP username** | Your full Gmail address |
| **IMAP password** | The same App Password |

## What email deliberately doesn't do

- **Edit or recall** — once a notification email is sent, it cannot be changed or withdrawn.
- **Archive** — email has no archive concept; inbound messages are recorded but the mailbox isn't managed.

## Going deeper

- [Channels & notifications](/guides/channels.md) — the channel model and managing your channels
- [Channel Adapters](/feature-reference/channels.md) — delivery, retries, and the adapter contract
- [Inbound Channels](/feature-reference/inbound-channels.md) — what inbound email accepts, step by step
- [Email Integration](../feature-reference/email-integration.md) — email integration lifecycle (create, test, designate)
