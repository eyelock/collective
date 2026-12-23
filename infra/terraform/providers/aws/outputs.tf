# Contract outputs (modules/README.md). Same NAMES across every provider so the
# deploy chain + drill are provider-blind.

output "public_ip" {
  description = "The box's public IPv4 — set as DEPLOY_HOST for the release pipeline. Null in the \"default\" workspace, which (ADR-0172) never has a box."
  value       = terraform.workspace != "default" ? aws_instance.box[0].public_ip : null
}

output "ssh_command" {
  description = "Ready-to-paste SSH for the drill / first login. Null in the \"default\" workspace, which (ADR-0172) never has a box."
  value       = terraform.workspace != "default" ? "ssh ${var.deploy_user}@${aws_instance.box[0].public_ip}" : null
}

output "bucket_name" {
  description = "S3 bucket for the pgBackRest archive + artifacts + state."
  value       = data.aws_s3_bucket.archive.bucket
}

output "bucket_endpoint" {
  description = "S3-compatible endpoint for the bucket's region."
  value       = "https://s3.${var.region}.amazonaws.com"
}

output "bucket_region" {
  description = "Region the bucket lives in (pgBackRest / state backend config)."
  value       = var.region
}

output "zone_id" {
  description = "Route53 hosted-zone id when enable_dns (default workspace only — see aws_route53_zone.primary's count), else null."
  value       = var.enable_dns && terraform.workspace == "default" ? aws_route53_zone.primary[0].zone_id : null
}

output "zone_nameservers" {
  description = "The nameservers assigned to the subdomain zone. Terraform automatically wires the NS delegation record in the parent zone (eyelock.net) — no manual registrar step needed. Null when enable_dns is false or the workspace isn't \"default\" (see aws_route53_zone.primary's count)."
  value       = var.enable_dns && terraform.workspace == "default" ? aws_route53_zone.primary[0].name_servers : null
}

# --- Secret source (ADR-0101) — null when enable_ssm is off -------------------
output "ssm_prefix" {
  description = "Prefix the boot-trust SecureString params live under. Pass to the box as SSM_PREFIX (the boot shim defaults to the same value)."
  value       = var.enable_ssm ? var.ssm_prefix : null
}

output "secrets_kms_key_arn" {
  description = "Customer-managed KMS key wrapping the SecureString params, else null."
  # Via the local, not the resource: since #517 only the default workspace OWNS
  # the key; every other enable_ssm workspace resolves it by alias lookup —
  # indexing the resource directly crashed the first non-default enable_ssm plan.
  value = var.enable_ssm ? local.secrets_kms_key_arn : null
}

output "box_instance_profile" {
  description = "Instance profile attached to the box (grants ssm:GetParameters + kms:Decrypt on the prefix/key only), else null. Null in the \"default\" workspace, which (ADR-0172) never has a box."
  value       = var.enable_ssm && terraform.workspace != "default" ? aws_iam_instance_profile.box[0].name : null
}

# --- SES (ADR-0102) -----------------------------------------------------------

output "ses_smtp_host" {
  description = "SES SMTP endpoint for the notification-sender integration instance."
  value       = var.enable_ses ? "email-smtp.${var.region}.amazonaws.com" : null
}

output "ses_smtp_port" {
  description = "SES SMTP port (STARTTLS)."
  value       = var.enable_ses ? 587 : null
}

output "ses_smtp_username" {
  description = "IAM access key ID for SMTP authentication (= the SMTP username)."
  value       = var.enable_ses ? aws_iam_access_key.ses_smtp[0].id : null
}

output "ses_smtp_password" {
  description = "Derived SES SMTP password (HMAC-SHA256 of the IAM secret key + region, v4). Sensitive."
  value       = var.enable_ses ? aws_iam_access_key.ses_smtp[0].ses_smtp_password_v4 : null
  sensitive   = true
}

output "ses_domain_identity_arn" {
  description = "SES domain identity ARN, else null."
  value       = var.enable_ses ? aws_sesv2_email_identity.domain[0].arn : null
}

# --- Operator capability roles (ADR-0125/0126) — null when disabled -----------

output "operator_role_arns" {
  description = "ARNs of the assume-role capability roles, keyed by capability. Put these in your ~/.aws/config `role_arn` profiles. Null when enable_operator_roles is off."
  value = var.enable_operator_roles ? {
    bootstrap       = aws_iam_role.op_bootstrap[0].arn
    release_admin   = aws_iam_role.op_release_admin[0].arn
    support_operate = aws_iam_role.op_support_operate[0].arn
    support_observe = aws_iam_role.op_support_observe[0].arn
    observe_audit   = aws_iam_role.op_observe_audit[0].arn
    break_glass     = aws_iam_role.op_break_glass[0].arn
  } : null
}

output "release_ci_role_arn" {
  description = "ARN of the GitHub-OIDC release role to set as the workflow's role-to-assume. Null when enable_github_oidc is off."
  value       = var.enable_github_oidc ? aws_iam_role.op_release_ci[0].arn : null
}

output "box_log_group" {
  description = "CloudWatch log group the box ships logs to (Support·Observe reads it). Null when enable_log_shipping is off."
  value       = var.enable_log_shipping ? aws_cloudwatch_log_group.box[0].name : null
}
