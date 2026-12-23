# AWS secret source (ADR-0101, amended by ADR-0110): SSM Parameter Store as the
# boot-trust secret source behind the env-file interface. The box reads plain env
# (the ADR-0076 /etc/collective/env file); the shim (infra/prod/fetch-secrets.sh)
# populates it from these SecureString params at boot. The app never learns SSM
# exists.
#
# Terraform owns the secret INFRASTRUCTURE — the KMS key, the box's instance
# role/profile, and the IAM grant. It does NOT own the secret VALUES: those are
# written out-of-band with `aws ssm put-parameter` (gen-secrets.sh for a fresh
# install; the put-parameter catalogue in secrets.auto.tfvars.example otherwise).
# A lost/partial local var file therefore can never collapse a param's count to 0
# and delete a live secret (#249) — Terraform's state + the SSM params are the
# source of truth, not a fragile local mirror.
#
# The whole surface is gated on `enable_ssm` (default OFF) so the ADR-0083 drill
# applies the box module WITHOUT creating any KMS/SSM/IAM — module-and-drill only,
# zero secret material, a few cents. Turn it on for a real deployment
# (SECRET_SOURCE=ssm on the box).
#
# Boot trust root: the EC2 INSTANCE ROLE + a customer-managed KMS key. The box
# proves its identity via its instance profile (IMDSv2, required in main.tf) and
# KMS decrypts — there is NO bootstrap secret on disk to fetch the secrets. IAM
# is scoped to this prefix + this key ONLY.

data "aws_region" "current" {}

# --- Customer-managed KMS key for the SecureString params ---------------------
# A dedicated key whose policy we own (not the AWS-managed aws/ssm key). Root
# account retains administration (kms:* to the account principal) so IAM identity
# policies — the instance role below — can be granted Decrypt without locking the
# account out of its own key. Secret VALUES are written under this key out-of-band
# (`put-parameter --key-id alias/${var.name}-secrets`); Terraform owns the key,
# never the values.
# Singleton, owned by the "default" workspace only — the SecureString values
# under var.ssm_prefix are written once, out-of-band, under this one key.
# Another workspace's box (e.g. an ADR-0163 cutover, running in parallel with
# enable_ssm=true so it gets a normal autoupdate loop) reads the SAME secrets,
# so it must decrypt this SAME key, never create its own (a second key can't
# decrypt values already encrypted under the first). See data.aws_kms_alias
# .secrets_existing below for how a non-default workspace gets that access.
resource "aws_kms_key" "secrets" {
  count                   = var.enable_ssm && terraform.workspace == "default" ? 1 : 0
  description             = "${var.name} boot-trust secrets (SSM SecureString) — ADR-0101"
  deletion_window_in_days = 7
  enable_key_rotation     = true

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "AccountRootAdmin"
      Effect    = "Allow"
      Principal = { AWS = "arn:aws:iam::${data.aws_caller_identity.current.account_id}:root" }
      Action    = "kms:*"
      Resource  = "*"
    }]
  })
}

resource "aws_kms_alias" "secrets" {
  count         = var.enable_ssm && terraform.workspace == "default" ? 1 : 0
  name          = "alias/${var.name}-secrets"
  target_key_id = aws_kms_key.secrets[0].key_id
}

# Non-default workspace's read-only view of the SAME key, looked up by the
# alias the "default" workspace's aws_kms_alias.secrets above owns.
data "aws_kms_alias" "secrets_existing" {
  count = var.enable_ssm && terraform.workspace != "default" ? 1 : 0
  name  = "alias/${var.name}-secrets"
}

locals {
  # Whichever workspace resolves it: the "default" workspace's own key, or a
  # non-default workspace's read-only lookup of that same key.
  secrets_kms_key_arn = var.enable_ssm ? (
    terraform.workspace == "default" ? aws_kms_key.secrets[0].arn : data.aws_kms_alias.secrets_existing[0].target_key_arn
  ) : ""
}

# --- Secret/operator VALUES live out-of-band (ADR-0110) -----------------------
# The boot-trust/operator SecureString params are NOT Terraform resources:
#   COLLECTIVE_ROOT_KEY, COLLECTIVE_ROOT_KEY_NEW, COLLECTIVE_SIGNING_KEY_PEM,
#   POSTGRES_PASSWORD, KEYCLOAK_ADMIN_PASSWORD, ANTHROPIC_API_KEY,
#   DEMO_{KAI,NOOR,SAM,PRIYA,MARCUS,JO}_PASSWORD,
#   GITHUB_DEPLOY_TOKEN, DESIRED_VERSION.
# They are written with `aws ssm put-parameter` under the KMS key above — see
# infra/prod/gen-secrets.sh and secrets.auto.tfvars.example. Terraform forgot the
# ones it previously owned via the `removed` blocks in removed.tf (state-only;
# the SSM values were never touched).
#
# Terraform-DERIVED SSM params it STILL owns (values come from infra, not a secret
# file): aws_ssm_parameter.alert_topic_arn (alerts.tf), .backup_config (backups.tf,
# for_each), and the dormant null-gated .pgbackrest_cipher_pass escape hatch.

# --- The box's IAM identity: read THIS prefix + decrypt THIS key, nothing more -
# Named off local.box_name (== var.name for "default", so no-op there) so a
# non-default workspace's box gets its own role instead of colliding with
# "default"'s — same pattern as aws_iam_role.drill in backups.tf.
resource "aws_iam_role" "box" {
  count = var.enable_ssm && terraform.workspace != "default" ? 1 : 0
  name  = "${local.box_name}-box"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ec2.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "box_secrets" {
  count = var.enable_ssm && terraform.workspace != "default" ? 1 : 0
  name  = "${local.box_name}-box-secrets"
  role  = aws_iam_role.box[0].id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid    = "ReadBootSecrets"
        Effect = "Allow"
        Action = [
          "ssm:GetParameter",
          "ssm:GetParameters",
          "ssm:GetParametersByPath",
        ]
        Resource = [
          "arn:aws:ssm:${data.aws_region.current.name}:${data.aws_caller_identity.current.account_id}:parameter${var.ssm_prefix}",
          "arn:aws:ssm:${data.aws_region.current.name}:${data.aws_caller_identity.current.account_id}:parameter${var.ssm_prefix}/*",
          # The EDGE channel's parameters (ADR-0163: /collective/edge/DESIRED_VERSION).
          # Without this a fresh box's autoupdate reads AccessDenied → "DESIRED_VERSION
          # not set" and the edge channel silently never deploys (#519 rehearsal catch
          # #7 — the live cutover box only escaped via its interim ops policy).
          "arn:aws:ssm:${data.aws_region.current.name}:${data.aws_caller_identity.current.account_id}:parameter/collective/edge",
          "arn:aws:ssm:${data.aws_region.current.name}:${data.aws_caller_identity.current.account_id}:parameter/collective/edge/*",
        ]
      },
      {
        Sid      = "DecryptBootSecrets"
        Effect   = "Allow"
        Action   = "kms:Decrypt"
        Resource = local.secrets_kms_key_arn
      },
    ]
  })
}

resource "aws_iam_instance_profile" "box" {
  count = var.enable_ssm && terraform.workspace != "default" ? 1 : 0
  name  = "${local.box_name}-box"
  role  = aws_iam_role.box[0].name
}
