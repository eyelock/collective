# AWS, Terraform & the prod box — reference

Read this whenever you touch Terraform/OpenTofu or operate the production box. The safety
protocol below is **mandatory**; the rest is the AWS reference (state backend, the box, KMS,
SSM, DNS, secret generation, prod deploy layout). The `collective-infra` SKILL.md keeps the
hard guardrails inline — this file is the full procedure and the facts behind them.

# MANDATORY TOFU/TERRAFORM SAFETY PROTOCOL

**You MUST follow this protocol before making ANY changes to Terraform configuration files. No exceptions.**

## Before editing any .tf file

1. Run `tofu state list` and read every line. This is the ground truth of what exists in AWS.
2. Cross-reference every resource in state against what is declared in `main.tf`. Any resource in state that has no declaration will be DESTROYED on the next apply.
3. Only then edit the .tf file — ADD to it, do not rewrite it from scratch.

## Before running tofu apply

1. Run `tofu plan` and read the full output.
2. **STOP if you see any `destroy` or `must be replaced` on resources not explicitly intended for replacement.**
3. Explain the plan to the maintainer before running apply. Never run apply silently.
4. Instance replacement (`aws_instance.box`) destroys the running server — this changes the public IP. DNS records pointing to the old IP will break. Only proceed if the maintainer has confirmed.

## Never do these without explicit confirmation

- `tofu apply` without first showing the maintainer the full plan
- `tofu destroy`
- `tofu state rm`
- Any import/mv/rm of state that wasn't explicitly requested

## Why this matters

Rewriting `main.tf` can silently drop declarations (the KMS key, IAM policy, SSM parameters, DNS records), and the next `tofu plan` then proposes to destroy them, including the key that encrypts every production secret.

---

# AWS Infrastructure Reference

## Account + region

- **Account ID:** `<ACCOUNT_ID>`
- **Region:** `us-east-1`

## Terraform state

- **Backend (ADR-0111):** a **dedicated** S3 tfstate bucket `collective-tfstate-<ACCOUNT_ID>` (native S3 lockfile, no DynamoDB), ONE per jurisdiction, holding every box's state keyed `<provider>/<installation>/box.tfstate` — the prod box is `aws/prod/box.tfstate`. `backend.tf` hardcodes only the region; the bucket (its name holds the account id) and the per-box key ride a git-ignored `<installation>.backend.hcl`, copied from the tracked `.example`, so init is `tofu init -backend-config=prod.backend.hcl` and apply is `tofu apply -var-file=prod.tfvars -var-file=prod.local.tfvars`. This is SEPARATE from the `collective-archive-*` bucket (pgBackRest repo + artifacts) — the box's IAM never names the tfstate bucket. Since #249/ADR-0110, state holds NO secret values (infra metadata only). See `infra/terraform/bootstrap/README.md`.
- **Working directory:** `infra/terraform/providers/aws/`
- **State is always authoritative.** If main.tf and state disagree, state wins — Terraform will plan to destroy anything in state that isn't in config.

## The box (EC2)

- **Instance type:** `t3a.large`
- **AMI:** Ubuntu 24.04 LTS, resolved at plan time via SSM (never hardcoded)
- **IAM instance profile:** `collective-box` — grants SSM read + KMS decrypt on `/collective/prod/*`
- **Cloud-init:** `infra/terraform/modules/cloud-init.yaml.tftpl` — bootstraps Docker, deploy user, SSM secrets → `/etc/collective/env`, autoupdate systemd timer
- **Auto-update:** systemd timer fires every 5 min, calls `/opt/collective/autoupdate.sh`, which polls `DESIRED_VERSION` from SSM and redeploys if changed

## KMS key

- **ARN:** `arn:aws:kms:us-east-1:<ACCOUNT_ID>:key/<KEY_ID>`
- **Alias:** `alias/collective-secrets`
- **Purpose:** encrypts all SSM SecureString parameters. If this key is deleted, all secrets are unrecoverable.

## SSM parameters (`/collective/prod/`)

| Parameter | Type | Purpose |
|---|---|---|
| `COLLECTIVE_ROOT_KEY` | SecureString | AES-256 root key (64 hex chars) |
| `COLLECTIVE_SIGNING_KEY_PEM` | SecureString | RSA private key PEM for call-token signing (ADR-0071) |
| `POSTGRES_PASSWORD` | SecureString | Postgres `collective` user password |
| `KEYCLOAK_ADMIN_PASSWORD` | SecureString | Keycloak admin console |
| `ANTHROPIC_API_KEY` | SecureString | Anthropic API |
| `GITHUB_DEPLOY_TOKEN` | SecureString | Fine-grained PAT (contents:read) for release tarball downloads in autoupdate.sh |
| `GHCR_TOKEN` | SecureString | Classic PAT (read:packages only) for `docker login ghcr.io` in deploy.sh |
| `DESIRED_VERSION` | String | Release tag the box should run (e.g. `v0.5.0`); update this to trigger a deploy |

## DNS

- **Zone:** `<domain>`, the `domain` value in `<installation>.tfvars` (Route53 zone ID `<zone-id>`)
- **Parent zone:** `<parent-domain>` (Route53 zone ID `<parent-zone-id>`) — holds the NS delegation record
- **Records:** `c0.<domain>`, `c1.<domain>`, wildcard `*.<domain>` → box IP

## Reconstructing secrets from SSM (when you need to know what's stored)

The maintainer runs these — Claude never sees the values:

```bash
REGION=us-east-1
PREFIX=/collective/prod

# Read any secret
aws ssm get-parameter --region $REGION \
  --name "$PREFIX/COLLECTIVE_ROOT_KEY" \
  --with-decryption \
  --query Parameter.Value --output text

# List what is stored: names only. Never decrypt the whole prefix at once.
aws ssm get-parameters-by-path --region $REGION \
  --path "$PREFIX" \
  --query "Parameters[].Name" \
  --output table
```

To update a secret (e.g. rotate a key):

```bash
aws ssm put-parameter --region us-east-1 \
  --name "/collective/prod/ANTHROPIC_API_KEY" \
  --value "sk-ant-NEW-VALUE" \
  --type SecureString \
  --key-id "alias/collective-secrets" \
  --overwrite
```

To trigger a new deploy without running Terraform:

```bash
aws ssm put-parameter --region us-east-1 \
  --name "/collective/prod/DESIRED_VERSION" \
  --value "v0.6.0" \
  --type String \
  --overwrite
```

## Secrets: Terraform owns infra, SSM owns values (#249, ADR-0110)

Terraform owns the secret **infrastructure** (the KMS key + the box IAM) — never the
secret **values**. Secret/operator values are written **out-of-band** to SSM with
`aws ssm put-parameter` (the `put-parameter` catalogue in `secrets.auto.tfvars.example`;
`infra/prod/gen-secrets.sh` does them all for a fresh box). Keeping the values out of Terraform
means a missing local file cannot plan their deletion.

- **`infra/terraform/providers/aws/<installation>.tfvars`** (for example `prod.tfvars`) —
  per-box non-secret config (region, domain, SSH **public** key, sizing). **COMMITTED** so it
  travels; passed explicitly with `-var-file` (no auto-loaded `terraform.tfvars` — ADR-0111).
- **`infra/terraform/providers/aws/secrets.auto.tfvars`** — normally ABSENT. `.gitignore`
  ignores `*.auto.tfvars`. The only secret var Terraform still accepts is the dormant
  null-gated `pgbackrest_cipher_pass` escape hatch (prefer put-parameter).
- The decoupled params are dropped from state by `removed` blocks in `removed.tf` (declarative,
  `lifecycle { destroy = false }` — values untouched). This is the supported alternative to
  `tofu state rm` for this migration.

## Generating new secrets (when bootstrapping a fresh installation)

The maintainer runs these — Claude provides the commands, never the values:

```bash
# AES-256 root key
openssl rand -hex 32

# RSA signing key PEM
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048

# Postgres password (32 char random)
openssl rand -base64 24

# Keycloak admin password
openssl rand -base64 24
```

GitHub deploy token: GitHub → Settings → Developer settings → Fine-grained tokens → New token.
Repository: `eyelock/collective`, Permission: Contents = Read only.

## Terraform config files

```
infra/terraform/providers/aws/
  main.tf              — all AWS resources
  secrets.tf           — KMS key + box IAM (the secret INFRASTRUCTURE; not values)
  removed.tf           — `removed` blocks decoupling the 14 secret/operator SSM params (#249)
  variables.tf         — variable declarations (only pgbackrest_cipher_pass is still sensitive)
  backend.tf           — S3 backend; region hardcoded, bucket+key per-box in the backend file (ADR-0111)
  prod.backend.hcl.example — template for the prod box's bucket + state key (aws/prod/box.tfstate);
                         the real prod.backend.hcl is git-ignored (bucket name holds the account id)
  prod.tfvars          — the prod box's non-secret values (COMMITTED; pass via -var-file)
  secrets.auto.tfvars.example — the put-parameter CATALOGUE (one command per secret)
  outputs.tf           — box IP, DNS zone, etc.
  versions.tf          — provider + tofu version pins
```

Per box = a git-ignored `<installation>.backend.hcl` (from its `.example`) + a committed `<installation>.tfvars` + its own SSM
prefix; `tofu init -backend-config=<x>.backend.hcl && tofu apply -var-file=<x>.tfvars`.

Secret VALUES are NOT in any tfvars — they live in SSM, written via `put-parameter`
(see "Secrets: Terraform owns infra, SSM owns values" above).

## Prod deploy layout on box

```
/opt/collective/          — deploy root; autoupdate.sh extracts releases here
/opt/collective/VERSION   — current deployed version tag
/opt/collective/autoupdate.sh
/opt/collective/deploy.sh — self-heals canonical config (render-config.sh) + runs the verify gate (#241)
/opt/collective/gen-realms.sh
/opt/collective/render-config.sh   — single source of canonical non-secret config (#241)
/opt/collective/provision-verify.sh — end-to-end correctness gate (#241)
/etc/collective/env       — secrets + declared inputs; canonical config re-asserted each deploy (root:root 600)
/etc/collective/collective-signing.pem — RSA PEM (root:root 600)
/var/log/collective/      — service logs
```
