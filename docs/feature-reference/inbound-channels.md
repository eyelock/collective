# Inbound channels — replies route back to the thread

Tutorial 18 made notifications go OUT via email. This covers the return path: when a Partner replies to a Collective email, the reply finds its way back to the source review thread or question — the "conversations are not silos" property.

This document covers the full inbound pipeline: IMAP poll (ADR-0102 §4) → claim → sender attribution → subject lookup → audit row → gateway dispatch. `COLLECTIVE_SIGNING_KEY_PEM` must be set on both services — run `make dev-keys` once per dev machine.

## The flow

```
1. Outbound (Channel Adapters):
   notification fires → email leaves with
     X-Collective-Subject-ID: <thread or question id>
     Auto-Submitted: auto-generated  (so mail servers don't auto-reply)

2. Partner replies in their email client:
   reply lands in GreenMail SMTP (:1025 in dev)

3. Inbound:
   notifier polls IMAP every 2s →
   for each unseen message: claim by Message-Id (dedupe) →
   verify sender via an identity_link (adapter, address) →
   resolve subject_id → review_threads / questions →
   dispatch to gateway /v1/internal/dispatch via signed call-token →
   record inbound_messages row with status=processed
```

> **Model note (ADR-0122):** inbound attribution is an **identity link** — `(collective_id, adapter, address) → recipient` in `identity_links` — a *separate* primitive from the outbound **delivery route** that carries a notification *out*. The Slack channel a route posts to ≠ your Slack user id; that divergence is exactly why the two are split. The inbound IMAP mailbox is still the collective's **designated email sender** (ADR-0102 §6) — that concept persists for inbound even though outbound email is now just a route's carrier.

## Walkthrough

### 1. Link the email identity you'll reply from

Tell the platform which address is you, so an inbound reply is attributed to you:

```bash
collective channels link -adapter email -address kai-replies@example.com
```

This is an **identity link**, distinct from any outbound [delivery route](./channels.md). You don't need a route to receive replies — the identity link alone lets the platform recognise your inbound mail. (For email they often share the same address; for Slack they differ — the route posts to a channel, the identity is your user id.)

### 2. Designate the GreenMail integration as notification sender

The notifier picks up SMTP and IMAP credentials from the collective's designated notification-sender integration (ADR-0102 §6). In dev, create one via the admin console or:

```bash
curl -s -X POST http://localhost:7100/v1/integrations \
  -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"owner_scope":"collective","adapter_type":"email","display_name":"dev-greenmail",
       "credentials":{"smtp_host":"localhost","smtp_port":"1025","smtp_security":"none",
       "from_address":"noreply@collective.local","inbound_mode":"imap_poll",
       "imap_host":"localhost","imap_port":"3143",
       "imap_username":"noreply@collective.local","imap_password":"test"}}'
# then set as sender:
curl -s -X POST http://localhost:7100/v1/integrations/<id>/set-notification-sender \
  -H "Authorization: Bearer $KAI_TOKEN"
```

### 3. Trigger a notification that emails you

Have someone open a review on one of your agents:

```bash
SAM_TOKEN=$(./tests/e2e/lib.sh; acquire_token sam dev)
curl -s -X POST http://localhost:7100/v1/interactions \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001",
       "engagement_level":"review",
       "payload":{"topic":"inbound demo","text":"opening turn"}}'
```

Within a couple of seconds GreenMail has a message addressed to `kai-replies@example.com` with the `X-Collective-Subject-ID` header pointing at the new review thread.

### 4. Reply via raw SMTP

Send a reply to GreenMail's SMTP port, keeping the `X-Collective-Subject-ID` header:

```bash
exec 3<>/dev/tcp/localhost/1025
read -r _ <&3
printf "HELO local\r\nMAIL FROM:<kai-replies@example.com>\r\nRCPT TO:<noreply@collective.local>\r\nDATA\r\n" >&3
for _ in 1 2 3 4; do read -r _ <&3; done
printf "From: kai-replies@example.com\r\nTo: noreply@collective.local\r\nSubject: re\r\nMessage-Id: <demo-1@example.com>\r\nX-Collective-Subject-ID: <THREAD-ID-HERE>\r\n\r\nthis is my reply\r\n.\r\nQUIT\r\n" >&3
read -r _ <&3
exec 3<&- ; exec 3>&-
```

### 5. Watch the inbound pipeline

Notifier picks it up within ~2 s. Check the audit row:

```bash
psql -c "SELECT external_id, status, rejection_reason, sender_partner, subject_id FROM inbound_messages ORDER BY received_at DESC LIMIT 5;"
```

You should see `status='processed'`, `sender_partner` = Kai's UUID, and `subject_id` = the review thread's UUID.

### 6. The rejection paths

These all land in `inbound_messages` with `status='rejected'` + an explanatory `rejection_reason`:

- **Missing X-Collective-Subject-ID** → `rejection_reason='missing X-Collective-Subject-ID header'`
- **Sender email not enrolled** → `rejection_reason='sender not enrolled: <address>'`
- **Subject ID doesn't match any review/question** → `rejection_reason='subject_id not found in this collective'`

Every inbound is audited — even rejections. Posting the same `Message-Id` twice is a no-op past the first claim.

### Loop prevention

1. **Notification derivation only fires to the OTHER party.** When Kai replies to Sam's review opening, the resulting `review_turn` notification goes to Sam, not Kai.
2. **`Auto-Submitted: auto-generated`** header (RFC 3834) on all outbound emails tells well-behaved mail servers not to auto-reply.

## Manual test plan

1. **Happy path.** Add your email channel, designate the GreenMail integration, drive a review, reply via the raw SMTP block above. Check `inbound_messages` for `status='processed'`.
2. **Dedupe.** Re-send with the same `Message-Id`. Confirm only one row exists.
3. **Missing header.** Send a reply without `X-Collective-Subject-ID`. Confirm `rejection_reason='missing X-Collective-Subject-ID header'`.
4. **Unknown sender.** Send from an email with NO identity link. Confirm `rejection_reason='sender not enrolled: ...'`.
5. **Unknown subject.** Send with a random UUID as `X-Collective-Subject-ID`. Confirm `rejection_reason='subject_id not found in this collective'`.
6. **Loop check.** Verify the outbound message has `Auto-Submitted: auto-generated` in its headers.

E2E (`tests/e2e/20-inbound-channels.sh`) automates all of these.

## Under the hood

- **Schema:** `inbound_messages(id, external_id UNIQUE, source, collective_id, sender_partner, subject_id, status, rejection_reason, received_at, processed_at)`
- **Notifier:** `inbound.go` — `processInbound`, `claimInbound`, `finalizeInbound`; `inbound_store.go` `LookupSender` resolves the sender via `identity_links` (ADR-0122); `inbound_imap.go` — `drainIMAPInbound` wraps `emailadapter.PollIMAP`
- **Email adapter:** `adapters/email/imap.go` — `PollIMAP`, `StripQuoted`, header helpers
- **Main loop:** 2 s `inboundTicker` calls `drainIMAPInbound`; creds refreshed on `credsRefreshTicker` (default 60 s)

## Where to go next

- [Notification delivery: routes & identities](./channels.md) — the outbound side + the identity-link model
- [Email Integration](./email-integration.md) — email integration lifecycle (create, test, designate as sender)
- [ADR-0122](../architecture/adr/0122-notification-routing-one-model.md) — the one-model decision (route/identity split)
- [ADR-0102](../architecture/adr/0102-email-instance-typed-integration.md) — email integration design
