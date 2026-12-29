# Tutorial 67 — Member Offboarding: Deactivate and Purge

**E2E:** `tests/e2e/67-member-offboarding.sh`
**ADR:** [0144](../architecture/adr/0144-member-offboarding-deactivate-and-purge.md)

---

## What this covers

Two-mode member offboarding for collective admins (ADR-0144):

**Deactivate** (soft, reversible) — stamps `deactivated_at` and disables the
member's Keycloak login. The member disappears from `/v1/members` (the public
directory) but remains visible in `/v1/admin/members`. All their content and
history is preserved. Reactivate undoes both steps, but not the approvals,
invitations and nominations that deactivation closed.

While deactivated (ADR-0144):

| The member's | What happens |
|---|---|
| Session token, even one issued before | 401 `account not active` from gateway, registry, meter and concierge (503 if the member lookup itself fails) |
| Permissions, admin roles included | None held |
| Agents that need their approval | New requests are refused (`status: not_taking_requests`, "this agent is not taking requests at the moment"); nothing is queued. A forum mention gets that as a reply |
| Personal access token (registry `/git/` routes) | 401 |
| Calendar feed address | The same 404 as an unknown one |
| Notification deliveries | Nothing queued; anything waiting is closed unsent |
| Email from their proven address | Refused and recorded as rejected |
| Proven handles | Stay theirs, so nobody else can prove them until an admin releases them. Comments under them through collective-owned integrations are still credited |
| Personal integrations | Webhooks refused (401, or 404 when no other instance is registered), nothing sent, calendar not polled, own model key not used |
| Stores on their own S3 or GitHub credentials | Not read or written; a skill bundle export that includes one fails |

Rows and tokens are kept, so they work again after reactivation. Collective-owned
integrations are never affected.

**Remove** (hard delete, GDPR/orphan path; also called purge) — permanently removes the DB row and
the Keycloak user. Blocked with 409 if the member has any interaction, discussion,
or project role history. Designed for never-activated orphans and explicit GDPR
erasure requests where FR76 covers the audit obligation. It also deletes the
member's unproven handle links, email links and codes, and keeps their other
proofs ended and naming nobody, so a later holder of a handle is not credited
with their messages (ADR-0144).

---

## Guards enforced

| Rule | Where |
|---|---|
| `collective:admin` required | Gateway (`s.perms.HasPermission`) |
| Cannot deactivate/purge self | Gateway (callerID == targetID → 403) |
| Deactivate needs a `reason_category` of `voluntary_departure`, `misconduct`, `inactivity`, `gdpr_request` or `other`; anything else → 400, nothing changed | Gateway (before the login is disabled) and registry (before the member is marked) |
| Only active platform model admin cannot be deactivated or purged → 422 `last_platform_admin` | Registry (inside the change's transaction) |
| Refused deactivate whose login cannot be re-enabled → 502 `login_still_disabled`; try again | Gateway |
| Registry answers a deactivate with an error → the login is re-enabled, 502 `deactivate failed`; if it cannot be re-enabled, 502 `deactivate_failed_login_disabled`; try again | Gateway |
| Registry gives no answer (or 502, 503, 504) → the outcome is unknown: the login stays disabled, 502 `deactivate_unconfirmed`; try again (409 means it was made) | Gateway |
| Already deactivated → 409 | Registry sentinel error |
| Releasing an active member's handle → 409; releasing twice changes nothing | Registry (`held_handles.go`) |
| Purge blocked by history → 409 | Registry pre-check (interactions / discussions / role_assignments) |
| KC not touched on a blocked purge | Registry check runs before KC call |

---

## Walkthrough

Collective admin, Members tab with tier, admin and status controls.

![Collective admin, Members tab with tier, admin and status controls](images/member-offboarding-admin.png)

Run these in one `bash` session from the repository root, with the dev stack up (`make dev`) and the CLI built (`make build-cli`), signed in as an admin (`export REALM=c0`, then `collective login -user kai -password dev`).

```bash
# Deactivate a member (their login is disabled immediately). -reason is required.
collective member deactivate sam -reason voluntary_departure
collective member deactivate sam -reason other -note "Moved to another team"

# Reactivate them
collective member reactivate sam

# Hard-remove an orphan: use the username of an account with no history
collective member remove orphan-username
```

The reasons are the ones the web UI offers: `voluntary_departure`, `misconduct`,
`inactivity`, `gdpr_request` and `other`. `-note` is optional. With no reason, or
another one, the command lists these and changes nothing.

A deactivated member still holds the handles they proved. List them, with past
releases, and release one by its id so that a colleague can prove it:

```bash
collective member deactivate sam -reason inactivity
collective member handles
HANDLE_ID=$(collective member handles | awk '/held by sam$/ {print $2; exit}')
collective member release-handle "$HANDLE_ID"
collective member reactivate sam
```

If Sam holds no proven handle, `handles` says so and there is nothing to release.

The admin web UI (`/admin/members`) shows a **Status** column:
- Active members: **Deactivate** button.
- Deactivated members: greyed row + `deactivated` badge + **Reactivate** and **Remove** buttons.
- The logged-in admin: `—` (self-action blocked).

---

## Reconnecting an existing discussion

Replacing a forum's binding on its **Spines** tab covers new discussions. A
discussion that already has its own Slack or GitHub thread keeps a binding of its
own, which the web UI does not list. List it with
`GET /v1/discussions/{id}/bindings` and remove it with
`DELETE /v1/bindings/discussion/{id}` (the forum's owner or a collective admin).

---

## E2E steps

| Steps | What they check |
|---|---|
| T67.01–T67.11 | Deactivate, reactivate and purge, and their guards |
| T67.12–T67.17 | Which lists hide or badge a deactivated member |
| T67.18–T67.22 | Personal access token and calendar feed |
| T67.23–T67.25 | Deactivating a member with an approval waiting, and asking afterwards |
| T67.26–T67.29 | A deactivated admin's rights; the member's agent still answers |
| T67.30–T67.32 | Email from the member's proven address |
| T67.33–T67.35 | Notification deliveries |
| T67.36–T67.38 | A session token issued before deactivation |
| T67.39–T67.42 | Personal integrations, with a collective-owned one as the control |
| T67.43–T67.44 | The paused mark on forum and ticket connections, and replacing a paused forum connection with the collective's |
| T67.45–T67.49 | A deactivated member's proven handle: held, listed, released by an admin, proven by a colleague, and the reactivated member's link |

T67.39 to T67.42 need a gateway started with `SCHEDULE_POLL_INTERVAL=2s`.
