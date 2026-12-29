# Inbound channels — getting a message back to its thread

Tutorial 18 made notifications go OUT via email. A member can **reply to one from their mail app**: the notification's `Reply-To` address names the thread, so the reply reaches the review thread, question or discussion it is about.

A message sent in to the polled mailbox is accepted only when all of these hold:

- it names a **review thread**, a **question** or a **discussion**, and carries the token from the notification sent to that member about it, in one of two ways: it is addressed (`To`) to that notification's `Reply-To` address, or it has both the `X-Collective-Subject-ID` and `X-Collective-Reply-Token` headers;
- it has one `From` address, and that address's domain signed the message with DKIM (the same organisational domain);
- a member of the mailbox's collective has proven the address is theirs (letter case ignored). Linking it is not enough.

A message that uses the two headers, such as one written by a script, must also:

- have exactly one `X-Collective-Subject-ID`, `X-Collective-Reply-Token` and `Message-ID`;
- have a DKIM signature that covers all three: the signature's `h=` tag lists them.

A message sent to a `Reply-To` address must also:

- have exactly one `To`, `Subject` and `Message-ID`;
- have a DKIM signature that covers `Message-ID`, and either `To`, or a `Subject` that still carries the thread's mark, `[ref ` followed by the last 12 characters of the thread's id and `]`;
- not be an automatic reply, such as an out-of-office answer: one marked by `Auto-Submitted` (RFC 3834), `X-Autoreply`, `X-Autorespond` or a `Precedence` of `auto_reply`, `bulk` or `junk`.

The posted text is the message's plain text, without quoted history. A body with both plain text and HTML posts the plain text only; HTML alone posts nothing. A reply to a discussion is held to the same access rule as a post in the web UI.

### The reply address

With **Inbound mode** set to IMAP poll on the notification sender, each notification you can answer has a `Reply-To` of the From address with `+` and a 50-character tag before the `@`, and its subject ends in the thread's mark. Those are a review opened or a new turn on it, a question you received, and a discussion message or mention. Others, such as a resolved review, an answer to your question, a consultancy or an approval, carry no reply address. This needs:

- **plus-addressing** on the mailbox, so that `name+tag@domain` is delivered to the mailbox the platform polls;
- a From address with **13 characters or fewer before the `@`**. With a longer one the notification is sent without a `Reply-To`, and testing the integration says so.

This `Reply-To` replaces the integration's configured one on these notifications. Messages from [discussion forum](./discussion-forums.md) mirroring keep the configured `reply_to` and carry no reply address, so replying to a mirrored message from a mail app does not reach its thread.

This document covers the full inbound pipeline: IMAP poll (ADR-0102 §4) → claim → sender attribution → subject lookup → audit row → gateway dispatch. `COLLECTIVE_SIGNING_KEY_PEM` must be set on both services — run `make dev-keys` once per dev machine.

## The flow

```
1. Outbound (Channel Adapters):
   notification fires → email leaves with
     Reply-To: <from-name>+<tag>@<domain>    (inbound mail on)
     Subject: ... [ref <end of the thread id>]
     X-Collective-Subject-ID: <thread, question or discussion id>
     X-Collective-Reply-Token: <token for this member and thread>
     Auto-Submitted: auto-generated  (so mail servers don't auto-reply)

2. A message reaches the polled mailbox: a reply to
   the Reply-To address, or one with the two
   X-Collective headers set (in dev you write it by
   hand, to GreenMail SMTP on :1025)

3. Inbound:
   notifier polls IMAP every 2s →
   for each unseen message: claim by Message-Id (dedupe) →
   verify the DKIM signature of the From domain →
   find the member of this collective who proved the sender's address →
   verify the reply token →
   resolve subject_id → review_threads / questions / discussions →
   dispatch to gateway /v1/internal/dispatch via signed call-token →
   record inbound_messages row with status=processed
```

> **Model note (ADR-0122, ADR-0135):** inbound attribution is a **proven identity** — the member's active email proof for the address, in `external_identities` — a *separate* primitive from the outbound **delivery route** that carries a notification *out*. The Slack channel a route posts to ≠ your Slack user id; that divergence is exactly why the two are split. The inbound IMAP mailbox is still the collective's **designated email sender** (ADR-0102 §6) — that concept persists for inbound even though outbound email is now just a route's carrier.

## Walkthrough

Run these in one `bash` session from the repository root, with the dev stack up (`make dev`). Step 4 uses `/dev/tcp`, which `zsh` does not have. You need `curl` and `jq`.

```bash
make build-cli && export PATH="$(pwd)/bin:$PATH"
export REALM=c0
token() {
  curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
    -d "grant_type=password&client_id=collective-platform&username=$1&password=dev" | jq -r .access_token
}
KAI_TOKEN=$(token kai)
SAM_TOKEN=$(token sam)
collective login -user kai -password dev
```

### 1. Designate the GreenMail integration as notification sender

The notifier picks up SMTP and IMAP credentials from the collective's designated notification-sender integration (ADR-0102 §6), and the code that proves an email address is sent through it. Create one, designate it, and add a delivery route so that Kai's notifications go to the address Kai replies from:

```bash
INTEGRATION_ID=$(curl -s -X POST http://localhost:7100/v1/integrations \
  -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"owner_scope":"collective","kind":"email","display_name":"dev-greenmail",
       "credentials":{"smtp_host":"localhost","smtp_port":"1025","smtp_security":"none",
       "from_address":"noreply@collective.local","inbound_mode":"imap_poll",
       "imap_host":"localhost","imap_port":"3143",
       "imap_username":"noreply@collective.local","imap_password":"test"}}' | jq -r .id)

curl -s -X POST "http://localhost:7100/v1/integrations/$INTEGRATION_ID/set-notification-sender" \
  -H "Authorization: Bearer $KAI_TOKEN"

collective channels add -adapter email -carrier "$INTEGRATION_ID" -address kai-replies@example.com
```

The notifier re-reads the sender's credentials every 60 s, so wait a minute before the next step.

### 2. Link the address you'll send from, and prove it

Tell the platform which address is you, then prove it. A link alone credits you with nothing:

```bash
IDENTITY_ID=$(collective channels link -adapter email -address kai-replies@example.com \
  | awk '/^Linked/ {print $NF}')
collective channels prove "$IDENTITY_ID"
```

The code goes to that address through the notification sender. Read it from GreenMail and confirm it:

```bash
sleep 2
CODE=$(curl -s "imap://localhost:3143/INBOX;UID=*" -u kai-replies@example.com:x \
  | tr -d '\r' | sed -n 's/.*Code: \([A-Z0-9]\{8\}\).*/\1/p' | head -1)
collective channels prove "$IDENTITY_ID" -code "$CODE"
collective channels identities
```

The list shows `kai-replies@example.com` as `[proven]`. On a second run of this walkthrough the address is already proven, and `prove` says so.

This is an **identity**, distinct from any outbound [delivery route](./channels.md). The proven identity lets the platform recognise your inbound mail; a route is what sends notifications to you. For email the two often share an address; for Slack they differ — the route posts to a channel, the identity is your user id.

### 3. Trigger a notification that emails you

Have Sam open a review on Kai's `tell-me-a-joke` agent:

```bash
AGENT_ID=$(curl -s "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0" \
  -H "Authorization: Bearer $KAI_TOKEN" | jq -r '.agents[] | select(.name=="tell-me-a-joke") | .agent_id')

THREAD_ID=$(curl -s -X POST http://localhost:7100/v1/interactions \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"'"$AGENT_ID"'",
       "engagement_level":"review",
       "payload":{"topic":"inbound demo","text":"opening turn"}}' | jq -r .thread_id)
echo "$THREAD_ID"
```

Within a few seconds GreenMail has a message addressed to `kai-replies@example.com` with an `X-Collective-Subject-ID` header naming the new review thread, and an `X-Collective-Reply-Token` header. Read the token:

```bash
TOKEN=$(curl -s "imap://localhost:3143/INBOX;UID=*" -u kai-replies@example.com:x \
  | tr -d '\r' | sed -n 's/^X-Collective-Reply-Token: //p')
```

### 4. Send a signed reply over SMTP

GreenMail has no plus-addressing, so a Reply button cannot be used against it. This step writes the message itself, with the two headers, and sends it to GreenMail's SMTP port. A development stack has no DNS for `example.com`, so `tools/dev/sign-mail.sh` signs the message, the two headers and `Message-Id` included, and records the public key in `infra/dev/dkim-records`, which `make dev` points the notifier at (`INBOUND_DKIM_RECORDS_FILE`). Leave that variable unset anywhere else, so that keys come from DNS.

```bash
MESSAGE=$(printf 'From: kai-replies@example.com\nTo: noreply@collective.local\nSubject: re\nMessage-Id: <demo-1@example.com>\nX-Collective-Subject-ID: %s\nX-Collective-Reply-Token: %s\n\nthis is my reply\n' \
  "$THREAD_ID" "$TOKEN" | tools/dev/sign-mail.sh)

exec 3<>/dev/tcp/localhost/1025
read -r _ <&3
printf "HELO local\r\nMAIL FROM:<kai-replies@example.com>\r\nRCPT TO:<noreply@collective.local>\r\nDATA\r\n" >&3
for _ in 1 2 3 4; do read -r _ <&3; done
printf '%s\n.\r\nQUIT\r\n' "$MESSAGE" >&3
read -r _ <&3
exec 3<&- ; exec 3>&-
```

### 5. Watch the inbound pipeline

The notifier picks it up within ~2 s. Check the audit row:

```bash
docker compose exec -T postgres psql -U collective -d collective -c \
  "SELECT external_id, status, rejection_reason, sender_partner, subject_id FROM inbound_messages ORDER BY received_at DESC LIMIT 5;"
```

You should see `status='processed'`, `sender_partner` = Kai's UUID, and `subject_id` = the review thread's UUID.

### 6. The rejection paths

These all land in `inbound_messages` with `status='rejected'` + an explanatory `rejection_reason`:

- **Neither a reply address nor X-Collective-Subject-ID** → `rejection_reason='missing X-Collective-Subject-ID header or reply address'`
- **X-Collective-Subject-ID is not an id** → `rejection_reason='X-Collective-Subject-ID is not a valid id'`
- **Sending domain did not sign the message, or its signature does not cover the two headers and `Message-ID`** → `rejection_reason='sender not verified: …'`
- **One of the two headers or `Message-ID` appears twice** → `rejection_reason='sender not verified: headers must hold one X-Collective-Subject-ID, X-Collective-Reply-Token and Message-ID'`
- **No member of this collective has proven the sender's address** → `rejection_reason='sender not enrolled: <address>'`
- **Token missing, or issued for another member or thread** → `rejection_reason='missing or invalid reply token'`
- **Subject ID doesn't match any review, question or discussion** → `rejection_reason='subject_id not found in this collective'`

Every inbound is audited — even rejections. The exception is a message with no `Message-ID`: it is skipped and leaves no row. Posting the same `Message-Id` twice is a no-op past the first claim.

### Loop prevention

1. **Notification derivation only fires to the OTHER party.** When Kai replies to Sam's review opening, the resulting `review_turn` notification goes to Sam, not Kai.
2. **`Auto-Submitted: auto-generated`** header (RFC 3834) on all outbound emails tells well-behaved mail servers not to auto-reply.

## Manual test plan

1. **Happy path.** Add your email channel, designate the GreenMail integration, link and prove your address, drive a review, send the message with the signed SMTP block above. Check `inbound_messages` for `status='processed'`.
2. **Dedupe.** Re-send with the same `Message-Id`. Confirm only one row exists.
3. **Missing header.** Send a message without `X-Collective-Subject-ID`. Confirm `rejection_reason='missing X-Collective-Subject-ID header or reply address'`.
4. **Unknown sender.** Send a signed message from an address nobody has proven. Confirm `rejection_reason='sender not enrolled: ...'`.
5. **Wrong token.** Change `X-Collective-Subject-ID` to another id and keep the token. Confirm `rejection_reason='missing or invalid reply token'`.
6. **Loop check.** Verify the outbound message has `Auto-Submitted: auto-generated` in its headers.

E2E (`tests/e2e/20-inbound-channels.sh`) automates all of these.

## Under the hood

- **Schema:** `inbound_messages(id, external_id UNIQUE, source, collective_id, sender_partner, subject_id, status, rejection_reason, received_at, processed_at)`
- **Notifier:** `inbound.go` — `processInbound`, `claimInbound`, `finalizeInbound`; `inbound_store.go` `LookupSender` resolves the sender from the proven addresses in `external_identities` (ADR-0135); `inbound_sender.go` checks the DKIM signature; `inbound_imap.go` — `drainIMAPInbound` wraps `emailadapter.PollIMAP`
- **Email adapter:** `adapters/email/imap.go` — `PollIMAP`, `StripQuoted`, header helpers; `body.go` reads the plain text of a MIME body
- **Main loop:** 2 s `inboundTicker` calls `drainIMAPInbound`; creds refreshed on `credsRefreshTicker` (default 60 s)

## Where to go next

- [Notification delivery: routes & identities](./channels.md) — the outbound side + the identity model
- [Email Integration](./email-integration.md) — email integration lifecycle (create, test, designate as sender)
- [ADR-0122](../architecture/adr/0122-notification-routing-one-model.md) — the one-model decision (route/identity split)
- [ADR-0102](../architecture/adr/0102-email-instance-typed-integration.md) — email integration design
