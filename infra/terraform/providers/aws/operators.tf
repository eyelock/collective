# --- Operator capabilities (ADR-0125 model, ADR-0126 AWS mechanism) -----------
#
# The HUMAN side of the trust model. ADR-0101 gave the BOX a least-privilege
# instance role; this file does the same for PEOPLE, replacing the single-admin-
# does-everything posture (the problem ADR-0125 names).
#
# Mechanism (ADR-0126): a thin, assume-only BASE identity (var.operator_principals)
# assumes one IAM role per ADR-0125 capability, gated on MFA, yielding SHORT-LIVED
# sessions. Day-to-day you hold a dangerous capability only for the session you
# assume it — least-privilege by default. Each role's PERMISSION policy is its
# can/cannot from ADR-0125; each role's TRUST policy is the shared MFA-gated
# assume below. These roles also double as the future IAM Identity Center
# permission-set targets, so graduating later is additive (ADR-0126 §4).
#
# All gated on `enable_operator_roles` (default OFF) so an apply is inert until you
# set the flag AND list at least one base-identity ARN. The GitHub OIDC release
# role (the automation half) lives in oidc.tf.

locals {
  # One trust policy, shared by every capability role: the base identities may
  # assume, but ONLY with MFA present. `max_session_duration` (per role below)
  # bounds how long a held capability lasts.
  operator_assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { AWS = var.operator_principals }
      Action    = "sts:AssumeRole"
      Condition = { Bool = { "aws:MultiFactorAuthPresent" = "true" } }
    }]
  })

  # The box instance, named once for the support roles' Session Manager grants.
  # Empty in the "default" workspace, which (ADR-0172) never has a box — the
  # resulting empty-string Resource ARN grants nothing, it doesn't error.
  box_instance_arn = terraform.workspace != "default" ? aws_instance.box[0].arn : ""
  region_id        = data.aws_region.current.name
  account_id       = data.aws_caller_identity.current.account_id
}

# Enabling the roles without a principal would mint a trust policy nothing can
# assume. Surface it (the codebase's check-block pattern — cf. dns_needs_domain).
check "operator_roles_need_principals" {
  assert {
    condition     = !var.enable_operator_roles || length(var.operator_principals) > 0
    error_message = "Set operator_principals to at least one base-identity ARN when enable_operator_roles = true (the MFA-gated assume principal)."
  }
}

# ============================================================================
# Bootstrap — provision/change/destroy infra + crown-jewel secret custody.
# The heavy role. PowerUserAccess (every service EXCEPT IAM/Organizations/account)
# covers EC2/VPC/KMS/SSM/S3/Route53/SNS/SES — including put-parameter on the
# custody secrets and kms:* on the secrets key. The inline policy adds the IAM
# management `tofu apply` needs, but SCOPED to this project's own principals
# (collective-* roles/profiles/policies, /collective/ users, the GitHub OIDC
# provider) + PassRole of the box role — so bootstrap can manage the stack's IAM
# yet cannot mint an arbitrary admin identity. That power is break-glass only.
# ============================================================================
resource "aws_iam_role" "op_bootstrap" {
  count                = var.enable_operator_roles ? 1 : 0
  name                 = "${var.name}-op-bootstrap"
  assume_role_policy   = local.operator_assume_role_policy
  max_session_duration = var.operator_max_session_seconds
  tags                 = { Capability = "bootstrap" }
}

resource "aws_iam_role_policy_attachment" "op_bootstrap_poweruser" {
  count      = var.enable_operator_roles ? 1 : 0
  role       = aws_iam_role.op_bootstrap[0].name
  policy_arn = "arn:aws:iam::aws:policy/PowerUserAccess"
}

resource "aws_iam_role_policy" "op_bootstrap_iam" {
  count = var.enable_operator_roles ? 1 : 0
  name  = "${var.name}-op-bootstrap-iam"
  role  = aws_iam_role.op_bootstrap[0].id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        # Read/list IAM is required for `tofu plan` refresh and does not support
        # per-resource scoping — read-only, so safe on "*".
        Sid      = "IAMReadAll"
        Effect   = "Allow"
        Action   = ["iam:Get*", "iam:List*"]
        Resource = "*"
      },
      {
        # Mutate ONLY this project's IAM principals + the GitHub OIDC provider.
        # The resource scope (not the action list) is the control: bootstrap can
        # create/modify collective-* roles, the box instance profile, /collective/
        # users (the SES SMTP user), and the release OIDC provider — nothing else.
        Sid    = "IAMManageProjectPrincipals"
        Effect = "Allow"
        Action = "iam:*"
        Resource = [
          "arn:aws:iam::${local.account_id}:role/${var.name}-*",
          "arn:aws:iam::${local.account_id}:instance-profile/${var.name}-*",
          "arn:aws:iam::${local.account_id}:policy/${var.name}-*",
          "arn:aws:iam::${local.account_id}:user/collective/*",
          "arn:aws:iam::${local.account_id}:oidc-provider/token.actions.githubusercontent.com",
        ]
      },
    ]
  })
}

# ============================================================================
# Release (human) — set DESIRED_VERSION + rotate the APP secrets it ships
# (ANTHROPIC_API_KEY, GHCR_TOKEN, GITHUB_DEPLOY_TOKEN). Crown-jewel-blind by
# construction: PutParameter is scoped to exactly these four parameter ARNs and
# the KMS grant is ENCRYPT-ONLY (it can write a new SecureString value but cannot
# read any back, custody or otherwise — ADR-0125 §2). Cannot reach the box or
# change infra. The OIDC automation counterpart (op-release-ci) mirrors this in
# oidc.tf. (See the name-scoped vs path-split note in the ADR — identical
# boundary, no live-secret migration.)
# ============================================================================
locals {
  # The release-rotatable parameters (ADR-0125 `release/*` tier), addressed by
  # their CURRENT flat names so no live secret moves. DESIRED_VERSION is a String
  # (no KMS); the three tokens are SecureStrings (need kms:Encrypt on put).
  release_param_names = [
    "DESIRED_VERSION",
    "ANTHROPIC_API_KEY",
    "GHCR_TOKEN",
    "GITHUB_DEPLOY_TOKEN",
  ]
  release_param_arns = [
    for n in local.release_param_names :
    "arn:aws:ssm:${local.region_id}:${local.account_id}:parameter${var.ssm_prefix}/${n}"
  ]
}

resource "aws_iam_role" "op_release_admin" {
  count                = var.enable_operator_roles ? 1 : 0
  name                 = "${var.name}-op-release-admin"
  assume_role_policy   = local.operator_assume_role_policy
  max_session_duration = var.operator_max_session_seconds
  tags                 = { Capability = "release" }
}

resource "aws_iam_role_policy" "op_release_admin" {
  count = var.enable_operator_roles ? 1 : 0
  name  = "${var.name}-op-release-admin"
  role  = aws_iam_role.op_release_admin[0].id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = concat([
      {
        Sid      = "WriteReleaseParams"
        Effect   = "Allow"
        Action   = ["ssm:PutParameter"]
        Resource = local.release_param_arns
      },
      {
        Sid      = "DescribeParams"
        Effect   = "Allow"
        Action   = ["ssm:DescribeParameters"]
        Resource = "*"
      },
      ], var.enable_ssm ? [{
        # Encrypt-only: lets release write a new SecureString value, never read
        # one back. No Decrypt anywhere, so crown jewels stay unreadable.
        Sid      = "EncryptReleaseSecrets"
        Effect   = "Allow"
        Action   = ["kms:Encrypt"]
        Resource = aws_kms_key.secrets[0].arn
    }] : [])
  })
}

# ============================================================================
# Support · Operate — interactive shell on the box via SSM Session Manager
# (audited, no open port 22). Sees decrypted secrets in /etc/collective/env, so
# it is deliberate + logged. Scoped to THIS box + the standard shell document;
# can manage only its own sessions. Cannot change infra.
# ============================================================================
resource "aws_iam_role" "op_support_operate" {
  count                = var.enable_operator_roles ? 1 : 0
  name                 = "${var.name}-op-support-operate"
  assume_role_policy   = local.operator_assume_role_policy
  max_session_duration = var.operator_max_session_seconds
  tags                 = { Capability = "support-operate" }
}

resource "aws_iam_role_policy" "op_support_operate" {
  count = var.enable_operator_roles ? 1 : 0
  name  = "${var.name}-op-support-operate"
  role  = aws_iam_role.op_support_operate[0].id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid    = "StartShellSession"
        Effect = "Allow"
        Action = "ssm:StartSession"
        Resource = [
          local.box_instance_arn,
          "arn:aws:ssm:${local.region_id}:${local.account_id}:document/SSM-SessionManagerRunShell",
        ]
      },
      {
        Sid      = "ManageOwnSessions"
        Effect   = "Allow"
        Action   = ["ssm:TerminateSession", "ssm:ResumeSession"]
        Resource = "arn:aws:ssm:${local.region_id}:${local.account_id}:session/$${aws:username}-*"
      },
      {
        Sid      = "ReadInstanceForSession"
        Effect   = "Allow"
        Action   = ["ssm:DescribeSessions", "ssm:DescribeInstanceInformation", "ssm:GetConnectionStatus", "ec2:DescribeInstances"]
        Resource = "*"
      },
    ]
  })
}

# ============================================================================
# Support · Observe — read-only telemetry, NO shell, NO secret exposure. Reads
# box logs from CloudWatch (shipped by the Fluent Bit sidecar — see cloudwatch.tf
# + infra/prod/compose.observability.yml, gated enable_log_shipping) plus
# instance/disk/metric describe. Genuinely box-blind: it reaches logs through the
# AWS API, never the host. (Distinct from Observe·audit: this is the BOX plane;
# that is the AWS account plane — ADR-0125 §3.)
# ============================================================================
resource "aws_iam_role" "op_support_observe" {
  count                = var.enable_operator_roles ? 1 : 0
  name                 = "${var.name}-op-support-observe"
  assume_role_policy   = local.operator_assume_role_policy
  max_session_duration = var.operator_max_session_seconds
  tags                 = { Capability = "support-observe" }
}

resource "aws_iam_role_policy" "op_support_observe" {
  count = var.enable_operator_roles ? 1 : 0
  name  = "${var.name}-op-support-observe"
  role  = aws_iam_role.op_support_observe[0].id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid    = "ReadBoxTelemetry"
      Effect = "Allow"
      Action = [
        "ssm:DescribeInstanceInformation",
        "ssm:DescribeSessions",
        "ssm:GetConnectionStatus",
        "ec2:DescribeInstances",
        "ec2:DescribeVolumes",
        "cloudwatch:GetMetricData",
        "cloudwatch:ListMetrics",
        "cloudwatch:DescribeAlarms",
        "logs:DescribeLogGroups",
        "logs:DescribeLogStreams",
        "logs:GetLogEvents",
        "logs:FilterLogEvents",
        "logs:StartQuery",
        "logs:GetQueryResults",
      ]
      Resource = "*"
    }]
  })
}

# ============================================================================
# Observe · audit — control-plane read-only: infra state, `tofu plan` drift,
# resource inventory, CloudTrail. NEVER touches the box; NEVER reads a secret
# value. AWS-managed ReadOnlyAccess gives the broad read `tofu plan` needs (and
# returns SecureStrings only as ciphertext); the inline Deny on kms:Decrypt makes
# "no secret plaintext, ever" an explicit, audit-proof property.
# ============================================================================
resource "aws_iam_role" "op_observe_audit" {
  count                = var.enable_operator_roles ? 1 : 0
  name                 = "${var.name}-op-observe-audit"
  assume_role_policy   = local.operator_assume_role_policy
  max_session_duration = var.operator_max_session_seconds
  tags                 = { Capability = "observe-audit" }
}

resource "aws_iam_role_policy_attachment" "op_observe_audit_readonly" {
  count      = var.enable_operator_roles ? 1 : 0
  role       = aws_iam_role.op_observe_audit[0].name
  policy_arn = "arn:aws:iam::aws:policy/ReadOnlyAccess"
}

resource "aws_iam_role_policy" "op_observe_audit_no_decrypt" {
  count = var.enable_operator_roles ? 1 : 0
  name  = "${var.name}-op-observe-audit-no-decrypt"
  role  = aws_iam_role.op_observe_audit[0].id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid      = "NeverDecryptSecrets"
      Effect   = "Deny"
      Action   = ["kms:Decrypt", "kms:GenerateDataKey", "kms:GenerateDataKeyWithoutPlaintext"]
      Resource = "*"
    }]
  })
}

# ============================================================================
# Break-glass — full administrative override for emergencies a narrower role
# cannot resolve. AdministratorAccess, same MFA-gated trust, every assume a
# CloudTrail event. Kept SEPARATE from bootstrap so routine infra work never
# holds account-/Organizations-level power.
# ============================================================================
resource "aws_iam_role" "op_break_glass" {
  count                = var.enable_operator_roles ? 1 : 0
  name                 = "${var.name}-op-break-glass"
  assume_role_policy   = local.operator_assume_role_policy
  max_session_duration = var.operator_max_session_seconds
  tags                 = { Capability = "break-glass" }
}

resource "aws_iam_role_policy_attachment" "op_break_glass_admin" {
  count      = var.enable_operator_roles ? 1 : 0
  role       = aws_iam_role.op_break_glass[0].name
  policy_arn = "arn:aws:iam::aws:policy/AdministratorAccess"
}

# ============================================================================
# Box-side: SSM Session Manager grant — lets the support roles open sessions to
# the box (and lets you close port 22). Additive to the box's boot-trust grant
# (ADR-0101); the SSM agent ships in the Ubuntu 24.04 AMI. Gated on its own flag
# so the box role is untouched until you opt in; requires enable_ssm (the box
# role must exist). Closing port 22 (allowed_ssh_cidrs / the security group) is a
# separate, deliberate step once you've verified a session connects.
# ============================================================================
check "session_manager_needs_ssm" {
  assert {
    condition     = !var.enable_session_manager || var.enable_ssm
    error_message = "enable_session_manager requires enable_ssm = true (the box instance role must exist to attach the SSM grant)."
  }
}

resource "aws_iam_role_policy_attachment" "box_session_manager" {
  count      = var.enable_ssm && var.enable_session_manager ? 1 : 0
  role       = aws_iam_role.box[0].name
  policy_arn = "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore"
}
