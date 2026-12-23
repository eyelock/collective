# --- Box log shipping → CloudWatch (ADR-0125 Support·Observe) -----------------
#
# Completes the Observe capability: box logs reach CloudWatch Logs so the
# observe roles can read them with ZERO box access and no secret exposure
# (operators.tf already grants those roles logs:* read). This file owns the
# durable infra — the log GROUP + the box's WRITE grant. The shipping itself is a
# Fluent Bit sidecar (infra/prod/compose.observability.yml), which authenticates
# via the box INSTANCE ROLE over IMDS (hop limit 2, already set in main.tf for
# pgBackRest) — no static keys. json-file stays the primary Docker driver, so
# `docker logs` and the deploy.sh failure diagnostics are unaffected; this ships
# a COPY.
#
# Gated on `enable_log_shipping` (default OFF) + requires enable_ssm (the box
# role must exist). Inert until you enable it AND add the overlay to
# COLLECTIVE_COMPOSE_OVERLAY in /etc/collective/env.

check "log_shipping_needs_ssm" {
  assert {
    condition     = !var.enable_log_shipping || var.enable_ssm
    error_message = "enable_log_shipping requires enable_ssm = true (the box instance role must exist to attach the CloudWatch grant)."
  }
}

resource "aws_cloudwatch_log_group" "box" {
  count             = var.enable_log_shipping ? 1 : 0
  name              = "${var.ssm_prefix}/box"
  retention_in_days = var.log_retention_days
  tags              = { Class = "observability" }
}

# The box may write log streams to THIS group — and nothing else. Additive to the
# box's boot-trust / backups / alerts grants (least privilege; those stand). The
# group is pre-created above, so no CreateLogGroup is needed here.
resource "aws_iam_role_policy" "box_logs" {
  count = var.enable_ssm && var.enable_log_shipping && terraform.workspace != "default" ? 1 : 0
  name  = "${var.name}-box-logs"
  role  = aws_iam_role.box[0].id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid      = "ShipBoxLogs"
      Effect   = "Allow"
      Action   = ["logs:CreateLogStream", "logs:PutLogEvents", "logs:DescribeLogStreams"]
      Resource = [aws_cloudwatch_log_group.box[0].arn, "${aws_cloudwatch_log_group.box[0].arn}:*"]
    }]
  })
}
