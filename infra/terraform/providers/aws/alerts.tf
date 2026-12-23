# --- Ops alerting: the page target for the backup guardrail + disk watch ------
# (ADR-0108)
#
# One SNS topic the box publishes to when something needs a human BEFORE it
# becomes an outage: the deploy-time pgbackrest-check guardrail (archiving off
# because the repo isn't proven) and the disk-usage watch (≥80%). The topic ARN
# is published to SSM (non-secret String) so the box scripts resolve it the same
# way they read everything else. Email subscription is optional — set
# var.alert_email; you confirm the subscription from your inbox once.

# Singleton, owned by "default" only — one page target account-wide, not one
# per box.
resource "aws_sns_topic" "alerts" {
  count = var.enable_ssm && terraform.workspace == "default" ? 1 : 0
  name  = "${var.name}-ops-alerts"
  tags  = { Class = "ops" }
}

resource "aws_sns_topic_subscription" "alerts_email" {
  count     = var.enable_ssm && terraform.workspace == "default" && var.alert_email != "" ? 1 : 0
  topic_arn = aws_sns_topic.alerts[0].arn
  protocol  = "email"
  endpoint  = var.alert_email
}

# Box scripts (deploy.sh guardrail, disk-watch) read this to know where to page.
resource "aws_ssm_parameter" "alert_topic_arn" {
  count = var.enable_ssm && terraform.workspace == "default" ? 1 : 0
  name  = "${var.ssm_prefix}/ALERT_TOPIC_ARN"
  type  = "String"
  value = aws_sns_topic.alerts[0].arn
  tags  = { Class = "ops" }
}

# The box may publish to THIS topic — and nothing else. Additive to box_secrets
# / box_backups (least privilege; the SSM/KMS and S3 grants stand unchanged).
#
# ADR-0172 FIX: this was gated to the "default" workspace only, on the
# now-stale assumption that "default" is where the real box lives. Since the
# Phase C cutover (#563), the real box is a non-default workspace (cutover2
# today) — so the LIVE box had no sns:Publish grant at all, and the deploy-time
# backup guardrail / disk-usage watch (ADR-0108) silently couldn't page.
# Gated the same way the box's other policies are (non-default workspace); the
# SNS topic ARN is hand-built (not `aws_sns_topic.alerts[0].arn`) because that
# resource only exists in "default"'s state — same pattern already used for
# cross-workspace SNS access in backups.tf's cutover_box_ops policy.
resource "aws_iam_role_policy" "box_alerts" {
  count = var.enable_ssm && terraform.workspace != "default" ? 1 : 0
  name  = "${var.name}-box-alerts"
  role  = aws_iam_role.box[0].id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid      = "PublishAlerts"
      Effect   = "Allow"
      Action   = "sns:Publish"
      Resource = "arn:aws:sns:${data.aws_region.current.name}:${data.aws_caller_identity.current.account_id}:${var.name}-ops-alerts"
    }]
  })
}
