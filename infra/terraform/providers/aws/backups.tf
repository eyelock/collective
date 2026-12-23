# --- Verified backups: the pgBackRest S3 repo backend (ADR-0108) -------------
#
# pgBackRest archives WAL + takes scheduled fulls to S3. ADR-0108's invariant —
# "a box never runs archive_mode=on without a proven repo" — is enforced by the
# deploy-time `pgbackrest check` gate; THIS file provisions the backend that
# gate proves: the box's S3 grant and the one backup secret (the cipher pass).
#
# Repo location is configurable, both modes supported from the start:
#   - shared (default): the archive bucket (which also holds tofu state),
#     isolated under backup_prefix. The box's grant below is scoped to
#     <bucket>/<prefix>* ONLY, so it can never read or write the tofu/ state.
#   - dedicated: set var.backup_bucket to a separate bucket name.
# Auth is the box's instance role (pgBackRest repo1-s3-key-type=auto) — no
# static keys to store or rotate.

locals {
  # Shared (the archive/state bucket, path-isolated) unless a dedicated bucket
  # is named. Prefix is normalized (no leading/trailing slash) so the IAM ARN
  # and the env value agree.
  backup_bucket = var.backup_bucket != "" ? var.backup_bucket : data.aws_s3_bucket.archive.id
  backup_prefix = trim(var.backup_prefix, "/")
}

# The box's IAM identity gains S3 read/write on the backup path — and nothing
# else. A SEPARATE policy from box_secrets (additive); the SSM/KMS grant stands.
# This is the least-privilege half of "shared bucket is safe": ListBucket is
# prefix-conditioned and object access is path-scoped, so the box cannot reach
# the tofu/ state living in the same bucket.
# READ half — every enable_ssm box, unconditionally: any box may RESTORE from
# the repo (the #519 restore-first bring-up; DR). Read-only + prefix-scoped,
# same posture as the drill role.
resource "aws_iam_role_policy" "box_archive_read" {
  count = var.enable_ssm && terraform.workspace != "default" ? 1 : 0
  name  = "${var.name}-box-archive-read"
  role  = aws_iam_role.box[0].id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid      = "BackupObjectsRead"
        Effect   = "Allow"
        Action   = ["s3:GetObject"]
        Resource = "arn:aws:s3:::${local.backup_bucket}/${local.backup_prefix}/*"
      },
      {
        Sid      = "BackupListRead"
        Effect   = "Allow"
        Action   = "s3:ListBucket"
        Resource = "arn:aws:s3:::${local.backup_bucket}"
        Condition = {
          StringLike = { "s3:prefix" = ["${local.backup_prefix}/*"] }
        }
      },
    ]
  })
}

resource "aws_iam_role_policy" "box_backups" {
  # WRITE half. enable_box_archive_write=false (a #519 rehearsal box) withholds
  # archive WRITES from the box role: deploy.sh's backup gate then fails closed
  # to archive_mode=off and the throwaway box cannot write into the production
  # backup chain — but it can still restore (read policy above). Default true —
  # a real box archives.
  count = var.enable_ssm && var.enable_box_archive_write && terraform.workspace != "default" ? 1 : 0
  name  = "${var.name}-box-backups"
  role  = aws_iam_role.box[0].id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid      = "BackupObjects"
        Effect   = "Allow"
        Action   = ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"]
        Resource = "arn:aws:s3:::${local.backup_bucket}/${local.backup_prefix}/*"
      },
      {
        Sid      = "BackupList"
        Effect   = "Allow"
        Action   = "s3:ListBucket"
        Resource = "arn:aws:s3:::${local.backup_bucket}"
        Condition = {
          StringLike = { "s3:prefix" = ["${local.backup_prefix}/*"] }
        }
      },
    ]
  })
}

# The only backup secret: the client-side cipher passphrase (aes-256-cbc).
# Repo location + auth are non-secret config (the String params below); only
# this needs encryption-at-rest. Same KMS key + count gating as the boot
# secrets. Lose it and existing backups are unreadable (ADR-0108).
resource "aws_ssm_parameter" "pgbackrest_cipher_pass" {
  count  = var.enable_ssm && var.pgbackrest_cipher_pass != null ? 1 : 0
  name   = "${var.ssm_prefix}/PGBACKREST_REPO1_CIPHER_PASS"
  type   = "SecureString"
  key_id = aws_kms_key.secrets[0].key_id
  value  = var.pgbackrest_cipher_pass
  tags   = { Class = "boot-trust" }
}

# Non-secret repo config, published to SSM as plain String params so a
# SECRET_SOURCE=ssm box is COMPLETE: fetch-secrets.sh reads the whole prefix and
# writes every one of these into /etc/collective/env on each deploy (ADR-0101).
# auth = the instance role (key-type=auto), so there are NO S3 keys here. A
# file-mode box mirrors these in its operator-placed env-file (env.example §G).
locals {
  backup_config = {
    PGBACKREST_REPO1_TYPE           = "s3"
    PGBACKREST_REPO1_S3_BUCKET      = local.backup_bucket
    PGBACKREST_REPO1_S3_REGION      = var.region
    PGBACKREST_REPO1_S3_ENDPOINT    = "s3.${var.region}.amazonaws.com"
    PGBACKREST_REPO1_PATH           = "/${local.backup_prefix}"
    PGBACKREST_REPO1_S3_KEY_TYPE    = "auto"
    PGBACKREST_REPO1_CIPHER_TYPE    = "aes-256-cbc"
    PGBACKREST_REPO1_RETENTION_FULL = "7"
  }
}

# Singleton, owned by "default" only — same reasoning as the KMS key in
# secrets.tf: this is shared config under var.ssm_prefix, not per-box. A
# non-default workspace's box reads it fine (box_secrets' policy already grants
# GetParameter on the whole prefix, regardless of who created each param).
resource "aws_ssm_parameter" "backup_config" {
  for_each = var.enable_ssm && terraform.workspace == "default" ? local.backup_config : {}
  name     = "${var.ssm_prefix}/${each.key}"
  type     = "String"
  value    = each.value
  tags     = { Class = "backup-config" }
}

# --- Drill: a minimal READ-ONLY instance role for the DR restore drill --------
# The restore drill (docs/runbooks/data/restore-drill.md) runs on a throwaway box
# with enable_ssm=off (no boot-secret role), but it still has to READ the repo to
# restore. This is the read-only half of box_backups above — GetObject +
# prefix-scoped ListBucket, no Put/Delete, no SSM, no KMS — so the drill restores
# exactly like prod (repo1-s3-key-type=auto, no static keys) and can neither write
# the repo nor reach the tofu/ state in the same bucket. Named off local.box_name
# so it never collides with a prod box's role in the same account.
resource "aws_iam_role" "drill" {
  count = var.enable_archive_read ? 1 : 0
  name  = "${local.box_name}-archive-read"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ec2.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "drill_archive_read" {
  count = var.enable_archive_read ? 1 : 0
  name  = "${local.box_name}-archive-read"
  role  = aws_iam_role.drill[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid      = "RestoreReadObjects"
        Effect   = "Allow"
        Action   = "s3:GetObject"
        Resource = "arn:aws:s3:::${local.backup_bucket}/${local.backup_prefix}/*"
      },
      {
        Sid      = "RestoreListRepo"
        Effect   = "Allow"
        Action   = "s3:ListBucket"
        Resource = "arn:aws:s3:::${local.backup_bucket}"
        Condition = {
          StringLike = { "s3:prefix" = ["${local.backup_prefix}/*"] }
        }
      },
    ]
  })
}

resource "aws_iam_instance_profile" "drill" {
  count = var.enable_archive_read ? 1 : 0
  name  = "${local.box_name}-archive-read"
  role  = aws_iam_role.drill[0].name
}

# Write half, additive to the drill role (enable_archive_write): a cutover box
# that is already serving real traffic must archive WAL + take fulls before its
# full enable_ssm promotion lands. Separate resource so a drill stays read-only.
resource "aws_iam_role_policy" "cutover_archive_write" {
  count = var.enable_archive_read && var.enable_archive_write ? 1 : 0
  name  = "${local.box_name}-archive-write"
  role  = aws_iam_role.drill[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid      = "ArchiveWriteObjects"
      Effect   = "Allow"
      Action   = ["s3:PutObject", "s3:DeleteObject"]
      Resource = "arn:aws:s3:::${local.backup_bucket}/${local.backup_prefix}/*"
    }]
  })
}

# Ops half, same gating: what autoupdate.sh needs to run on a cutover box —
# read both channels' SSM prefixes (DESIRED_VERSION, GITHUB_DEPLOY_TOKEN, …),
# decrypt the SecureStrings (default workspace's key, by alias), and page the
# ops-alerts topic. Removed with the box at decommission.
data "aws_kms_alias" "secrets_for_cutover_ops" {
  count = var.enable_archive_read && var.enable_archive_write ? 1 : 0
  name  = "alias/${var.name}-secrets"
}

resource "aws_iam_role_policy" "cutover_box_ops" {
  count = var.enable_archive_read && var.enable_archive_write ? 1 : 0
  name  = "${local.box_name}-box-ops"
  role  = aws_iam_role.drill[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid    = "ReadChannelParams"
        Effect = "Allow"
        Action = ["ssm:GetParameter", "ssm:GetParameters", "ssm:GetParametersByPath"]
        Resource = [
          "arn:aws:ssm:${data.aws_region.current.name}:${data.aws_caller_identity.current.account_id}:parameter/${var.name}/prod",
          "arn:aws:ssm:${data.aws_region.current.name}:${data.aws_caller_identity.current.account_id}:parameter/${var.name}/prod/*",
          "arn:aws:ssm:${data.aws_region.current.name}:${data.aws_caller_identity.current.account_id}:parameter/${var.name}/edge",
          "arn:aws:ssm:${data.aws_region.current.name}:${data.aws_caller_identity.current.account_id}:parameter/${var.name}/edge/*",
        ]
      },
      {
        Sid      = "DecryptChannelSecrets"
        Effect   = "Allow"
        Action   = "kms:Decrypt"
        Resource = data.aws_kms_alias.secrets_for_cutover_ops[0].target_key_arn
      },
      {
        Sid      = "PublishAlerts"
        Effect   = "Allow"
        Action   = "sns:Publish"
        Resource = "arn:aws:sns:${data.aws_region.current.name}:${data.aws_caller_identity.current.account_id}:${var.name}-ops-alerts"
      },
    ]
  })
}
