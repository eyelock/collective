# Cloud bootstrap — c0 bring-up on AWS

Step-by-step operator runbook for the first Collective deployment. Follow Phases 0–7 in order. Every command is paste-ready; every expected output is shown.

Related runbooks (go deeper when noted):
- [deploy-and-rollback.md](../change/deploy-and-rollback.md) — steady-state deploys, rollback, pipeline
- [realm-hardening.md](realm-hardening.md) — realm import posture, verify checklist
- [provision-partner.md](provision-partner.md) — realm-init / direct / invite modes
- [secrets-setup.md](secrets-setup.md) — full variable catalogue, blast-radius table

---

## Phase 0 — Prerequisites

Everything here is irreducibly manual. Nothing else in this runbook runs without it.

### 0.1 AWS credentials

```bash
aws sts get-caller-identity
```

If expired: `aws configure` (access key + secret) or `aws sso login`. The call must succeed
before proceeding.

```json
{
    "UserId": "AIDAIOSFODNN7EXAMPLE",
    "Account": "123456789012",
    "Arn": "arn:aws:iam::123456789012:user/<iam-user>"
}
```

Save the account ID — you need it in Phase 1.

### 0.2 SSH keypair

Generate once. The `.pub` content goes into `prod.tfvars` in Phase 3.

```bash
ssh-keygen -t ed25519 -C collective-deploy -f ~/.ssh/collective_deploy
cat ~/.ssh/collective_deploy.pub
# ssh-ed25519 AAAA... collective-deploy
```

### 0.3 Your current IP (for SSH allowlist)

```bash
curl -s https://checkip.amazonaws.com
# 203.0.113.42
```

### 0.4 GitHub PAT (GitHub repo provisioning)

Fine-grained token on org `eyelock` with:
- `Contents`: read + write
- `Administration`: read + write
- `Webhooks`: read + write

```bash
export GITHUB_TOKEN=github_pat_...
```

### 0.5 Domain

Decide the subdomain for c0, e.g. `collective.eyelock.net`. You need registrar access
(login + ability to create NS records) for the delegation step in Phase 3.

### 0.6 SES: sandbox vs production access

**Sandbox** (the default): SES delivers only to verified addresses. Verify each invitee's
email in Phase 4 (one AWS CLI call each; they click a link). Zero wait, no request needed.

**Production access**: removes the verified-recipients requirement. Request via SES console →
"Request production access" — takes ~24 hours. Request it only if you need to send
to unverified recipients on day one.

For the Phase 5 exit signal (invite → activate → see an answer), sandbox + verified addresses is
sufficient.

### 0.7 Optional — inbound email

Outbound-only (SES) is enough for this runbook. Replying to a notification by email needs a mailbox
the platform can poll over IMAP, with plus-addressing, which SES alone does not give. This runbook
does not set one up (see [known gaps](#known-gaps--follow-ups)); members answer in the web UI.

---

## Phase 1 — State bucket (bootstrap — once per AWS account)

> **Run once.** If `collective-archive-<ACCOUNT_ID>` already exists in S3, skip to Phase 2.

The bootstrap root creates the S3 bucket that holds all Terraform state **and** the pgBackRest
WAL archive. It runs with local state (no backend block) to break the chicken-and-egg.

```bash
cd infra/terraform/bootstrap

# Pass the region you will use for everything:
tofu init
tofu apply -var="region=us-east-1"
```

Expected output (two buckets — archive + tfstate, ADR-0111):

```
Apply complete! Resources: 8 added, 0 changed, 0 destroyed.

Outputs:
  archive_bucket = "collective-archive-123456789012"
  tfstate_bucket = "collective-tfstate-123456789012"
```

> `tofu` must be installed: `brew install opentofu`. Terraform 1.5.7 is wire-compatible for
> offline `validate`, but use `tofu` for `apply`.

---

## Phase 2 — How secrets work now (no tfvars secrets)

Secret VALUES are **not** generated here, and there is no `secrets.auto.tfvars`
(#249, ADR-0110). Terraform owns the secret **infrastructure** — the KMS key + the
box IAM — and the boot-trust **values** are written out-of-band to SSM with
`aws ssm put-parameter`. That can only happen **after** `tofu apply` creates the KMS
key, so secret generation runs in **Phase 3.5**, after apply. The per-secret
`put-parameter` commands are catalogued in `secrets.auto.tfvars.example`;
`infra/prod/gen-secrets.sh` runs them all in one go.

Nothing to do in this phase except confirm you have `openssl` and the `aws` CLI on
PATH. Continue to Phase 3.

---

## Phase 3 — Apply box + SSM + DNS + SES

Each box has a committed `<installation>.tfvars` (for example `prod.tfvars`) — pass it
explicitly; there is no auto-loaded `terraform.tfvars` (ADR-0111). For a NEW box, copy the
template:

```bash
cd infra/terraform/providers/aws
cp terraform.tfvars.example prod.tfvars   # new installations only; prod.tfvars is committed
```

Edit `prod.tfvars` (the SSH key stays in `prod.local.tfvars`, below):

```hcl
region            = "us-east-1"

allowed_ssh_cidrs = ["203.0.113.42/32"]                      # from Phase 0.3
enable_dns        = true
domain            = "collective.eyelock.net"                 # from Phase 0.5
```

`enable_ssm = true` lives in `prod.tfvars` (committed). There are **no** secret vars to
pass — the boot-trust values are written to SSM in Phase 3.5, after this apply creates the KMS
key (#249, ADR-0110).

To enable SES, add to `prod.tfvars`:

```hcl
enable_ses             = true
ses_notification_email = "noreply@collective.eyelock.net"
```

### Create `prod.local.tfvars`

Three values stay out of git, so `prod.tfvars` holds placeholders for them and variable
validation rejects a placeholder. Create the git-ignored `prod.local.tfvars` from its template
and pass it after `prod.tfvars` on every plan and apply, so its values win:

```bash
cp prod.local.tfvars.example prod.local.tfvars
```

Fill in each value from the live infrastructure, and never paste a real value into a committed file:

| Variable | Where the value comes from |
|---|---|
| `subnet_id` | the box's current subnet: `tofu state show aws_instance.box` (the `subnet_id` line) |
| `dns_target_ip` | the box's public IP: the `public_ip` output, or `tofu state show aws_instance.box` |
| `ssh_public_key` | the contents of `~/.ssh/collective_deploy.pub` (Phase 0.2), byte for byte |

If the file is missing or a value is still a placeholder, `tofu plan` fails on the validation
message that names `prod.local.tfvars`. It does not plan a replacement of the box.

### Init with the S3 backend

`backend.tf` hardcodes only the region; the tfstate bucket name and the per-box key ride
a git-ignored `prod.backend.hcl` (`key = aws/prod/box.tfstate`, ADR-0111), copied from
`prod.backend.hcl.example` with `bucket` set to the `tfstate_bucket` output:

```bash
cp prod.backend.hcl.example prod.backend.hcl
tofu init -backend-config=prod.backend.hcl
```

Expected:

```
Initializing the backend...
Successfully configured the backend "s3"!
```

### Plan and apply

```bash
tofu plan  -var-file=prod.tfvars -var-file=prod.local.tfvars
tofu apply -var-file=prod.tfvars -var-file=prod.local.tfvars
```

**→ MANUAL: Save all outputs now** before the terminal scrolls:

```
Outputs:
  public_ip          = "1.2.3.4"
  ssh_command        = "ssh deploy@1.2.3.4"
  bucket_name        = "collective-archive-123456789012"
  bucket_endpoint    = "https://s3.us-east-1.amazonaws.com"
  zone_id            = "Z1ABCDEFGHIJKL"
  zone_nameservers   = ["ns-123.awsdns-45.com", "ns-456.awsdns-67.net", ...]
  ssm_prefix         = "/collective/prod"
  secrets_kms_key_arn = "arn:aws:kms:us-east-1:123456789012:key/..."
  box_instance_profile = "collective-box"

# If SES is enabled:
  ses_smtp_host      = "email-smtp.us-east-1.amazonaws.com"
  ses_smtp_port      = 587
  ses_smtp_username  = "AKIAIOSFODNN7EXAMPLE"
  ses_smtp_password  = "<derived SES SMTP password>"
```

### 3.5 Generate + stage secrets in SSM (after apply)

The KMS key now exists, so write the boot-trust secrets out-of-band into SSM
(#249, ADR-0110). For a fresh install, one command does all of them:

```bash
cd infra/prod
./gen-secrets.sh --dry-run    # preview: prints the put-parameter commands, writes nothing
./gen-secrets.sh              # generates + put-parameters: root key, signing PEM, DB/KC
                              # passwords, pgBackRest cipher, 6 demo passwords
```

> 🔴 **Escrow every value gen-secrets.sh prints, before continuing.**
> `COLLECTIVE_ROOT_KEY` and `PGBACKREST_REPO1_CIPHER_PASS` are catastrophic-loss
> secrets — no recovery path if lost. The cipher is now in SSM too (the box reads
> it from there). See [secrets-setup.md — Blast radius](secrets-setup.md).

Operator-supplied secrets are NOT generated by the script — set them by hand if
needed (commands in `secrets.auto.tfvars.example`):

```bash
REGION=us-east-1; PREFIX=/collective/prod; KEY=alias/collective-secrets
# Optional — live LLM calls (canned responses if absent):
aws ssm put-parameter --region "$REGION" --name "$PREFIX/ANTHROPIC_API_KEY" \
  --type SecureString --key-id "$KEY" --value "sk-ant-..."
# Release tarball downloads (autoupdate.sh):
aws ssm put-parameter --region "$REGION" --name "$PREFIX/GITHUB_DEPLOY_TOKEN" \
  --type SecureString --key-id "$KEY" --value "<fine-grained PAT, contents:read>"
```

**→ MANUAL (long pole): NS delegation at the registrar.**

Log into the registrar for `eyelock.net`. Create an NS record:

```
Name:   collective.eyelock.net
Type:   NS
Value:  <all four nameservers from zone_nameservers above>
TTL:    300
```

Propagation is typically 5–15 minutes but can take up to 48 hours. Proceed with Phase 4 (SES
verification) and Phase 5 setup while waiting — the stack can come up before DNS resolves; Caddy
will obtain its TLS cert once DNS propagates.

**Save the SES SMTP credentials** (if SES is enabled) — you paste them in Phase 6.4.

---

## Phase 4 — Verify DNS + SES

Run these in parallel with Phases 5.1–5.4 while waiting for DNS propagation.

### DKIM verification (SES — takes ~5 min after apply)

```bash
aws sesv2 get-email-identity --email-identity collective.eyelock.net \
  --query 'DkimAttributes.Status'
# Wait for: "SUCCESS"
```

### DNS propagation check (poll until the box IP appears)

```bash
dig +short collective.eyelock.net @8.8.8.8
# Returns nothing until NS delegation propagates.
# Returns "1.2.3.4" when ready.
```

### Verify SES sandbox recipients

If using SES sandbox (not production access), every recipient email must be verified. Run once
per invitee — they receive a verification email and must click the link:

```bash
aws sesv2 create-email-identity --email-identity person@example.com
```

> You can skip this step for addresses you have already verified in SES.

---

## Phase 5 — Deploy the stack

### 5.1 SSH onto the box

```bash
$(cd infra/terraform/providers/aws && tofu output -raw ssh_command)
# Equivalent: ssh deploy@<public_ip>
```

Expected first login:

```
Welcome to Ubuntu 24.04.x LTS
deploy@ip-10-0-0-1:~$
```

### 5.2 Copy compose and runtime files to the box

Run from your local machine (repo root):

```bash
DEPLOY_HOST=$(cd infra/terraform/providers/aws && tofu output -raw public_ip)

# Create the working directory on the box:
ssh deploy@$DEPLOY_HOST "sudo mkdir -p /opt/collective && sudo chown deploy:deploy /opt/collective"

# Copy prod stack files:
scp infra/prod/compose.yml            deploy@$DEPLOY_HOST:/opt/collective/compose.yml
scp infra/prod/compose.realm-prod.yml deploy@$DEPLOY_HOST:/opt/collective/compose.realm-prod.yml
scp infra/prod/fetch-secrets.sh       deploy@$DEPLOY_HOST:/opt/collective/fetch-secrets.sh
scp infra/prod/deploy.sh              deploy@$DEPLOY_HOST:/opt/collective/deploy.sh
scp -r infra/prod/caddy               deploy@$DEPLOY_HOST:/opt/collective/caddy
scp -r infra/prod/keycloak            deploy@$DEPLOY_HOST:/opt/collective/keycloak

# Make scripts executable:
ssh deploy@$DEPLOY_HOST "chmod +x /opt/collective/deploy.sh /opt/collective/fetch-secrets.sh"
```

### 5.3 Write the env-file

On the box, create the base env-file. The SSM-sourced secrets (root key, signing PEM, DB
password, KC admin password, **and the pgBackRest cipher** — all written in Phase 3.5) overwrite
the placeholders when `fetch-secrets.sh` runs. You only substitute the non-secret bucket name.

```bash
# On the box — get this value first:
#   BUCKET: from tofu output -raw bucket_name  (e.g. collective-archive-123456789012)
# The pgBackRest cipher is SSM-sourced now (#249) — leave its placeholder; the shim fills it.

sudo mkdir -p /etc/collective
sudo tee /etc/collective/env > /dev/null << 'ENVEOF'
# Generated by cloud-bootstrap runbook — Phase 5.3.
# SSM-sourced secrets overwrite the PLACEHOLDER lines when deploy.sh runs.
# Non-secret config is permanent here.

# --- Keycloak / OIDC ---
OIDC_ISSUER_URL=https://collective.eyelock.net/auth/realms/c0
OIDC_AUDIENCE=collective-platform
OIDC_CLIENT_ID=collective-platform
# COLLECTIVE_ISSUER must equal GATEWAY_PUBLIC_URL — the gateway mints
# iss=GATEWAY_PUBLIC_URL and the registry refuses to boot on skew (#218).
COLLECTIVE_ISSUER=https://collective.eyelock.net
COLLECTIVE_JWKS_BASE_URL=http://gateway:7100
KEYCLOAK_ADMIN=admin
KEYCLOAK_REALM_IMPORT=false
KC_PARTNER_REDIRECT_URIS=https://collective.eyelock.net/*
KC_PARTNER_WEB_ORIGINS=https://collective.eyelock.net

# --- Service mesh ---
GATEWAY_PORT=7100
GATEWAY_URL=http://gateway:7100
GATEWAY_PUBLIC_URL=https://collective.eyelock.net

REGISTRY_PORT=7101
REGISTRY_URL=http://registry:7101
REGISTRY_PUBLIC_URL=https://collective.eyelock.net
REGISTRY_GIT_URL=https://collective.eyelock.net

METER_PORT=7300
METER_URL=http://meter:7300
METER_PUBLIC_URL=https://collective.eyelock.net

NOTIFIER_PORT=7400

WEB_PORT=7500
WEB_PUBLIC_URL=https://collective.eyelock.net

CONCIERGE_PORT=7200
CONCIERGE_URL=http://concierge:7200
CONCIERGE_PUBLIC_URL=https://collective.eyelock.net

COLLECTIVE_MCP_URL=http://collective-mcp:7201
COLLECTIVE_MCP_PORT=7201

DOCS_DIR=/docs

# --- Caddy ---
CADDY_DOMAIN=collective.eyelock.net
CADDY_ACME_EMAIL=ops@collective.eyelock.net

# --- Retention ---
DEMAND_RETENTION_SWEEP_SECONDS=3600
FORUM_RETENTION_DAYS=180
FORUM_RETENTION_SWEEP_SECONDS=3600
NOTIFIER_POLL_INTERVAL=500ms

# --- DB (password placeholder — SSM overwrites on deploy) ---
DATABASE_URL=postgres://collective:PLACEHOLDER@postgres:5432/collective?sslmode=disable

# --- pgBackRest --- bucket below; cipher + repo config are SSM-delivered ---
PGBACKREST_REPO1_TYPE=s3
PGBACKREST_REPO1_PATH=/pgbackrest
PGBACKREST_REPO1_S3_BUCKET=collective-archive-CHANGE_ME_ACCOUNT_ID
PGBACKREST_REPO1_S3_ENDPOINT=s3.us-east-1.amazonaws.com
PGBACKREST_REPO1_S3_REGION=us-east-1
PGBACKREST_REPO1_CIPHER_TYPE=aes-256-cbc
# PGBACKREST_REPO1_CIPHER_PASS: SSM-sourced (#249) — fetch-secrets.sh fills it. Do not paste.
BACKUP_TIME=03:30
PGBACKREST_REPO1_RETENTION_FULL=7
ENVEOF
sudo chmod 600 /etc/collective/env
```

**→ MANUAL: Substitute the bucket name** (the cipher is SSM-sourced — no paste):

```bash
# On the box:
BUCKET="collective-archive-$(aws sts get-caller-identity --query Account --output text)"
# Or paste from your tofu output notes.

sudo sed -i "s/collective-archive-CHANGE_ME_ACCOUNT_ID/${BUCKET}/" /etc/collective/env
```

Verify the substitutions landed:

```bash
sudo grep PGBACKREST_REPO1_S3_BUCKET /etc/collective/env
sudo grep PGBACKREST_REPO1_CIPHER_PASS /etc/collective/env
# Neither should show CHANGE_ME.
```

### 5.4 How the deploy is triggered (SSM)

There is nothing to configure in GitHub Actions. The box converges on its own: `autoupdate.sh`
(a systemd timer) polls SSM every 5 minutes and runs `deploy.sh --channel` when a channel's
`DESIRED_VERSION` changes (ADR-0163). You build the images (next step) and set the parameter.

### 5.5 Cut a tag, then point a channel at it

The release workflow builds every service image (see
[deploy-and-rollback.md#which-images](/runbooks/change/deploy-and-rollback.md#which-images)) and
pushes them to GHCR. Cut the tag — an `-rc` off `develop` (or a hotfix branch) for the edge channel,
a stable tag from `main` for prod:

```bash
git tag v0.6.0-rc.1
git push origin v0.6.0-rc.1

# Monitor the image build:
gh run list --workflow=release.yml --limit 1
gh run watch
```

When the images are green, converge the channel:

```bash
aws ssm put-parameter --region us-east-1 \
  --name "/collective/edge/DESIRED_VERSION" --value "v0.6.0-rc.1" --type String --overwrite
# edge/c0 for an -rc; /collective/prod/DESIRED_VERSION for a stable tag on prod/c1+
```

See [channel-promotion.md](/runbooks/change/channel-promotion.md) for the full flow.

### 5.6 First boot: import the prod realm

> **One-time only.** The plain `compose.yml` keeps realm import off by default (B4 invariant: prod
> must never silently import a realm). Use the import overlay exactly once for the first boot.

```bash
# On the box:
cd /opt/collective

# Bring Keycloak up with the import overlay:
SECRET_SOURCE=ssm KEYCLOAK_REALM_IMPORT=true \
  docker compose \
    -f /opt/collective/compose.yml \
    -f /opt/collective/compose.realm-prod.yml \
    --env-file /etc/collective/env \
    up -d keycloak

# Wait for Keycloak to become healthy:
docker compose -f /opt/collective/compose.yml logs -f keycloak
# Look for: "Keycloak 24.x.x ... started"
```

Then run the post-import step that an import cannot carry:

> **Use `v0.9.0` or later for every `collective-provision-partner` command** (here, 6.1 and 6.2).
> Replace `<release-tag>` with it. Every image up to `v0.8.0` sets the unmanaged attribute policy
> to `ENABLED`, which lets members edit the attributes that identify them (see
> [realm-hardening.md](realm-hardening.md)), and most do so without any error. The oldest default
> to realm `collective` and fail with a 404 instead.

```bash
# On the box — get the admin password from the env-file (written by fetch-secrets.sh):
export KEYCLOAK_ADMIN_PASSWORD=$(sudo grep ^KEYCLOAK_ADMIN_PASSWORD= /etc/collective/env | cut -d= -f2-)

# -e with no value passes the exported variable without putting it on the command line.
docker run --rm --network collective-prod_default -e KEYCLOAK_ADMIN_PASSWORD \
  ghcr.io/eyelock/collective-provision-partner:<release-tag> \
  realm-init \
  --keycloak-base http://keycloak:8080/auth
```

Expected output:

```
• realm "c0" unmanagedAttributePolicy → ADMIN_EDIT
• verify: realm "c0" lets administrators, not members, write custom attributes

✓ Realm "c0" is initialised for partner provisioning.
```

Now bring up the full stack:

```bash
# Full deploy. deploy.sh self-heals canonical config first, so it sets
# KEYCLOAK_REALM_IMPORT=false (and every issuer/URL/port) from render-config.sh —
# no manual sed needed (#241). Then: fetch-secrets → self-heal → goose up →
# stack up → health poll → verify gate.
SECRET_SOURCE=ssm /opt/collective/deploy.sh <release-tag>
```

> cloud-init writes only the **bootstrap-minimum** env (secrets + declared inputs
> like `INSTALLATION_DOMAIN`); the first `deploy.sh` derives and writes the
> canonical, non-secret config (#241). So the env-file looks sparse until the
> first deploy — that is expected.

Expected final output:

```
==> Summary
SERVICE         STATE     HEALTH    IMAGE
postgres        running   healthy   ...
keycloak        running   healthy   ...
registry        running   healthy   ...
gateway         running   healthy   ...
logger          running             ...
meter           running   healthy   ...
notifier        running   healthy   ...
collective-mcp  running   healthy   ...
concierge       running   healthy   ...
web             running   healthy   ...
caddy           running   healthy   ...
pgbackrest      running   healthy   ...

  OK   DEPLOY <release-tag> complete — every service healthy + verified
```

If the verify gate is red, the deploy aborts with a named cause (issuer skew,
trio incomplete, welcome/concierge down, backups unproven) — fix it and re-run;
the box is not "done" until the gate is green. Re-run the gate any time:
`/opt/collective/provision-verify.sh`.

### 5.7 Verify Caddy TLS

Caddy obtains a Let's Encrypt certificate automatically once DNS has propagated. Allow 1–2 minutes
for the ACME challenge.

```bash
# From your local machine:
curl -I https://collective.eyelock.net/health
# HTTP/2 200
```

**If ACME fails:**

```bash
# On the box — inspect Caddy logs:
docker compose -f /opt/collective/compose.yml logs caddy | tail -40
```

Common causes:
- DNS not yet propagated — wait and retry (`dig +short collective.eyelock.net @8.8.8.8`)
- Port 80 blocked — the security group opens it, but check with: `curl -v http://collective.eyelock.net`
- Rate limit — Caddy retries automatically; check logs for `too_many_requests`

### 5.8 Realm hardening verification

Run the three-invariant check from [realm-hardening.md](realm-hardening.md):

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

See [realm-hardening.md — Verify it is safe](realm-hardening.md) for the full checklist.

---

## Phase 6 — c0 provision + seed + integrations

### 6.1 Provision the first owner

```bash
# On the box:
export KEYCLOAK_ADMIN_PASSWORD=$(sudo grep ^KEYCLOAK_ADMIN_PASSWORD= /etc/collective/env | cut -d= -f2-)
DB_URL=$(sudo grep ^DATABASE_URL= /etc/collective/env | cut -d= -f2-)

# A directory only you can open, for the generated password. The container runs as
# you, so the file it writes there is yours.
OUT=$(mktemp -d)

docker run --rm --network collective-prod_default -e KEYCLOAK_ADMIN_PASSWORD \
  --user "$(id -u):$(id -g)" -v "$OUT:/out" \
  ghcr.io/eyelock/collective-provision-partner:<release-tag> \
  direct \
  --password-file /out/password \
  --username <owner-username> \
  --display-name "<Owner Name>" \
  --email <owner-email> \
  --keycloak-base http://keycloak:8080/auth \
  --database-url "$DB_URL"
```

Expected output ends with:

```
✓ Partner "<owner-username>" is live and verified.
  partner_id : <uuid>
  workspace  : <uuid>

  password written to /out/password — store it, then delete the file
```

> **Save the password now**, then remove the file. It is generated once and not stored anywhere else.

```bash
cat "$OUT/password"
rm -r "$OUT"
```

`--password-file` needs `v0.9.1` or later. On `v0.9.0`, leave it out, along with the `--user` and
`-v` options: that release prints the password.

### 6.2 Provision the demo-seed cast partners

The narrative demo seed drives the live APIs as the cast partners (kai/noor/sam/priya/marcus/jo).
Their DB rows exist from the baseline migration, but no Keycloak users exist on the prod realm.
Provision each before running the seed.

```bash
# On the box — for each cast member:
for persona in kai noor sam priya marcus jo; do
  NAME=$(echo "$persona" | tr '[:lower:]' '[:upper:]')
  PW=$(aws ssm get-parameter --name "/collective/prod/DEMO_${NAME}_PASSWORD" \
    --with-decryption --query Parameter.Value --output text)
  docker run --rm --network collective-prod_default -e KEYCLOAK_ADMIN_PASSWORD \
    ghcr.io/eyelock/collective-provision-partner:<release-tag> \
    direct \
    --username "$persona" \
    --display-name "$(echo $persona | sed 's/./\u&/')" \
    --email "${persona}@collective.eyelock.net" \
    --password "$PW" \
    --keycloak-base http://keycloak:8080/auth \
    --database-url "$DB_URL"
done
```

> The demo passwords are the random values `gen-secrets.sh` wrote to SSM. Never set a
> guessable password on a hosted box.

### 6.3 Run the narrative demo seed

Run the seed **on the box**. Postgres stays on the compose network, so the database password never
crosses a public network and port 5432 stays closed.

```bash
# On the box:
DB_URL=$(sudo grep ^DATABASE_URL= /etc/collective/env | cut -d= -f2-)
CADDY_IP=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' collective-prod-caddy-1)

# The image reads each partner's password from DEMO_<NAME>_PASSWORD in the env-file.
# --add-host keeps the public hostname (and so the token issuer) while routing to Caddy.
sudo docker run --rm --network collective-prod_default --env-file /etc/collective/env \
  --add-host "collective.eyelock.net:${CADDY_IP}" \
  ghcr.io/eyelock/collective-demo-seed:<release-tag> \
  -keycloak https://collective.eyelock.net/auth \
  -gateway  https://collective.eyelock.net \
  -registry http://registry:7101 \
  -db       "$DB_URL"
```

The seed is re-run-safe: it detects existing items via the live APIs and skips them. A clean run
takes ~2 minutes. Each associate the seed mints gets a random password unless the env-file sets its
`DEMO_<REF>_PASSWORD` (for example `DEMO_TOM_PASSWORD`) before the first run. On a split-layout box (ADR-0163) the deploy runs the seed itself
(`infra/prod/seed.sh`), so this step is not needed there.

### 6.4 Provision GitHub repos

```bash
cd infra/terraform/github

GITHUB_TOKEN=$GITHUB_TOKEN tofu init
GITHUB_TOKEN=$GITHUB_TOKEN tofu apply
```

Creates the six c0-backing repos:

```
collective-c0
c0-collective-ghAll01
c0-kai-ghIssues01
c0-kai-ghDiscuss01
c0-kai-ghStore01
c0-noor-ghAll01
```

Outputs each repo URL and its webhook secret. Save the webhook secrets — you paste them when
wiring the GitHub integrations in Step 6.6.

### 6.5 Set up outbound email (SES)

In the c0 web UI (https://collective.eyelock.net), logged in as the owner:

**→ MANUAL:**
1. Collective admin → Spines → Credentials → **Add a credential**, type **Email (SMTP)**
2. Fill in SMTP credentials from Phase 3 `tofu output`:
   - SMTP host: `email-smtp.us-east-1.amazonaws.com`
   - Port: `587`, security: `STARTTLS`
   - Username / password: `ses_smtp_username` / `ses_smtp_password`
   - From address: `noreply@collective.eyelock.net`
   - From name: `Collective`
3. **Add credential**, then **Validate** on its row
4. **Set as sender** on the same row

Notifications (invite emails, ask-answered alerts) now route through SES.

### 6.6 Wire GitHub repos to personas

**→ MANUAL (currently UI-only):**

For each persona: Spines → Credentials → **Add a credential**, type GitHub, ticking the spines it
can be used for. Use the PAT from Phase 0.4. Bind the relevant repo from Step 6.4 to
the persona's forum or task.

This is the one step without automation today. See [Known gaps](#known-gaps--follow-ups).

### 6.7 Smoke test

```bash
# Health check:
curl -s https://collective.eyelock.net/health | jq .

# Browser smoke:
# 1. Open https://collective.eyelock.net
# 2. Log in as the owner (password from Phase 6.1)
# 3. Verify: asks visible, agents listed, stores accessible
# 4. Log in as priya (password from SSM, DEMO_PRIYA_PASSWORD) — verify the demo seed populated her feed
```

---

## Phase 7 — c1: real invites

c1 is provisioned into the same installation as c0, with its own realm, hostname and
`collectives` row. See [c1-bootstrap.md](c1-bootstrap.md) for the full c1 runbook.

---

## Known gaps + follow-ups

| Gap | Status | Notes |
|---|---|---|
| GitHub repo→integration wiring | Manual UI today | No API endpoint; automation is follow-up work |
| SES sandbox vs production | Sandbox by default | Request production access in the SES console (~24h) |
| Inbound email (reply-by-email) | Not set up by this runbook | Point the notification sender at an IMAP mailbox with plus-addressing ([Setting up email](../../guides/email-setup.md)), or members answer in the web UI |
| B6 pgBackRest restore drill | **Gate before real partner data** | Run the drill (see [deploy-and-rollback.md](../change/deploy-and-rollback.md)) — restore must succeed under 1 hour. Timed. |
| SSM `DESIRED_VERSION` | Set in Phase 5.5 | `autoupdate.sh` converges each channel to `/collective/<channel>/DESIRED_VERSION`; the release workflow only builds+publishes images |
| postgres port exposure | Closed in SG | Keep it closed; the demo seed runs on the box (Step 6.3) |
| Keycloak build | Known limitation | An optimized production build is out of scope for this runbook |
