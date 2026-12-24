# Provisioning a collective into an installation

Runbook for adding a collective (c1, c2, …) to a **running installation** (ADR-0103). A
collective is a tenant — a realm + DNS name + `collectives` row + first owner — provisioned
into the shared stack. It is NOT a second box: one installation hosts many collectives.

Related runbooks:
- [cloud-bootstrap.md](cloud-bootstrap.md) — bringing up the installation itself (once)
- [realm-hardening.md](realm-hardening.md) — realm import posture and verify checklist
- [provision-partner.md](provision-partner.md) — realm-init / direct / invite modes
- [deploy-and-rollback.md](../change/deploy-and-rollback.md) — deploys, rollback, the B6 restore drill

---

## B6 gate — run before any real partner data

> **Before provisioning any real person's account or creating any real content,** run the
> pgBackRest restore drill (see [deploy-and-rollback.md](../change/deploy-and-rollback.md)). The restore
> must succeed, timed under 1 hour. If you cannot restore, you have no backup.

---

## What already exists vs what you create

The installation ships with capacity for its initial collectives baked in. Check which side of
the line your collective is on:

| Layer | c0 + c1 (initial) | c2+ (a NEW collective) |
|---|---|---|
| DNS A record | exists (Terraform) | add to `infra/terraform/providers/aws/` |
| Caddyfile host block | exists | add the hostname to the host line, redeploy |
| `OIDC_ISSUER_URLS` env | exists | append the new issuer in `/etc/collective/env` + cloud-init template |
| Realm JSON | generated (`COLLECTIVE_SLUGS` defaults to `c0 c1`) | set `COLLECTIVE_SLUGS` for gen-realms.sh |
| Realm imported | yes (first boot) | redeploy with the realm-import overlay — existing realms are skipped, the new one imports |

The steps below assume the realm is already imported and serving
`https://<hostname>/auth/realms/<slug>/.well-known/openid-configuration`.

## Prerequisites

- Installation healthy: `https://<hostname>/health` → 200.
- The provisioning tool, built static for the box:

  ```sh
  # from the repo, on your workstation
  cd tools/provision-partner
  GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/provision-partner-linux .
  scp /tmp/provision-partner-linux deploy@<box-ip>:/tmp/provision-partner
  ```

Every command below runs in
a throwaway container **inside the compose network**, fed by the box's own env-file — secret
values never pass through the operator's terminal:

```sh
sudo docker run --rm --network collective-prod_default \
  --env-file /etc/collective/env \
  -v /tmp/provision-partner:/pp:ro \
  ubuntu:24.04 /pp <subcommand> [flags]
```

## Steps (on the box)

### 1. Create the collective row

```sh
sudo docker run --rm --network collective-prod_default --env-file /etc/collective/env \
  -v /tmp/provision-partner:/pp:ro ubuntu:24.04 \
  /pp provision-collective --slug c1 --name "Display Name" \
  --hostname c1.collectives.eyelock.net
```

Idempotent (ON CONFLICT on slug); verifies after insert. **Copy the printed UUID** — step 3
needs it. `--hostname` is load-bearing: the web service routes request hosts to collectives
from this column.

### 2. Initialise the realm

```sh
sudo docker run --rm --network collective-prod_default --env-file /etc/collective/env \
  -v /tmp/provision-partner:/pp:ro ubuntu:24.04 \
  /pp realm-init --keycloak-base http://keycloak:8080/auth --realm c1
```

Sets `unmanagedAttributePolicy=ADMIN_EDIT` — the one thing a realm import cannot carry. Idempotent.
For a realm that has already run, also do
[the identity check](/runbooks/lifecycle/realm-hardening.md#a-realm-that-has-already-run).

### 3. Create the first owner

```sh
OUT=$(mktemp -d)   # only you can open it
sudo docker run --rm --network collective-prod_default --env-file /etc/collective/env \
  -v /tmp/provision-partner:/pp:ro \
  --user "$(id -u):$(id -g)" -v "$OUT:/out" \
  -e KEYCLOAK_BASE=http://keycloak:8080/auth \
  -e KEYCLOAK_REALM=c1 \
  -e OIDC_ISSUER_URL=http://keycloak:8080/auth/realms/c1 \
  ubuntu:24.04 \
  /pp direct --username <owner> --display-name "Owner Name" --email owner@example.com \
  --collective-id <UUID-from-step-1> --collective-slug c1 --collective-admin \
  --password-file /out/password
```

The generated password is written to the file, not printed. Store it immediately, then remove the
file (or pass `--password` instead of `--password-file`):

```sh
cat "$OUT/password"
rm -r "$OUT"
```

`--collective-admin` grants `collective.admin` in the same transaction as the partner rows.
The verify-after step confirms it. Every fresh collective's first owner needs this grant —
without it the admin console, agent management, nomination approval, and role management are
all unreachable.

Both env overrides exist because `/etc/collective/env` is written for the c0-default services:

- `KEYCLOAK_REALM` — the tool defaults to realm `c0`; the env-file does not set it.
- `OIDC_ISSUER_URL` — the env-file's value is **c0's** issuer; without the override the
  verify-after token mint asserts the wrong issuer and the provision fails (after rollback).

### 4. Restart web

```sh
sudo docker restart collective-prod-web-1
```

Web primes its hostname→collective map **once at startup**. Until restarted it serves the new
hostname with the fallback (c0) config — the symptom is the new collective's URL redirecting
to c0's login. (Known follow-up: periodic or signal-driven re-prime.)

### 5. Verify

- Open `https://c1.collectives.eyelock.net` in a **private window** (a normal window may hold
  a c0 session cookie — which session host-binding rightly rejects — or a cached redirect).
- Sign in as the new owner. An empty dashboard on the right hostname = provisioned.

## Inviting real people

The product path, run as the owner (struck from a contractor card, ADR-0077; invitees name
themselves at activation — no Keycloak steps for them):

```sh
sudo docker run --rm --network collective-prod_default --env-file /etc/collective/env \
  -v /tmp/provision-partner:/pp:ro \
  -e KEYCLOAK_BASE=http://keycloak:8080/auth \
  -e KEYCLOAK_REALM=c1 \
  -e OIDC_ISSUER_URL=http://keycloak:8080/auth/realms/c1 \
  -e REGISTRY_URL=http://registry:7101 \
  -e WEB_PUBLIC_URL=https://c1.collectives.eyelock.net \
  ubuntu:24.04 \
  /pp invite --owner <owner> --owner-user <owner> --owner-pass '<saved password>' \
  --card-name "Person Name" --card-contact person@example.com
```

Send the printed activation link to the invitee yourself, or configure outbound email first:

- **SES sandbox**: each recipient must be verified before the platform can email them —
  `aws sesv2 create-email-identity --email-identity person@example.com` (they click the
  verification mail). Production access removes this.
- **Notification sender**: in the collective's web UI as the owner — Collective admin → Spines →
  Credentials → add an **Email (SMTP)** credential (SES SMTP credentials from
  `ses_smtp_username`/`ses_smtp_password`), set From to `noreply@<hostname>`, then **Validate**
  and **Set as sender**. Each collective designates its own
  sender independently.
- Re-running `invite` with the same `--card-name` reuses the active card and mints a fresh
  single-use token — that is how a lapsed invite is re-sent.

## Failure modes

| Symptom | Cause | Fix |
|---|---|---|
| New host redirects to c0 | web booted before the collectives row existed | restart web (step 4) |
| Still redirects after restart | browser cache / c0 session cookie | private window |
| `direct` verify-after fails on issuer | env-file `OIDC_ISSUER_URL` is c0's | the `-e OIDC_ISSUER_URL` override (step 3) |
| `the minted token is missing/incorrect attributes` | realm-init not run on THIS realm | step 2 with the right `--realm` |
| Keycloak admin access needed | the commands here run from the box | use kcadm inside the container: `sudo docker exec -it collective-prod-keycloak-1 /opt/keycloak/bin/kcadm.sh ...` |
| Invite link shows c0's hostname on another collective | web renders links from the global `WEB_PUBLIC_URL` (#216) | hand-edit the host in the link before sending — the token is host-independent |
