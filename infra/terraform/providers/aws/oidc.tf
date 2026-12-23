# --- Release automation identity: GitHub OIDC (ADR-0126 §2) -------------------
#
# The keyless half of the Release capability. The release workflow exchanges its
# GitHub OIDC token for short-lived STS credentials — NO AWS access key is ever
# stored in GitHub (the anti-pattern this whole effort removes; cf. the static
# `ses_smtp` key). The assumed role (`op-release-ci`) carries the SAME boundary
# as the human op-release-admin: write only the four release parameters, encrypt-
# only on the secrets key, no box, no infra, no custody.
#
# Gated on `enable_github_oidc` (default OFF). The provider is account-global and
# may exist only ONCE per URL — if the account already has a
# `token.actions.githubusercontent.com` provider (something else uses OIDC),
# import it (`tofu import aws_iam_openid_connect_provider.github <arn>`) instead
# of letting this create a duplicate.

resource "aws_iam_openid_connect_provider" "github" {
  count          = var.enable_github_oidc ? 1 : 0
  url            = "https://token.actions.githubusercontent.com"
  client_id_list = ["sts.amazonaws.com"]
  # AWS now validates GitHub's OIDC tokens against its own trusted-CA store, so
  # this thumbprint is legacy/ignored for this provider — but the argument is
  # still required by the resource. This is GitHub's published value.
  thumbprint_list = ["6938fd4d98bab03faadb97b34396831e3780aea1"]

  tags = { Capability = "release-ci" }
}

# Trust: only the configured repo + environment may assume, and only with the
# `sts.amazonaws.com` audience. var.github_release_subjects pins the `sub` claim —
# default is `repo:eyelock/collective:environment:production`, matching the
# `production` environment the release.yml trigger job declares (ADR-0126). That
# pin works for both tag-push and manual dispatch and requires the `production`
# environment to exist in the repo (create it under Settings → Environments).
resource "aws_iam_role" "op_release_ci" {
  count                = var.enable_github_oidc ? 1 : 0
  name                 = "${var.name}-op-release-ci"
  max_session_duration = var.operator_max_session_seconds
  tags                 = { Capability = "release-ci" }

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Federated = aws_iam_openid_connect_provider.github[0].arn }
      Action    = "sts:AssumeRoleWithWebIdentity"
      Condition = {
        StringEquals = { "token.actions.githubusercontent.com:aud" = "sts.amazonaws.com" }
        StringLike   = { "token.actions.githubusercontent.com:sub" = var.github_release_subjects }
      }
    }]
  })
}

# Same boundary as the human release role (operators.tf): four release params,
# encrypt-only KMS, nothing else.
resource "aws_iam_role_policy" "op_release_ci" {
  count = var.enable_github_oidc ? 1 : 0
  name  = "${var.name}-op-release-ci"
  role  = aws_iam_role.op_release_ci[0].id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = concat([
      {
        Sid      = "WriteReleaseParams"
        Effect   = "Allow"
        Action   = ["ssm:PutParameter"]
        Resource = local.release_param_arns
      },
      ], var.enable_ssm ? [{
        Sid      = "EncryptReleaseSecrets"
        Effect   = "Allow"
        Action   = ["kms:Encrypt"]
        Resource = aws_kms_key.secrets[0].arn
    }] : [])
  })
}
