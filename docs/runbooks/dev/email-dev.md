<!-- audience: contributor -->
# Email in development (GreenMail)

`make dev` starts **GreenMail** — a local SMTP+IMAP server that catches all outbound email so
email works with zero external configuration:

- SMTP on port `1025` (no auth required — use `Security: None`)
- IMAP on port `3143`

The E2E tests (`20-inbound-channels.sh`, `53-email-integration.sh`) create a dev GreenMail
integration automatically. For manual dev use, add an integration pointing at:

- Host: `localhost`, Port: `1025`, Security: `None`, From: `noreply@collective.local`
- Inbound mode: IMAP poll, Host: `localhost`, Port: `3143`, Username/password: any value

## Going deeper

- [Setting up email](/guides/email-setup.md) — the operator guide for configuring SMTP/IMAP on a real deployment
- [Email Integration](/feature-reference/email-integration.md) — lifecycle walkthrough (create, test, designate)
- [Inbound Channels](/feature-reference/inbound-channels.md) — how replies route back into the platform
