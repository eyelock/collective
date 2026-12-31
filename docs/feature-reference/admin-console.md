# Tutorial 29: Collective admin console

A consolidated, collective-level admin home at `/admin` — members, agent
oversight, billing, and activity in one place. It is **read-mostly** and gated
by the `collective.admin` role. Distinct from your per-workspace
[Settings](./workspace-management.md) (which is partner-scoped) and from the
per-agent analytics dashboards (#5).

This console doesn't reinvent anything — it **aggregates** existing surfaces and
**links out** to the ones that already have a home (billing, analytics). The one
new thing it needs is a way to list *everyone* in the collective.

Collective admin, Partner invitations tab.

![Collective admin, Partner invitations tab](images/admin-console-admin-invitations.png)

Invite a Partner form.

![Invite a Partner form](images/admin-console-invite.png)

Collective admin, Platform tab listing platform model admins.

![Collective admin, Platform tab listing platform model admins](images/admin-console-admin-platform.png)

Collective admin list of user agents across the collective.

![Collective admin list of user agents across the collective](images/admin-console-admin-agents-user.png)

Collective admin model catalogue with rates and retire controls.

![Collective admin model catalogue with rates and retire controls](images/admin-console-admin-models.png)

Collective admin audit of recent ACL changes.

![Collective admin audit of recent ACL changes](images/admin-console-admin-audit.png)

Collective admin oversight of notification delivery routes.

![Collective admin oversight of notification delivery routes](images/admin-console-admin-channels.png)

Collective admin credentials tab under Spines.

![Collective admin credentials tab under Spines](images/admin-console-admin-credentials.png)

## The shape

- **Web page** at `/admin` — six sections:
  1. **Members** — every Partner + their *collective-scoped* roles (and grant/revoke admin — [ADR-0043](../architecture/adr/0043-role-assignment-is-permission-gated.md)).
  2. **Agents** — every agent + owner + classification + local/Partner-hosted runtime.
  3. **Channels** — every notification channel across the collective + a delivery-health rollup (`ok`/`failed`/`pending`).
  4. **Billing** — a link to the cost-distribution UI ([Tutorial 17](./billing-reports.md)), not a rebuild.
  5. **Collective activity** — the live, collective-wide per-Partner interaction rollup.
  6. **Audit** — the collective-wide **ACL** change trail (`acl_changes`, ADR-0019).
- **Registry endpoints** `GET /v1/admin/{members,channels,audit}` — collective-wide
  reads, each gated on `collective:admin` ([ADR-0046](../architecture/adr/0046-admin-console-channels-and-audit-surfaces.md), gate updated by [ADR-0088](../architecture/adr/0088-collective-admin-permission.md)).
- **Sidebar** — a `Collective → Admin` entry that appears **only** for admins.

### Why a new endpoint?

No existing route exposes *all* Partners to an admin. `GET /v1/workspaces` is
caller-visibility-scoped (public workspaces + the caller's own), so it's a leaky
proxy for "everyone in the collective." `GET /v1/admin/members` fills that gap
and is gated like everything else collective-level.

## Authorization — the console has its own permission

The console is gated on the `collective:admin` permission, held by the
`collective.admin` role ([ADR-0088](../architecture/adr/0088-collective-admin-permission.md)).
Historically it borrowed `billing:read` — [ADR-0033](../architecture/adr/0033-cost-distribution-model-and-billing-rbac.md)'s
role carried only `billing:*`, so [ADR-0042](../architecture/adr/0042-collective-admin-console-scope-and-web-gating.md)
made "can read billing" mean "is a collective admin". That overload is gone:
`billing:read` opens the cost surfaces and nothing else, so a custom
bookkeeper-style role can read costs without being handed the collective.

- The registry enforces `collective:admin` at collective scope on `/v1/admin/members`
  and returns **403** to non-admins ([ADR-0037](../architecture/adr/0037-services-check-rbac-via-registry-not-local-sql.md) — the registry is the authority).
- The web `/admin` page holds **no RBAC logic**: it calls the members endpoint
  and reflects the result — **403 → a clean "admins only" 403**, **200 → the
  console**. Exactly the pattern the [cost-distribution UI](./billing-reports.md)
  uses.

On a fresh stack **kai** is the seeded founding admin; **noor** and **sam** are
plain Partners.

## Walkthrough

Collective admin, Members tab with tier, admin and status controls.

![Collective admin, Members tab with tier, admin and status controls](images/admin-console-admin.png)

Boot the stack (`make dev`) and grab tokens for an admin and a non-admin:

```bash
source tests/e2e/lib.sh   # from the repository root; defines acquire_token
KAI_TOKEN=$(acquire_token kai dev)   # founding admin
SAM_TOKEN=$(acquire_token sam dev)   # plain Partner
```

### 1. Open the console (admin)

Log in at `http://localhost:7500` as **kai** and click **Admin** under the new
**Collective** sidebar group (it only shows because kai is an admin). You'll see
the four sections.

Or hit the endpoint that backs the Members section directly:

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" http://localhost:7101/v1/admin/members | jq
```

```json
{
  "members": [
    {"partner_id": "…0001", "username": "kai",  "roles": ["collective.admin"]},
    {"partner_id": "…0002", "username": "noor", "roles": []},
    {"partner_id": "…0003", "username": "sam",  "roles": []}
  ]
}
```

`roles` is the set of **collective-scoped** roles. Workspace roles
(`workspace.owner`/`co_admin`) are a per-workspace concern and live on each
workspace's Members page — they're deliberately not flattened in here.

### 2. A non-admin is denied

```bash
curl -s -o /dev/null -w '%{http_code}\n' \
  -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7101/v1/admin/members
# → 403
```

In the browser, sam has no **Collective** sidebar group at all, and navigating
straight to `/admin` renders a clean **403** "admins only" notice — never the
console tables.

### 3. Grant / revoke admin from the console

The **Members** table has an **Admin** column. Each non-admin Partner has a
**Make admin** button; each admin (other than you) has **Remove admin**. Both
confirm before acting, then forward to the registry's gated
`/v1/partners/{id}/roles` — the web app holds no RBAC of its own, it reflects
the registry's `200`/`403` (a `403` shows a soft "refused" banner). On success
you land back on `/admin` with a confirmation banner.

Two guard rails:

- **You can't remove your own admin role** from the console — the row shows
  `(you)` and `—` instead of a button, so a collective can't be stranded with no
  admin. (Granting/revoking *yourself* is still possible by API for break-glass.)
- The grant only takes for a caller who is already a collective admin — the
  endpoint is gated by `collective_admin:grant` ([ADR-0043](../architecture/adr/0043-role-assignment-is-permission-gated.md)), so the
  button on a non-admin's screen would get a `403` even if they forged the POST.

Under the hood, the console POSTs `role_slug=collective.admin`,
`scope_type=collective`; the registry **derives the collective scope from the
token** (ADR-0021/0043), so the web layer never needs the collective UUID and a
client can't redirect a grant at another collective.

Equivalently by API (what the buttons do):

```bash
SAM_ID="00000000-0000-0000-0000-000000000003"

# Grant — as an existing admin (kai). scope_id is derived from the token.
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"role_slug\":\"collective.admin\",\"scope_type\":\"collective\"}" \
  "http://localhost:7101/v1/partners/$SAM_ID/roles"

# Now sam gets 200 from /v1/admin/members, and his row shows the role.
curl -s -o /dev/null -w '%{http_code}\n' \
  -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7101/v1/admin/members
# → 200
```

Revoke it with `DELETE /v1/partners/$SAM_ID/roles/collective.admin?scope_type=collective`
and sam is locked out again. The
sidebar hint updates on his next login (it's probed once per session); the page
gate is live, so a stale hint never grants access.

### 4. Billing access without the keys (T29.14–T29.17)

Reading costs no longer implies running the collective. A custom role carrying
only `billing:read` — a bookkeeper — can open the cost surfaces but is denied
the console and the audit trail:

```bash
# A partner holding billing:read and nothing privileged:
curl -s -o /dev/null -w '%{http_code}\n' \
  -H "Authorization: Bearer $NOOR_TOKEN" http://localhost:7101/v1/billing/policy
# → 200 — costs are readable

curl -s -o /dev/null -w '%{http_code}\n' \
  -H "Authorization: Bearer $NOOR_TOKEN" http://localhost:7101/v1/admin/members
# → 403 — the console needs the admin permission, not the billing one
```

(There is no custom-role management surface yet; the executable twin stands the
role up directly in the database to prove the permission split.)

## Handles held by deactivated members

Under **Members**, this section lists the outside handles that deactivated members still hold proven: email, and handles proven on collective-owned integrations. **Release** ends the proof so that another member can prove the handle. Messages already credited stay with the member who held it, and past releases are listed below ([ADR-0144](../architecture/adr/0144-member-offboarding-deactivate-and-purge.md#external-handles-amended-2026-12-29)). The CLI has `collective member handles` and `collective member release-handle <id>`.

## Manual test plan

1. **Admin lands cleanly.** Log in as kai, click **Collective → Admin**. All
   four sections render; the activity table shows per-Partner interaction counts
   if any usage exists.
2. **Non-admin has no entry.** Log in as sam — no **Collective** group in the
   sidebar.
3. **Direct hit is a clean 403.** As sam, navigate to `/admin`. Expect the
   "admins only" notice and an HTTP 403, not the tables.
4. **Grant flips it live.** Grant sam `collective.admin`, log him in again — the
   **Admin** entry appears and the console opens.
5. **Grant/revoke from the table.** As kai, click **Make admin** on noor's row,
   confirm — banner says granted, noor's row shows the `collective.admin` pill
   and now offers **Remove admin**. Your own row shows `(you)` and no button.
6. **Billing is a link, not a rebuild.** The Billing section links to
   `/billing/policy`; it does not duplicate the policy form.
7. **Channels + audit are admin-gated.** The Channels table lists every
   Partner's channels with a delivery-health column; the Audit table lists
   recent ACL changes. As sam, `curl /v1/admin/channels` and `/v1/admin/audit`
   both return `403`.

E2E (`tests/e2e/29-admin-console.sh`) covers the API the console reflects: an
admin gets the members/channels/audit reads (a non-admin gets 403 on each), and
a grant/revoke flips access. The grant endpoint's own gating is covered by
`tests/e2e/22-billing-admin-rbac.sh` (a non-admin can't self-grant).

## What's NOT here

- **Audit beyond ACL changes.** The audit section shows ACL changes only: `acl_changes`
  ([ADR-0019](../architecture/adr/0019-acl-audit-snapshots-not-diffs.md)).
- **Channel management.** The channels section is read-only oversight; each
  Partner still configures their own channels.
- **Other mutating actions.** Grant/revoke of `collective.admin` ships, but
  suspending an agent, editing another Partner's workspace, etc. are still later
  slices behind the same gate.
- **Self-service break-glass.** You can't remove your *own* admin role from the
  console (anti-lockout); that path stays API-only.
- **Membership tiers.** Partner/Associate/Contractor tiers are a separate, later
  capability (#8). The console shows the roles that exist today
  (`collective.admin`), it doesn't invent new ones.
- **Rebuilt billing or analytics.** The console links to the cost-distribution
  UI and the dashboards rather than duplicating them.
- **Cross-collective / federation views.** A Partner sees only the collective
  they're logged into.

## Under the hood

- **Registry:** `services/registry/admin_http.go` — `GET /v1/admin/{members,channels,audit}`,
  all behind a shared `adminGate` (`collective:admin`), over the `aclStore`
  (`ListCollectiveMembers`, `ListCollectiveACLChanges`) and `channelStore`
  (`ListCollectiveChannels`) seams.
- **Held handles:** `services/registry/held_handles.go` — `GET /v1/admin/external-identities`,
  `POST /v1/admin/external-identities/{id}/release`, behind the same `adminGate`.
- **Web:** `services/web/handlers_admin.go` (`handleAdmin` + the
  `handleAdminGrant`/`handleAdminRevoke` POST handlers) + `templates/admin.html`;
  the sidebar entry in `templates/base.html` gates on the session's cached
  `IsCollectiveAdmin`, probed once at login.
- **Role gate:** the partner-roles collection requires `collective_admin:grant`
  (collective scope), with the scope derived from the token — `services/registry/rbac_http.go`
  (`requireRoleMgmtAuth`), [ADR-0043](../architecture/adr/0043-role-assignment-is-permission-gated.md).
- **Reused, not rebuilt:** `GET /v1/agents` (registry) for the agent table,
  `GET /v1/usage/distribution` (meter) for the activity rollup, and a link to
  `/billing/policy` for billing.

## Where to go next

- [Tutorial 17](./billing-reports.md) — the cost-distribution UI the Billing section links to.
- [Tutorial 14](./web-ui.md) — the broader web walkthrough; Admin is the newest sidebar group.
- [Tutorial 11](./workspace-management.md) — per-workspace Settings, the partner-scoped counterpart to this collective-scoped console.
