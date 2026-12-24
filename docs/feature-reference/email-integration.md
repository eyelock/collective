# Tutorial 53: Email Integration (ADR-0102)

Email joins the unified integrations API as a first-class adapter type. A
collective admin registers one or more SMTP instances, tests the credentials,
then designates one as the **notification sender** — the address the platform
uses for all outbound messages and optionally polls for inbound mail.

The automated twin is [`tests/e2e/53-email-integration.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/53-email-integration.sh).

## Why

Before ADR-0102, the notifier read SMTP credentials from environment variables
(`SMTP_HOST`, `SMTP_PORT`, `SMTP_FROM`). This worked for a single address but
couldn't support multiple instances, made credential rotation an ops task, and
was invisible to admins in the UI.

Email is now managed the same way as Slack or GitHub: create an instance, store
credentials encrypted at rest, test live, and designate one as the sender —
all from the admin console or the API.

## How it works

[ADR-0102](../architecture/adr/0102-email-instance-typed-integration.md) defines four
moving parts:

1. **Integration record** — a `collective`-scoped row in `integrations` with
   `adapter_type=email`. Credentials (SMTP + optional IMAP) are encrypted with
   the collective's workspace key.

2. **Test endpoint** — `POST /v1/integrations/{id}/test` dials the SMTP server
   and (if configured) the IMAP server, returning `status: ok` or a detail
   string on failure. No email is sent.

3. **Notification sender designation** — `POST /v1/integrations/{id}/set-notification-sender`
   stamps `is_notification_sender: true` in the row's `meta` JSONB and clears
   the flag from any previous holder. Only one instance is the sender at a time.
   Requires `integration:manage` on the collective.

4. **Notifier pickup** — the notifier fetches the designated sender's credentials
   at startup and on a configurable interval (`NOTIFIER_CREDS_REFRESH_INTERVAL`,
   default 60 s). This allows an admin to designate an instance after the
   notifier has already started. When IMAP is configured (`inbound_mode=imap_poll`),
   the notifier also polls the inbox every 2 s. It accepts only a message that
   carries the `X-Collective-Subject-ID` header naming a review thread or a
   question, is DKIM-signed by the sender's domain and carries the reply token
   from that member's notification (see [Inbound Channels](./inbound-channels.md)). Replying to a
   notification from a mail app is not supported yet: answer in the web UI.

## Walkthrough

Collective admin credentials tab under Spines.

![Collective admin credentials tab under Spines](images/email-integration-admin-credentials.png)

Workspace settings, Delivery tab.

![Workspace settings, Delivery tab](images/email-integration-settings-delivery.png)

### 1 — Create the integration

In **Collective admin → Spines → Credentials → Add a credential** (type **Email (SMTP)**), fill in
the SMTP credentials for your mail server. For dev, the GreenMail server in
`docker-compose.yml` listens on SMTP port 1025 with authentication disabled.

Via the API:

```bash
curl -s -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{
    "owner_scope": "collective",
    "adapter_type": "email",
    "display_name": "Primary mailer",
    "credentials": {
      "smtp_host": "mail.example.com",
      "smtp_port": "587",
      "smtp_security": "starttls",
      "smtp_username": "noreply@example.com",
      "smtp_password": "secret",
      "from_address": "noreply@example.com",
      "from_name": "Collective",
      "inbound_mode": "imap_poll",
      "imap_host": "mail.example.com",
      "imap_port": "993",
      "imap_username": "noreply@example.com",
      "imap_password": "secret"
    }
  }' \
  http://localhost:7100/v1/integrations
```

`smtp_host` and `imap_host` must be public addresses, unless the installation lists them in
[`OUTBOUND_ALLOWED_HOSTS`](../runbooks/lifecycle/secrets-setup.md). The dev stack lists the local GreenMail server.

### 2 — Test the credentials

```bash
curl -s -X POST -H "Authorization: Bearer $TOKEN" \
  http://localhost:7100/v1/integrations/{id}/test
```

Returns `{"status":"ok","detail":"SMTP connected"}` on success.

### 3 — Designate as notification sender

From the admin console, click **Set as notification sender** on the email row.
Via the API:

```bash
curl -s -X POST -H "Authorization: Bearer $TOKEN" \
  http://localhost:7100/v1/integrations/{id}/set-notification-sender
```

The notifier picks up the change on its next credentials refresh tick (within
`NOTIFIER_CREDS_REFRESH_INTERVAL` seconds).

### 4 — Verify

```bash
curl -s -H "Authorization: Bearer $TOKEN" http://localhost:7100/v1/integrations \
  | jq '.integrations[] | select(.id == "<id>") | .meta'
# {"is_notification_sender":"true"}
```

## Key invariants

- Only **collective-owned** email rows can be set as notification sender.
- The flag is exclusive: designating a new row clears it from all others.
- Credentials are encrypted with the collective's workspace key. The notifier
  fetches and decrypts them via a signed call-token
  (audience `collective:internal/email-config`, ADR-0071).
- The SMTP environment variables (`SMTP_HOST` etc.) are removed — configuration
  lives entirely in the integration record.
