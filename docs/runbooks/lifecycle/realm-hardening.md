# Production realm hardening

How the deployed Keycloak realm is locked down (Phase 5, Track B4), how to
import it on first boot, the one post-import step an import cannot carry, and how to verify it is
safe.

The platform has **separate dev and prod realm files**, both on the per-collective realm-name model (one realm per collective, named by slug — `c0`, `c1`, …):

| File | For | Users | Credentials | Registration | Brute force |
|---|---|---|---|---|---|
| `infra/keycloak/realm-c0.json`, `realm-c1.json` | **dev** (`make dev` / `make dev-c1`, the local acceptance overlay) | kai, noor, sam seeded in `c0` | `dev` passwords | off | off |
| `infra/prod/keycloak/realm-template-prod.json` (→ `realm-c0.json`, `realm-c1.json`, …) | **the deployed box** | **none** | **none** | **off** | **on** |

They are deliberately separate files, not one parameterised file with a "seed users?" toggle: a
toggle that *can* seed dev personas into prod is exactly the foot-gun B4 exists to remove. The dev
realm is never mounted on the box; the prod realm is never used locally except for the verification
run below.

---

## What the prod realm contains — and omits

**Omits (the hardening):**

- **No `users`** — the array is empty. No kai/noor/sam, no `dev` passwords, nothing to log in as
  until a Partner is provisioned (`tools/provision-partner`).
- **No dev credentials** anywhere in the file.

**Sets (the posture):**

- `registrationAllowed: false` — public self-signup is off (access is invitation-only). Confirmed live in the verification below.
- `resetPasswordAllowed: false`, `editUsernameAllowed: false` — no self-service password reset or
  username edits for invited accounts.
- `bruteForceProtected: true`, `failureFactor: 10`, `permanentLockout: false` — temporary lockout
  after 10 failed logins, max wait 900s. The dev realm leaves this off; prod turns it on.
- `sslRequired: "external"` — Keycloak requires HTTPS for all non-private-network requests (Caddy
  terminates TLS in front of it; box-internal admin traffic over the private bridge is exempt).

**Token lifetimes (reviewed, not copied):**

| Setting | Dev | Prod | Why |
|---|---|---|---|
| `accessTokenLifespan` | 1800s (30m) | **900s (15m)** | Shorter-lived access tokens shrink the window a leaked token is useful; 15m is long enough to avoid churn at this scale. |
| `ssoSessionIdleTimeout` | 3600s | **1800s (30m)** | An idle browser session re-authenticates sooner on the deployed box. |
| `ssoSessionMaxLifespan` | 36000s (10h) | 36000s (10h) | A full working day before a hard re-login; unchanged. |

**Clients (both carried in the import):**

- `collective-platform` — public, authorization-code + PKCE for the web app, **direct access grants
  enabled** (so `provision-partner` can mint a verify-after token *as* a freshly-created user). All
  three JWT-attribute mappers (`partner_id`, `partner_role`, `collective_id`) + the audience mapper
  are in the import — the JWT pipeline works on a fresh realm with no manual mapper setup.
- `mcp-inspector` — public PKCE, **direct access grants disabled** (auth-code + PKCE only), same
  three mappers.

---

## Parameterisation — no copy-pasted dev JSON

The one thing that legitimately varies between deployments is the client redirect URIs / web
origins (they embed the public domain, which is B3's). The realm file uses Keycloak's import-time
environment placeholders:

```json
"redirectUris": ["${KC_PARTNER_REDIRECT_URIS}"],
"webOrigins":   ["${KC_PARTNER_WEB_ORIGINS}"]
```

Keycloak resolves `${ENV}` placeholders while importing a realm. The B4 import overlay
(`infra/prod/compose.realm-prod.yml`) **always** sets both vars (with a localhost default), so the
import never sees an unresolved placeholder — we don't rely on Keycloak's default-fallback syntax.

| Variable | Set in | Deployed value | Local-verify default |
|---|---|---|---|
| `KC_PARTNER_REDIRECT_URIS` | `/etc/collective/env` (B3) | `https://<domain>/*` | `http://localhost:7500/*` |
| `KC_PARTNER_WEB_ORIGINS` | `/etc/collective/env` (B3) | `https://<domain>` | `http://localhost:7500` |

Comma-separate multiple values. Both are catalogued in `infra/prod/env.example`.

---

## First boot — import the realm

`compose.yml` keeps realm import **off** by default (the B4 invariant: prod must never silently
import a realm). The import is a deliberate, one-time opt-in via an overlay:

```sh
# On the box, for the FIRST boot only:
cd /opt/collective
docker compose -f compose.yml -f compose.realm-prod.yml up -d keycloak
```

The overlay adds `--import-realm`, mounts `infra/prod/keycloak` (the hardened realm — **not**
`infra/keycloak`, the dev realm), and supplies the redirect/origin substitutions. Keycloak imports
a realm only if it does not already exist, so leaving the overlay on across restarts is harmless
(re-imports are skipped) — but the steady-state command is the plain `compose.yml` with no import.

`KEYCLOAK_REALM_IMPORT` in the env-file is the **documented signal** for which posture is active; it
is intentionally not wired into the base command (a templated empty flag renders an arg Keycloak
rejects). Setting it `true` is the operator's note-to-self that this boot used the import overlay.

---

## The realm-init step — what the import cannot carry

A realm import sets everything on the **realm representation**. But
`unmanagedAttributePolicy=ADMIN_EDIT` lives on a *different* endpoint —
`/admin/realms/{realm}/users/profile`, the realm's user-profile config — and setting it on the realm
representation **400s**. Without it, the custom attributes
(`partner_id`/`partner_role`/`collective_id`) that `provision-partner` writes via the admin API are
**silently dropped**, and every provisioned user becomes a phantom: a Keycloak login the platform
rejects. `ADMIN_EDIT` lets administrators write those attributes and members not: they identify the
caller to the platform. Use no other value.

So one step runs once, after import, before the first Partner:

```sh
# On the box, inside the compose network (Keycloak publishes no port).
export KEYCLOAK_ADMIN_PASSWORD=$(sudo grep ^KEYCLOAK_ADMIN_PASSWORD= /etc/collective/env | cut -d= -f2-)
sudo --preserve-env=KEYCLOAK_ADMIN_PASSWORD docker run --rm --network collective-prod_default \
  -e KEYCLOAK_ADMIN_PASSWORD ghcr.io/eyelock/collective-provision-partner:<release-tag> \
  realm-init --keycloak-base http://keycloak:8080/auth
```

Output:

```
• realm "c0" unmanagedAttributePolicy → ADMIN_EDIT
• verify: realm "c0" lets administrators, not members, write custom attributes

✓ Realm "c0" is initialised for partner provisioning.
```

It is **idempotent** (a no-op if already ADMIN_EDIT) and **verifies its own result** (re-reads the
profile config). One tool owns Keycloak correctness — this is a `provision-partner` mode, not a
runbook `curl`, so there is one place the rule lives and one place it is tested.

> `provision-partner direct` also calls this inline before creating a user, so a single dev/ops
> `direct` run self-heals. `realm-init` exists for the `invite` path (which creates no
> Keycloak user but later admin-API writes still need the policy) and to make first-boot ordering
> explicit: import → realm-init → provision.

---

## A realm that has already run

Do this for every realm of an installation that was first set up before `ADMIN_EDIT` was required,
and before such an installation is brought back into service. Changing the policy does not change
values already stored, so it takes two steps, run once for each realm (the realm name is the
collective's slug). On the box, inside the compose network, with the tool built as in
[c1-bootstrap.md](/runbooks/lifecycle/c1-bootstrap.md):

```sh
# 1. set the policy
sudo docker run --rm --network collective-prod_default --env-file /etc/collective/env \
  -v /tmp/provision-partner:/pp:ro ubuntu:24.04 \
  /pp realm-init --keycloak-base http://keycloak:8080/auth --realm c0

# 2. compare every account with the database (changes nothing)
sudo docker run --rm --network collective-prod_default --env-file /etc/collective/env \
  -v /tmp/provision-partner:/pp:ro ubuntu:24.04 \
  /pp check-identities --keycloak-base http://keycloak:8080/auth --realm c0
```

`check-identities` exits non-zero and lists each difference. Read the list, then run it again with
`--repair`. See [check-identities](/runbooks/lifecycle/provision-partner.md#check-identities--compare-accounts-with-the-database).

---

## Admin console lockdown posture

- **Admin password** comes from the env-file: `KEYCLOAK_ADMIN_PASSWORD` is a `:?`-guarded
  interpolation in `compose.yml` (the stack refuses to start if it is unset). It is never defaulted
  to a real value and never echoed. `KEYCLOAK_ADMIN` defaults to `admin`.
- **No admin console from outside.** Production publishes no Keycloak port, and Caddy answers 404
  for the admin console and the `master` realm, so an SSH tunnel does not reach it. Administer with
  `kcadm.sh` inside the container:
  `sudo docker exec -it collective-prod-keycloak-1 /opt/keycloak/bin/kcadm.sh ...`

---

## Verify it is safe — the checklist

After first boot + realm-init, confirm the three invariants. On the box:

```bash
# On the box. Production publishes no Keycloak port and Caddy does not serve the admin
# API, so use kcadm inside the container, which already holds the admin password.
sudo docker exec -i collective-prod-keycloak-1 sh -s <<'EOS'
K=/opt/keycloak/bin/kcadm.sh
$K config credentials --server http://localhost:8080/auth --realm master \
  --user "${KEYCLOAK_ADMIN:-admin}" --password "$KEYCLOAK_ADMIN_PASSWORD" || exit 1

# (a) No dev users: each must print an empty list.
for u in kai sam noor; do
  echo "$u:"; $K get users -r c0 -q exact=true -q username=$u
done

# (b) registrationAllowed must be false, bruteForceProtected true.
$K get realms/c0 --fields registrationAllowed,bruteForceProtected,sslRequired
EOS
```

An error or blank output means the check did not run, not that it passed.

(c) is the throwaway account in the dry run below. The commands that follow use `$KC`, the base of
a local dry run; they do not reach a production box.

> **Local dry-run.** To rehearse the whole import + realm-init + provision path locally without a
> box — and without colliding with a running `make dev` session — bring the prod realm up on
> alternate ports (`18080` Keycloak, `15432` Postgres, `17xxx` services) with the verification
> overlay, then run the checks against `$KC=http://localhost:18080`:
>
> ```sh
> export COLLECTIVE_SIGNING_KEY_PEM="$(cat infra/dev/collective-signing.pem)"  # make dev-keys
> cd infra/prod
> docker compose -p collective-verifyb4 \
>   -f compose.yml -f compose.realm-prod.yml -f compose.verify-b4.yml \
>   --env-file env.verify-b4 up -d
> # ... run the checks below against http://localhost:18080 ...
> docker compose -p collective-verifyb4 \
>   -f compose.yml -f compose.realm-prod.yml -f compose.verify-b4.yml \
>   --env-file env.verify-b4 down -v   # tear down + drop the volume
> ```
>
> `env.verify-b4` + `compose.verify-b4.yml` are local-only verification scaffolding (dev-tier
> values, never deployed).

```sh
# Admin token (master realm).
TOKEN=$(curl -s -X POST "$KC/realms/master/protocol/openid-connect/token" \
  -d grant_type=password -d client_id=admin-cli \
  -d username=admin -d "password=$KEYCLOAK_ADMIN_PASSWORD" | jq -r .access_token)

# (a) NO dev users — kai/sam/noor must not exist. Expect empty arrays.
for u in kai sam noor; do
  curl -s "$KC/admin/realms/c0/users?exact=true&username=$u" \
    -H "Authorization: Bearer $TOKEN"
done

# (b) Registration is OFF — the realm flag and the public endpoint.
curl -s "$KC/admin/realms/c0" -H "Authorization: Bearer $TOKEN" \
  | jq '{registrationAllowed, bruteForceProtected, sslRequired}'
# registrationAllowed must be false. The public registration page must 4xx:
curl -s -o /dev/null -w '%{http_code}\n' \
  "$KC/realms/c0/protocol/openid-connect/registrations?client_id=collective-platform&response_type=code"

# (c) Attributes mint correctly — provision a throwaway, check its JWT, delete it.
provision-partner direct --username verify-throwaway \
  --display-name "Verify Throwaway" --email verify@example.com \
  --password-file ./verify-throwaway-password   # delete the file with the throwaway
#   → "verify: token carries partner_id=… partner_role=partner collective_id=…"
```

A green run shows: no seeded identities, registration disabled (flag false **and** the page 4xxs),
and the JWT attribute pipeline live end to end.

---

## How dev and prod realms relate

- **Same realm name** (`collective`) and **same client IDs** (`collective-platform`,
  `mcp-inspector`) so application config (`OIDC_ISSUER_URL`, `OIDC_CLIENT_ID`, `OIDC_AUDIENCE`) is
  identical across environments — only the issuer **host** changes.
- **Same three attribute mappers + audience mapper** so a token minted in either environment carries
  the claims `libs/auth` requires. The prod realm is the dev realm with the personas and dev
  passwords removed, brute-force/registration tightened, lifetimes shortened, and redirect URIs
  parameterised — not a different identity model.
- **Dev seeds users at import; prod provisions them at runtime.** Locally the realm import *is* the
  seed (kai/noor/sam, attributes and all). On the box there is no seed — `provision-partner` (invite
  for invitations, direct for the first owner) is the only way a user exists, and it sets the same
  `lastName` + three attributes the dev seed bakes in.

---

## References

- `infra/prod/keycloak/realm-template-prod.json` — the hardened realm template (expanded to `realm-c0.json` etc. by `gen-realms.sh`)
- `infra/prod/compose.realm-prod.yml` — the first-boot import overlay · `infra/prod/compose.yml`
  (import OFF by default) · `infra/prod/caddy/Caddyfile` (no admin route)
- `infra/prod/env.example` — `KC_PARTNER_REDIRECT_URIS` / `KC_PARTNER_WEB_ORIGINS` / `KEYCLOAK_*`
- [provision-partner.md](/runbooks/lifecycle/provision-partner.md) — `realm-init` / `direct` / `invite`
- [secrets-setup.md](/runbooks/lifecycle/secrets-setup.md) — `KEYCLOAK_ADMIN_PASSWORD`, OIDC config
- [containerized-acceptance.md](/runbooks/change/containerized-acceptance.md) — the dev-realm local run
- ADR-0010 (the three JWT attributes) · ADR-0075 / ADR-0076 (the single-VM deployment) ·
  ADR-0069 (lighter invites) · ADR-0077 (contractors are cards)
