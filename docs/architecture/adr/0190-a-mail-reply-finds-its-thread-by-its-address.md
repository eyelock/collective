# ADR-0190 — A mail reply finds its thread by the address it is sent to

**Status:** Accepted
**Implementation:** Implemented (PR #189)
**Date:** 2026-12-25
**Builds on:** ADR-0102 (email is an instance-typed integration), ADR-0028 (trust for inbound channels)

---

## Context

Inbound email named its thread by two custom headers. A mail app copies neither into a reply, so a
member who pressed Reply reached nothing. The gateway writes notifications and the notifier reads
replies, so whatever names the thread is a contract between two services, and it stays in mail that
has already been sent.

## Decision

- A notification the member can answer carries a `Reply-To` that is a plus-address of the polled
  mailbox. The tag names the thread and authenticates the member and thread pair; the format and
  the key live in `libs/auth`, which both services use.
- Its subject ends in a short thread mark, `[ref …]`.
- Only notification types whose recipient can post a reply carry either: a review opened or a new
  turn, a question received, and a discussion message or mention. A new type carries none until it
  is added to that list.
- The `X-Collective-Subject-ID` and `X-Collective-Reply-Token` header route stays. A message
  that uses it has exactly one of each header and one `Message-ID`, and its DKIM signature
  covers all three, so a script that sends them lists them in the signature's `h=` tag.
- A reply sent to the address still has to pass the sender checks listed in
  [Inbound Channels](../../feature-reference/inbound-channels.md).

## Consequences

- The mailbox must support plus-addressing and receive mail for the From address.
- The tag takes 50 of the 64 characters an address allows before the `@`, so the From address can
  have 13 or fewer there. With a longer one the notification is sent without a `Reply-To`, and
  validating the integration says so.
- The address replaces the integration's configured `reply_to` on these notifications. Mirrored
  discussion messages keep the configured one, and replying to one from a mail app does not reach
  the discussion.
- Changing the tag's format or key stops replies to mail already sent.

## Alternatives considered

- **Keep the headers only.** No mail app copies them, so reply by email stays unusable.
- **Find the thread from `In-Reply-To`.** It needs a store of every message id sent, and does not by
  itself show which member the notification went to.
- **Put a token in the subject or body.** Members edit both, and quoting and forwarding spread them.
- **A shorter tag that looks the thread up in a table.** It would allow a longer From address, at
  the cost of a new table with its own retention, written on every send.
