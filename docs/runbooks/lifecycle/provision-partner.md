# Provisioning a Partner

`tools/provision-partner` brings a person onto a Collective instance. It covers invitations and
direct provisioning. There are **four modes** — two identity paths plus the
collective-birth and first-boot realm steps that make them work:

| Mode | Who it is for | What it creates | Identity |
|---|---|---|---|
| `provision-collective` | Standing up a new collective (ADR-0103) | The `collectives` row **plus the full collective-agent set copied from c0** (ADR-0106): the constitutional trio (`concierge`, `agent-builder`, `onboarding-guide` — one shared instance each) and the demo templates (`tell-me-a-joke` open, `tell-me-a-secret` denied-by-default), all collective-owned with fresh UUIDs. Every partner-birth path copies the *template* set into the new member's workspace, so members never land on a blank page (#217/#222). | n/a — a DB-only birth step. See [provision-collective](#provision-collective--birth-a-collective). |
| `realm-init` | First boot of a fresh realm (B4) | Nothing — sets `unmanagedAttributePolicy=ADMIN_EDIT` on the realm's user-profile config (the one thing a realm import cannot carry). | n/a — a one-time realm correctness step. See [realm-init](#realm-init--first-boot-realm-step). |
| `invite` | People invited personally | An **invitation struck from a contractor card** (ADR-0077). Prints the self-named activation link. | The invitee names themselves on the public showcase; the gateway mints their **member session token** at activation (ADR-0069/0045). **No Keycloak user.** |
| `direct` | Dev / ops — a full Partner in one shot | A **Keycloak user** (lastName + 3 JWT attributes + password) **plus** the `partners` row / workspace / `workspace.owner` + `collective.member` grants / a copy of each current template agent (ADR-0095). Pass `--collective-admin` to also grant `collective.admin` — required for the first owner of a fresh collective. | A full Keycloak-backed Partner who logs in via OIDC. |

> **Pick `invite` for invited members.** It is the product path: Partner-mediated, lighter
> invite, self-named activation. `direct` is the dev/ops escape hatch for when you need a
> fully-formed Partner account immediately (e.g. the first owner of a fresh instance, or a test
> persona). Provisioning a persona by hand the `direct` way runs into six known failures; this
> tool encodes every fix (see [Failure modes](#failure-modes)).

The tool **verifies its own result** in both modes, so a botched provision is impossible to miss.

---

## Why a separate binary exists (the part that was never obvious)

The platform deliberately has **no runtime path that creates a tenant and its first owner from nothing.** Every in-product identity path works *from within* an existing collective — invitations mint Associates, nominations promote existing Associates. Nobody can invite the *first* owner of a brand-new collective (there's no one to do the inviting yet), and "mint an arbitrary admin from scratch" is not something you ever want as a product feature.

So that **genesis act** — the `collectives` row + starter agents (Postgres) + realm hardening (Keycloak) + first owner (a Keycloak user **and** the partners/workspace/grant rows) — lives here, in an ops tool, idempotent and verify-after, instead of fragile by-hand SQL + curl across three systems. That is the whole reason the binary exists: the codified "stuff you must do to bootstrap a tenant that the product itself has no button for."

## converge — reconcile all tenants to a manifest (ADR-0112)

`converge` is the **declarative front door.** Instead of running the modes below by hand for each collective, you declare the tenants a box should have in one manifest, and `converge` makes reality match it — **idempotently, on every deploy.** It does not reimplement anything: it drives `provision-collective` → `realm-init` → `direct` for each collective, treating an already-present collective/owner as the success case (skip). Same self-healing philosophy `render-config.sh` brings to config (#241).

It's wired into the deploy — `deploy.sh` runs `infra/prod/provision.sh` once the stack is healthy, which reads the manifest from SSM, runs `converge` as a throwaway container, then restarts web so it re-primes its host→collective routing.

**The manifest** lives in SSM at `/collective/prod/COLLECTIVES_MANIFEST` (JSON; per-box, so owner identities never enter the repo):

```json
{
  "collectives": [
    {"slug": "c0", "name": "Demo", "hostname": "c0.collectives.eyelock.net",
     "owner": {"username": "…", "email": "…", "display_name": "…"}, "seed": true},
    {"slug": "c1", "name": "Collective One", "hostname": "c1.collectives.eyelock.net",
     "owner": {"username": "…", "email": "…", "display_name": "…"}}
  ]
}
```

- `owner` is optional — a collective can be birthed + hardened before its first owner.
- `seed: true` opts a collective into the demo seed (**c0 only** — never a real collective).
- List the template collective (**c0**) first: the others copy its agent set.

**Owner passwords are NOT in the manifest.** `provision.sh` ensures one `OWNER_<SLUG>_PASSWORD` per declared owner in SSM (generating it the first time), passes it to `converge` via a mode-600 temp env-file (never the command line), and you retrieve it later with `show-credentials.sh`. So the manifest carries no secrets. Since converge provisions owners with `--force-password-reset`, that `OWNER_<SLUG>_PASSWORD` is a **one-time bootstrap secret** — the owner is forced to set their own password at first login.

**Editing the manifest is the trigger — no SSH needed.** After you change
`COLLECTIVES_MANIFEST` in SSM, the box's 5-minute autoupdate timer notices the new
manifest hash and runs `provision.sh` to converge (no redeploy, no version bump).
So the normal flow to add/edit a collective is: edit the SSM manifest, wait ≤5 min.

**Don't hand-edit the manifest JSON — use the helper** (run from your laptop with
AWS creds). It read-modify-writes the SSM manifest with strict validation and
*merges* (only the fields you pass change), so a stray newline or a dropped owner
can't happen:

```sh
infra/prod/manifest-add.sh --slug c2 --name "Collective Two" \
  --owner-username alex --owner-email alex@example.com   # hostname omitted → derived
infra/prod/manifest-add.sh --slug c2 --name "New Name"   # rename only; owner kept
infra/prod/manifest-add.sh --slug c2 --dry-run           # preview, write nothing
```

**Run it by hand** only if you don't want to wait for the timer (the version arg
is optional — it defaults to `/opt/collective/VERSION`):

```sh
sudo /opt/collective/provision.sh
```

Or drive the binary directly against a manifest file (`--manifest -` reads stdin):

```sh
cat manifest.json | docker run --rm -i --network collective-prod_default \
  --env-file /etc/collective/env -e OWNER_C1_PASSWORD=… \
  ghcr.io/eyelock/collective-provision-partner:<tag> \
  converge --manifest - --keycloak-base http://keycloak:8080/auth
```

---

## provision-collective — birth a collective

Births a collective on a shared installation (ADR-0103): inserts the `collectives` row and
seeds the **full collective-agent set copied from c0** (ADR-0106), with fresh UUIDs — never
the c0 fixed ones. Two kinds of collective-owned agent are copied:

- **Constitutional** (`is_template=false`) — one shared instance per collective, used by
  Partners and edited only by collective admins:
  - `concierge` — the collective's front door (ACL `open=full`)
  - `agent-builder` — guides building a plugin/agent (ACL `open=full`)
  - `onboarding-guide` — walks a new Partner through their first agent (ACL `open=full`)
- **Templates** (`is_template=true`) — copied into each partner's workspace at birth, where
  the partner owns and may completely change their copy:
  - `tell-me-a-joke` — ACL `open=full`: the "it just works" first interaction
  - `tell-me-a-secret` — ACL `open=denied`: the access-model lesson

Every partner-birth path (`direct` below, registry nomination-approve) copies the current
**template** set into the new partner's workspace; the constitutional trio stay as the
collective's single shared instances. The Admin → Agents "Seed templates to a partner" hatch
backfills members created before the templates existed.

```bash
provision-partner provision-collective \
  --slug c1 --name "Collective One" \
  --hostname c1.collectives.eyelock.net
```

```
• inserted collective "c1" (id …)
  id       : …
  slug     : c1
  name     : Collective One
  hostname : c1.collectives.eyelock.net
• seeded collective agent "agent-builder" (collective-owned, fresh UUID)
• seeded collective agent "concierge" (collective-owned, fresh UUID)
• seeded collective agent "onboarding-guide" (collective-owned, fresh UUID)
• seeded collective agent "tell-me-a-joke" (collective-owned, fresh UUID)
• seeded collective agent "tell-me-a-secret" (collective-owned, fresh UUID)
  agent : agent-builder (constitutional, id …, acl open=full)
  agent : concierge (constitutional, id …, acl open=full)
  agent : onboarding-guide (constitutional, id …, acl open=full)
  agent : tell-me-a-joke (template, id …, acl open=full)
  agent : tell-me-a-secret (template, id …, acl open=denied)

✓ Collective "c1" is ready — 5 collective agent(s); partner-birth paths will copy its 2 template(s).
```

**Idempotent** twice over: `ON CONFLICT DO NOTHING` on the collective slug, and by
`(collective_id, name)` on the agents — re-running against an existing collective seeds only
what is missing and never touches an agent a collective admin has since edited (the ACL rows
are only written for agents the run actually inserted). This is the repair/backfill path for a
collective born before the platform agents landed: re-run it and they appear.
Seeding c0 into itself is a no-op.

### Flags (provision-collective)

| Flag | Default | Meaning |
|---|---|---|
| `--slug` | (required) | collective slug, e.g. `c1` (lowercase alphanumeric + hyphens) |
| `--name` | (required) | display name |
| `--hostname` | (required) | fully-qualified hostname, e.g. `c1.collectives.eyelock.net` |
| `--id` | generated | UUID for the row; the c0 reserved UUID is refused |
| `--database-url` | `$DATABASE_URL` | Postgres |

---

## realm-init — first-boot realm step

A hardened prod realm imported on first boot
(`infra/prod/keycloak/realm-template-prod.json`, expanded to `realm-c0.json` etc. by `gen-realms.sh`) carries every attribute mapper and both clients,
but **not** `unmanagedAttributePolicy=ADMIN_EDIT` — that lives on the `/users/profile` endpoint, not
the realm representation, so an import cannot set it (setting it on the realm rep 400s). Without it,
custom attributes written via the admin API are silently dropped. Run this **once after first boot,
before the first Partner**. `ADMIN_EDIT` lets administrators write `partner_id`, `partner_role` and
`collective_id`, and members not; `realm-init`, `converge` and `direct` set it from any earlier value.

```bash
export KEYCLOAK_ADMIN_PASSWORD=...        # the realm admin password (never defaulted)
# The default base, http://localhost:8080, is for local development. On a production box run the
# container on the compose network and pass the in-network base:
provision-partner realm-init --keycloak-base http://keycloak:8080/auth
```

```
• realm "c0" unmanagedAttributePolicy → ADMIN_EDIT
• verify: realm "c0" lets administrators, not members, write custom attributes

✓ Realm "c0" is initialised for partner provisioning.
```

**Idempotent** (a no-op if already ADMIN_EDIT) and **verifies its own result** (re-reads the profile
config). `direct` mode also calls this inline, so a `direct` run self-heals; `realm-init` exists for
the `invite` path and to make first-boot ordering explicit. Full posture +
import/verify checklist: [realm-hardening.md](/runbooks/lifecycle/realm-hardening.md).

### Flags (realm-init)

| Flag | Default | Meaning |
|---|---|---|
| `--keycloak-base` | `$KEYCLOAK_BASE` or `http://localhost:8080` | Keycloak base |
| `--realm` | `$KEYCLOAK_REALM` or `c0` | realm to initialise |

---

## check-identities — compare accounts with the database

The platform takes a caller's identity from the token's `partner_id`: the account's `partner_id`
attribute, or the Keycloak user id when it has none. This mode reads every account in a realm and
compares that value with the `partners` row of the same username in the collective whose slug is the
realm name.

```bash
export KEYCLOAK_ADMIN_PASSWORD=...
# On a production box, inside the compose network; in local development drop --keycloak-base.
provision-partner check-identities --keycloak-base http://keycloak:8080/auth --realm c0            # report only
provision-partner check-identities --keycloak-base http://keycloak:8080/auth --realm c0 --repair   # correct what it reports
```

It lists every difference and every account with no `partners` row, and exits non-zero while any is
left, or while the realm's policy is not `ADMIN_EDIT`. `--repair` sets `partner_id` back to the
database value and ends that account's sessions; it refuses to run until `realm-init` has set the
policy. An account with no `partners` row is never changed: disable or delete it, or create its row.
An access token already issued stays valid until it expires.

### Flags (check-identities)

| Flag | Default | Meaning |
|---|---|---|
| `--keycloak-base` | `$KEYCLOAK_BASE` or `http://localhost:8080` | Keycloak base |
| `--realm` | `$KEYCLOAK_REALM` or `c0` | realm to check; also the collective slug |
| `--database-url` | `$DATABASE_URL` | Postgres |
| `--repair` | off | correct differences and end those accounts' sessions |

---

## invite mode — the invitation path

An invitation is struck **from a contractor card** (ADR-0077: a Contractor is a card, not a user;
bringing the card on board mints a durable Associate). You authenticate **as the inviting
Partner** — exactly as the web app does — and the registry takes caller + collective from the
forwarded token.

```bash
# Option A: you already have the inviting Partner's access token
provision-partner invite \
  --owner kai \
  --owner-token "$KAI_TOKEN" \
  --card-name "Priya Nadkarni" \
  --card-contact priya@example.com \
  --card-skills "budgeting,bookkeeping"

# Option B: mint the owner token here from Keycloak credentials (dev/ops)
provision-partner invite \
  --owner-user kai --owner-pass <kai-password> \
  --card-name "Priya Nadkarni" --card-contact priya@example.com
```

Or strike from an existing card:

```bash
provision-partner invite --owner kai --owner-token "$KAI_TOKEN" --card-id <card-uuid>
```

**Output** ends with the activation link:

```
✓ invitation <id> is pending (struck from card <id>)

Send this activation link to the invitee — they name themselves on it:

  http://localhost:7500/public?invite=<token>
```

The invitee opens that link, lands on the public showcase, picks their **own** username +
display name, and activates. That is the whole product flow — the tool does **not** pre-create
their identity.

**Verify-after:** the tool GETs the owner's invitations back and confirms the new one is
`pending` before printing the link. If the registry accepted the create but the invitation isn't
readable, the tool fails loudly instead of handing you a dead link.

**Idempotency:** `--card-name` reuses an existing *active* card of the same name rather than
creating a duplicate. Each `invite` run mints a fresh single-use token (re-running is how you
re-send).

### Flags (invite)

| Flag | Default | Meaning |
|---|---|---|
| `--owner` | `--owner-user` | the inviting Partner's workspace slug |
| `--owner-token` | — | the inviting Partner's Keycloak access token |
| `--owner-user` / `--owner-pass` | — | mint the owner token here via the direct grant |
| `--card-id` | — | strike from an existing card |
| `--card-name` | — | create a card (reused if one of the same name is active) |
| `--card-contact` / `--card-skills` | — | fields for a freshly-created card |
| `--ttl-hours` | `0` (registry default, 7 days) | invite lifetime |
| `--registry-url` | `$REGISTRY_URL` or `http://localhost:7101` | registry base |
| `--web-url` | `$WEB_PUBLIC_URL` or `http://localhost:7500` | base for the activation link |

---

## direct mode — the dev/ops path

Creates a full Keycloak Partner **and** the platform rows in one shot, then mints a token as the
new user to prove it.

```bash
export KEYCLOAK_ADMIN_PASSWORD=admin   # required; never defaulted to a real value
provision-partner direct \
  --username priya \
  --display-name "Priya Nadkarni" \
  --email priya@example.com \
  --password-file ./priya-password
```

**Output:**

```
• realm unmanagedAttributePolicy → ADMIN_EDIT (required for custom attributes)
• created Keycloak user "priya" (id <kc-id>) with lastName + 3 attributes
• provisioned partner <partner-id> + workspace <ws-id> + workspace.owner/collective.member grants + 2 template agent copies
• verify: token carries partner_id=<id> partner_role=partner collective_id=c0
• verify: partners row + workspace.owner + collective.member grants present

✓ Partner "priya" is live and verified.
  partner_id : <id>
  workspace  : <ws-id>

  password written to ./priya-password — store it, then delete the file
```

The tool never prints a password. Either supply one with `--password`, or give `--password-file`
and the tool generates one and writes it to that file, which only its owner can read. The file must
not exist yet, and it is removed if the Partner is not provisioned. Add
`--force-password-reset` to arm `UPDATE_PASSWORD` (after verify-after) so the user sets their own
password at first login — the generated/supplied one then works exactly once. `converge` sets this
for owners, so an `OWNER_<SLUG>_PASSWORD` is a one-time bootstrap secret, never the owner's
permanent password. (A proper token-mapped reset/set-password link, useful for everyone, is a
separate design phase.)

**What it sets — the known-failure checklist, automated:**

1. **`lastName`** — never empty. A free-form `--display-name` is split into first/last; a
   single-token name gets a stable placeholder surname (`Partner`). Keycloak rejects attribute
   writes on a user with an unset required profile field.
2. **`unmanagedAttributePolicy=ADMIN_EDIT`** — set on the realm first (idempotent). Without it,
   Keycloak 24 silently drops the custom attributes written via the admin API.
3. **The three JWT attributes** — `partner_id`, `partner_role=partner`, `collective_id` (the
   slug). The gateway fails closed without `partner_id` + `collective_id` (`libs/auth`).
4. **The role grants** — a `workspace.owner` `role_assignment` row on the new workspace plus the
   baseline `collective.member` grant at collective scope (the same grants the baseline seed,
   invitation-accept, and nomination-approve make). Pass `--collective-admin` to also grant
   `collective.admin` in the same transaction — required for the first owner of a fresh collective
   (without it the admin console, agent management, nomination approval, and role management are
   all unreachable). Template copies (ADR-0095) ride the same transaction.
5. **`partner_id` == the `partners` row id** — the link the whole identity rests on. The id is
   generated once and used in both the Keycloak attribute and the DB primary key.
6. **Verify-after** — a token is minted *as the new user* and its claims are checked; missing or
   mismatched attributes are a hard error naming exactly what is wrong.

**Idempotency:** if the Keycloak user **or** the `partners` row already exists, the tool refuses
cleanly and creates nothing. A failure provisioning the DB rows **rolls back the Keycloak user**,
so you never get a half-created login the platform rejects.

### direct mode writes the DB directly — and why

There is **no runtime endpoint** that provisions a full Partner: invitations mint *Associates*
(member tokens, no Keycloak user, no workspace), and nominations *promote an existing Associate*.
The `partners` / `workspaces` / `workspace.owner` rows for the founding personas are created in
the **baseline migration**, not by an API. So `direct` mode writes those three rows with the same
SQL the seed and nomination-approve use, inside one transaction.

> **Proposal (internal-only path):** if first-owner provisioning should become a supported
> operation rather than a tool reaching into the DB, the clean home is a registry
> `POST /v1/internal/partners` (call-token-gated, ADR-0031 internal trust) that runs exactly this
> transaction. That keeps the SQL behind the service that owns the schema. Deferred — `direct`
> mode is a dev/ops tool, and the `invite` path needs none of this. Flagged here so the
> duplication is a known, bounded decision.

### Flags (direct)

| Flag | Default | Meaning |
|---|---|---|
| `--username` | — (required) | new Partner username (`[a-z0-9_-]`) |
| `--display-name` | — | split into Keycloak first/last |
| `--email` | — (required) | new Partner email |
| `--password` | — | set a known password |
| `--password-file` | — (required without `--password`) | generate a password and write it to this new, owner-only file |
| `--collective-admin` | false | also grant `collective.admin` (use for the first owner of a fresh collective) |
| `--force-password-reset` | false | arm `UPDATE_PASSWORD` after verify-after, so the user sets their OWN password at first login and the supplied/generated password works exactly once (converge sets this for owners) |
| `--keycloak-base` | `$KEYCLOAK_BASE` or `http://localhost:8080` | Keycloak base |
| `--database-url` | `$DATABASE_URL` or the dev default | Postgres |
| `--collective-id` / `--collective-slug` | the founding collective (`c0`) | tenancy |

---

## platform-admin mode — the platform model admin

The platform model admin (ADR-0150) manages the LLM catalogue for every
collective: add, retire and replace models, set the platform default, and grant
the role to others. **No install has one until you grant it.** Run this once the
Partner exists:

```bash
provision-partner platform-admin --collective-slug c0 --username <username>
```

On a box, run the released image on the stack's network:

```sh
docker run --rm --network collective-prod_default --env-file /etc/collective/env \
  ghcr.io/eyelock/collective-provision-partner:<tag> \
  platform-admin --collective-slug c0 --username <username>
```

It needs `DATABASE_URL` only (or `--database-url`), is safe to re-run, and
records the grant in the platform audit trail. The grant belongs to that one
account in that one collective; someone who works from two collectives needs
two. After the first, an admin can grant others from **Admin → Platform**.

The development and e2e stacks grant `kai` in `c0` this way
(`tools/dev/seed-platform-admin.sh`, run by `make dev-infra`,
`make dev-detached` and `make test-e2e`).

### Upgrading an install that already has grants

The upgrade ties each grant to one account and removes the role from anyone it
cannot tie:

- the `kai` grant that earlier versions created at install is removed;
- a grant is kept only when exactly one partner, across all collectives, has
  that username. Otherwise it is dropped.

After upgrading, run `platform-admin` for whoever should hold the role. To see
the grants you have before upgrading:

```sql
SELECT a.username, a.granted_by, count(p.id) AS partners_with_that_username
FROM platform_model_admins a LEFT JOIN partners p ON p.username = a.username
GROUP BY a.username, a.granted_by;
```

---

## Prerequisites

- **invite:** a reachable registry (`REGISTRY_URL`) + Keycloak (for `--owner-user` token mint),
  and the inviting Partner must hold `network:invite` / `network:manage` on their own workspace
  (a workspace owner does). The web base URL is only used to print the link.
- **direct:** a reachable Keycloak admin endpoint (`KEYCLOAK_ADMIN` / `KEYCLOAK_ADMIN_PASSWORD`,
  master realm) **and** Postgres (`DATABASE_URL`). Bring infra up with `make dev-infra` if it is
  down.

All endpoint/credential defaults follow [secrets-setup.md](/runbooks/lifecycle/secrets-setup.md). No secret
(admin password, owner token) is ever defaulted to a real value or written to logs.

---

## Failure modes

| Symptom | Cause | What the tool does |
|---|---|---|
| `KEYCLOAK_ADMIN_PASSWORD is required` | direct mode without the admin password | refuses before any write |
| `keycloak user "x" already exists` | re-run on an existing user | refuses, creates nothing |
| `partner "x" already exists` | re-run after the DB rows exist | refuses, creates nothing |
| `the minted token is missing/incorrect attributes` | the attribute mappers did not fire (usually `unmanagedAttributePolicy` not ADMIN_EDIT, or the client lost its mappers) | hard error after auto-rollback — this is a known failure, caught |
| `provision partner rows failed, rolled back the Keycloak user` | DB write failed mid-provision | Keycloak user is deleted; nothing half-created |
| `invitation created but verify-after failed` | registry accepted the create but the invitation isn't readable | hard error — you are not handed a dead link |
| `the collective refused the invitation` / `missing permission` | the owner token lacks `network:invite` | check the inviting Partner owns the workspace |

---

## References

- ADR-0077 (contractors are cards, Associates are durable — invitations are bring-on-board)
- ADR-0069 (lighter invites, self-named activation) · ADR-0045 (member session token)
- ADR-0010 (the three JWT attributes) · `libs/auth` (what the gateway requires)
- [secrets-setup.md](/runbooks/lifecycle/secrets-setup.md) · [dev-setup.md](/runbooks/dev/dev-setup.md)
- `tools/migrate/migrations/00001_baseline.sql` (the seed pattern `direct` mode mirrors)
