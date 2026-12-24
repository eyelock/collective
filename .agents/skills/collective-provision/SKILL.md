---
name: collective-provision
description: Provisioning tenants into a running Collective installation — add a collective (realm + DNS + collectives row), create its first owner, grant collective admin, invite real people. Load this when provisioning collectives/partners on the prod box or debugging host-routing redirects.
metadata:
  last-verified: "2026-06-24"
  audit-issue: "317"
---

# Provisioning collectives and partners (prod box)

The canonical procedure is `docs/runbooks/lifecycle/c1-bootstrap.md` — read it first. This skill carries
the operational pattern and its gotchas.

## The happy path: declarative `converge` (ADR-0112)

You normally **do not run the manual walk below.** Declare the tenants a box should have in
the SSM manifest, and the box converges to it on every deploy (idempotent, self-healing):

1. Write `/collective/prod/COLLECTIVES_MANIFEST` (JSON) in SSM — one entry per collective
   (`slug`, `name`, `hostname`, optional `owner`, `seed:true` for c0 only). List **c0 first**
   (others copy its agent set). Owner *identities* live here; owner *passwords* do not.
2. Run `gen-secrets.sh` once (it puts the 6 demo passwords + boot secrets in SSM).
3. Deploy. `deploy.sh` → `provision.sh` reads the manifest, ensures an `OWNER_<SLUG>_PASSWORD`
   in SSM per owner (generated once), runs `provision-partner converge` (birth → harden →
   first-owner for each, idempotent), and restarts web. `provision-verify.sh` then asserts
   every declared collective exists + is host-routable, so a misroute fails the deploy.
4. Retrieve the generated passwords with **`show-credentials.sh`** (reads SSM with
   decryption — NOT a tofu output; values never transit your terminal's history or Claude):

   ```sh
   ./infra/prod/show-credentials.sh        # 6 demo personas + every collective owner
   ```

Adding a collective is then: edit the manifest in SSM → deploy (or `sudo /opt/collective/provision.sh "$(cat /opt/collective/VERSION)"`). The manual walk below is the **break-glass** path. See `docs/runbooks/lifecycle/provision-partner.md` for the manifest format + the `converge` mode.

## The invocation pattern (break-glass / one-off)

Keycloak and Postgres are NOT exposed on the box host. All provisioning runs in a throwaway
container inside the compose network, fed by the box's env-file (secrets never transit the
operator's terminal or Claude's context):

```sh
sudo docker run --rm --network collective-prod_default \
  --env-file /etc/collective/env \
  -v /tmp/provision-partner:/pp:ro \
  ubuntu:24.04 /pp <subcommand> [flags]
```

The binary is cross-compiled from the repo (`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build`
in `tools/provision-partner`) and scp'd to `/tmp/provision-partner` on the box.

## The walk (detail in the runbook)

1. `provision-collective --slug cN --name "…" --hostname cN.<domain>` — copy the printed UUID
2. `realm-init --keycloak-base http://keycloak:8080/auth --realm cN`
3. `direct --username <owner> … --collective-id <uuid> --collective-slug cN --password-file <path>`
4. Collective-admin grant — SQL INSERT into role_assignments (no API path for the FIRST admin
   by design; `direct --collective-admin` grants it)
5. `sudo docker restart collective-prod-web-1`
6. Verify in a private browser window

## Gotchas

- **`KEYCLOAK_REALM` + `OIDC_ISSUER_URL` must be overridden** (`-e` on docker run) for any
  realm other than c0 — the env-file carries c0's values and the tool's verify-after mint
  fails on the wrong issuer otherwise. KEYCLOAK_BASE needs the `/auth` context root.
- **Web primes host→collective routing ONCE at startup** — a new collective's hostname
  redirects to c0 until web restarts. Always step 5.
- **Browser carries the old state** — cached redirect or a c0 session cookie (host-binding
  rejects it correctly). Test in a private window before debugging the server.
- **The generated owner password is written to `--password-file`, never printed** — the maintainer
  reads and stores it; never have it pasted into the session.
- **Restore gate**: the pgBackRest restore drill must pass before partner data is loaded.

## What c0 vs c1 are (default layout)

- **c0** — the demo collective; gets the "day 60" seed (tools/demo-seed, ADR-0100). Its prod
  seeding needs a prod profile (generated persona passwords, box endpoints) — dev scenario
  uses `dev` passwords and localhost, never run it as-is against prod.
- **c1** — a standard collective; it has an owner and members arrive by invitation.
