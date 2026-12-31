# Tutorial 43: Invite Activation (FR72, ADR-0069)

Entry to the collective is Partner-mediated: a Partner issues an invitation, and the
person they invite activates it. This chapter covers the **activation mechanics**
([ADR-0069](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0069-invite-self-named-activation.md))
where the **invitee names themselves** and activates from the public showcase. The
membership model around the invite — what gets minted, and the contractor-card it is
struck from — is [tutorial 32](./contractor-network.md)
([ADR-0077](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0077-contractors-are-contacts-associates-are-durable-assignments-dissolve.md)).

The automated twin is [`tests/e2e/43-invite-activation.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/43-invite-activation.sh).

## How it works

1. A Partner creates a **lighter** invite from their workspace (Network → "Bring on
   board" from a contractor card) — but supplies **no username**. Under ADR-0077 the
   invite is struck **from a card** and always mints an Associate; there is no tier to
   pick at invite time.

   ```
   POST /v1/workspaces/{slug}/invitations   { "card_id": "<card>" }
   ```

   The response carries a single-use `token`. The web app turns it into a link:
   `/public?invite=<token>`.

2. The Partner shares that link. The invitee opens it and lands on the **public
   showcase** (FR71) — they can see the collective's capabilities — with an
   **"Accept & activate"** panel where they pick their own username + display name.

3. Activation is anonymous (the token is the credential, ADR-0045):

   ```
   POST /v1/invitations/accept   { "token": "...", "username": "freshknight", "display_name": "Fresh Knight" }
   ```

   The registry validates the username (lowercase letters, digits, `_`, `-`), mints
   the partner row under that name, creates the durable `associate` network edge with
   the inviting Partner as introducer, and flips the card to `converted`. The gateway
   mints a member session token and the new member is logged in.

Old `/join?token=` links still work — they redirect to `/public?invite=`.

## Setup

```bash
source tests/e2e/lib.sh   # from the repository root; defines acquire_token
KAI_TOKEN=$(acquire_token kai)
# A lighter invite is struck FROM a contractor card (ADR-0077). Tutorial 32 owns
# the card; here we just need one to strike the invite from.
CARD_ID=$(... POST /v1/workspaces/kai/cards { "name": "Fresh Knight (e2e-43)", ... } ...)
```

## Walkthrough

Network page, Contacts tab with Bring on board, Edit and Archive.

![Network page, Contacts tab with Bring on board, Edit and Archive](images/invite-activation-network-contacts.png)

### A lighter invite — no username up front

```bash
POST /v1/workspaces/kai/invitations   { "card_id": "<card>" }
```

**Expected (T43.1):** a `token` is returned. No username was supplied — the invitee
will choose it on activation.

### The username is required at activation

```bash
POST /v1/invitations/accept   { "token": "<token>" }            # no username
POST /v1/invitations/accept   { "token": "<token>", "username": "Bad Name" }
```

**Expected (T43.2–T43.3):** both are rejected with `400` — the invitee must supply a
valid username (lowercase letters, digits, `_`, `-`).

### The invitee names themselves and joins

```bash
POST /v1/invitations/accept   { "token": "<token>", "username": "freshknight-e2e", "display_name": "Fresh Knight" }
```

**Expected (T43.4–T43.7):** a member session token is minted; a `partners` row exists
with the chosen username; the token reads the new member's own profile; and a durable
`associate` network edge points at the inviting Partner's workspace.

### Single-use, and collisions are caught

**Expected (T43.8):** reusing the consumed token — even with a different username —
returns `409`.
**Expected (T43.9):** a fresh invite activated with an already-taken username (`kai`)
returns `409`.

## What this proves

- A lighter invite carries no username — struck from a card, the invitee owns their handle.
- The public page does double duty: showcase (FR71) and activation surface.
- Entry stays Partner-mediated — every activated member traces to an inviting Partner.
