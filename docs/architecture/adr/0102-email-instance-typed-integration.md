# 0102 — Email becomes an instance-typed integration

- Status: Accepted
- Implementation: Implemented
- Date: 2026-06-07
- Depends on: ADR-0097 (one-resource integrations API — merged via #194; this lands on top)
- Builds on: ADR-0066 (channel adapters; email is slice 3), ADR-0070 (partner-level integrations), ADR-0086 (unified instances, `owner_scope`), ADR-0092 (one shared Integrations surface), ADR-0093 (scope-blind inbound verification)

## Context

Email is a complete Discuss adapter (`adapters/email`, ADR-0066 slice 3): it
sends real mail with RFC 2822 threading headers, the gateway binding fan-out
mirrors discussions to it (`case "email":`), and the notifier's poll loop
routes replies back through `/v1/internal/dispatch`. It is also the **only
adapter still on deployment-level credentials**: `SMTP_HOST` / `SMTP_PORT` /
`SMTP_FROM` env vars, with no auth variable at all (flagged in
`docs/runbooks/secrets-setup.md`).

Because credentials live in env, email has no instance rows — so it never
appears on the Integrations tab, and the binding picker (which is built from
registered instances) can never offer it. The 2026-06-07 integration
verification walk found the consequence: **the engine path is unreachable from
the product**. A forum cannot be bound to email through the UI at all.

The auth landscape also moved underneath the env-var design (verified
2026-06-07): Google killed basic password auth for third-party SMTP in March
2025 (app passwords, gated on 2FA, are the surviving non-OAuth path); Microsoft
365 disables basic SMTP AUTH at the **end of December 2026** (OAuth2/XOAUTH2
only after that). Authenticated sending is mandatory for anything beyond a dev
Mailhog, and "host/port/from" was never going to be enough.

## Decision

### 1. `email` joins the unified integrations API as an adapter type

An email instance is a row like any other (ADR-0086/0097): partner- or
collective-owned, encrypted credentials, shown on the shared Integrations
surface (ADR-0092), offered by the binding picker through existing mechanics —
no picker special-casing. Multiple instances = multiple mail identities.

### 2. v1 credential field-set (password-auth SMTP)

| Field | Notes |
|---|---|
| `smtp_host`, `smtp_port` | 587/465/25/1025 all real |
| `security` | `none` \| `starttls` \| `tls` — all three required (Mailhog / 587 / 465) |
| `username`, `password` | distinct from the from-address (SendGrid's username is literally `apikey`; SES creds are IAM-derived); empty = unauthenticated (dev) |
| `from_address`, `from_name` | the instance's mail identity |
| `reply_to` | optional |
| `tls_skip_verify` | self-hosted/self-signed escape hatch; default false |

This covers Mailhog, every transactional relay (SES / SendGrid / Mailgun /
Postmark — the recommended production path), Gmail via app password, Fastmail,
and self-hosted SMTP.

### 3. OAuth2 (XOAUTH2) is deferred, with a dated driver

`auth_method` ships as `password` only. The deferred XOAUTH2 set
(`client_id`, `client_secret`, `tenant_id`, `refresh_token`) is what Microsoft
365 requires after **December 2026** — a dated fence, not an open-ended one.
The JIRA adapter's OAuth refresh-token flow is the in-repo precedent when that
phase opens. Until then, M365 user-mailbox sending is explicitly unsupported;
the guide says so and points at transactional relays.

### 4. Inbound is a mode, not a webhook

`inbound_mode`: `none` | `imap_poll` (v1) | `provider_webhook` (phase 2).

- **`imap_poll`** (v1): `imap_host`, `imap_port` (993), `imap_username`,
  `imap_password`, `folder`, `poll_interval`. Works for Gmail-via-app-password,
  Fastmail, self-hosted. NOT Microsoft 365 (IMAP basic auth dead since 2023 —
  OAuth-only; same fence as §3). The poller correlates replies via the
  existing `X-Collective-Subject-ID` / `In-Reply-To` headers.
- **`provider_webhook`** (phase 2): inbound-parse webhooks (SendGrid, Mailgun,
  Postmark) ride the existing ADR-0093 scope-blind verification machinery —
  a future slice, named here so nobody designs around its absence.

`inbound_ready` for a poll-based adapter means "the IMAP credential set is
complete and `inbound_mode != none`" — the row's Inbound setup disclosure shows
poll status (last successful poll), not a webhook URL.

#### Inbound provenance (amendment — integrations walk, 2026-06-07)

Inbound email must capture provenance the same way the webhook adapters now do
(ADR-0097's event archive):

1. **Archive the verified raw inbound** into `inbound_event_log` with
   `adapter_type='email'` — the table is adapter-agnostic; no schema change.
2. **Persist the threading headers on the spine row's `attributes` jsonb**
   under NEUTRAL keys: `Message-ID` → `external_message_id`, `In-Reply-To` →
   `external_parent_id`, `References` → `external_message_ref`. Neutral so a
   renderer threads ANY adapter by joining `external_parent_id` →
   `external_message_id`, never by knowing it's email.
3. **The notifier → `/v1/internal/dispatch` hop currently drops all of this** —
   the request body carries only `collective_id` / `caller_partner` / `kind` /
   `subject_id` / `text`. Two ways out, settle at implementation: the dispatch
   request gains an optional external-provenance block, or email ingestion
   moves to the gateway inbound path (where the webhook adapters already
   archive and persist). Spine rows already accept `author_external` /
   `author_status` for unmapped senders, so provenance is the only missing
   piece.

### 5. The Test button probes connect + auth

EHLO → STARTTLS/TLS as configured → AUTH — no message sent. (An optional
test-send can come later; connect+auth catches the credential and TLS-mode
mistakes that matter.)

### 6. The notifier's email goes through the designated instance — env SMTP dies

One collective-owned email instance per collective is designated the
**notification sender** (admin-set on the Integrations tab). The notifier
sends through it — same creds, auth capability, and encryption as every other
instance, which dissolves the standing "add an auth var before production"
errand instead of inheriting it. The platform's "own voice" is expressed by
the instance being collective-owned (ADR-0086), not by hiding its config in
env. No designated instance → email delivery channels are honestly marked
skipped and the admin console says so; in-app notification delivery is
unaffected (email is one channel, not the only path), so bootstrap needs no
env fallback and no dual code path. `SMTP_HOST`/`SMTP_PORT`/`SMTP_FROM` are
removed (remove-don't-retire); the dev seed designates a GreenMail-backed
instance for `c0` so `make dev` exercises the real path.

### 7. Dev harness consequence (proposal)

Mailhog speaks SMTP + an HTTP API but **no IMAP**, so it cannot exercise the
real `imap_poll` path — today's notifier poll is Mailhog-API-specific, a
dev-only code path. **Proposal:** dev swaps Mailhog for **GreenMail**
(SMTP + IMAP + POP3 test server, docker image available), so dev and prod run
the SAME `imap_poll` code and the Mailhog-specific poller is removed
(remove-don't-retire: no dual inbound paths). The e2e email chapter then
exercises the real path end-to-end.

### 8. Adapter plumbing

`adapters/email` gains per-instance credential injection (the same shape every
other adapter already has); the env-var read in the adapter path is removed.
Existing API-created bindings (e2e) migrate to reference an instance.

## Consequences

- The email walk leg becomes runnable end-to-end through the UI: add instance →
  Test → bind a forum → mail lands → reply → spine.
- One less deployment special-case; the Integrations tab finally tells the
  whole truth about what the collective is connected to — including who speaks
  for the platform (the designated notification sender).
- Deliverability (SPF/DKIM/DMARC) is DNS-side operator work, not config — the
  guide must say so explicitly or missing DNS will present as our bug.
- The M365 fence is dated (December 2026); revisiting XOAUTH2 is a scheduled
  decision, not a surprise.
- Dev mail tooling changes (GreenMail) — `make dev` users see a different mail
  UI than Mailhog's (GreenMail has no web UI by default; the proposal includes
  wiring its API or a thin viewer — settle at implementation).
- The internal dispatch contract may grow an optional external-provenance
  block (or email ingestion relocates to the gateway inbound path) — §4's
  amendment; whichever lands, inbound email rows become archivable and
  threadable like every webhook adapter's.

## References

- Microsoft: [updated SMTP AUTH basic-auth deprecation timeline](https://techcommunity.microsoft.com/blog/exchange/updated-exchange-online-smtp-auth-basic-authentication-deprecation-timeline/4489835), [basic auth deprecation in Exchange Online](https://learn.microsoft.com/en-us/exchange/clients-and-mobile-in-exchange-online/deprecation-of-basic-authentication-exchange-online)
- Google: [transition from less secure apps to OAuth](https://support.google.com/a/answer/14114704), [third-party client setup](https://support.google.com/a/answer/9003945)
