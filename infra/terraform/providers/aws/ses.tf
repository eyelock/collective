# SES outbound email: domain identity + DKIM/SPF/DMARC records + SMTP IAM user.
#   Gate: everything is off (enable_ses = false) by default — the drill applies
#   cleanly without SES credentials. DNS records require BOTH enable_ses AND
#   enable_dns (can't write Route53 records without a hosted zone).
#   SES is outbound transport only; the app calls SMTP directly (ADR-0083).

# Guard: SES on requires a domain. Same pattern as dns_needs_domain in main.tf.
check "ses_needs_domain" {
  assert {
    condition     = !var.enable_ses || length(var.domain) > 0
    error_message = "domain must be set when enable_ses = true."
  }
}

# --- SES domain identity -------------------------------------------------------
# Registering a domain (not an email address) triggers EASY_DKIM token generation
# automatically — three CNAME values appear under dkim_signing_attributes.tokens.
resource "aws_sesv2_email_identity" "domain" {
  count          = var.enable_ses ? 1 : 0
  email_identity = var.domain
}

# --- DKIM CNAME records (3 per Amazon's EASY_DKIM spec) -----------------------
# Each token becomes a CNAME pointing back at the AmazonSES DKIM signing service.
# AWS validates all three before marking the domain as DKIM-verified.
resource "aws_route53_record" "ses_dkim" {
  count   = var.enable_ses && var.enable_dns ? 3 : 0
  zone_id = aws_route53_zone.primary[0].zone_id
  name    = "${aws_sesv2_email_identity.domain[0].dkim_signing_attributes[0].tokens[count.index]}._domainkey.${var.domain}"
  type    = "CNAME"
  ttl     = 300
  records = ["${aws_sesv2_email_identity.domain[0].dkim_signing_attributes[0].tokens[count.index]}.dkim.amazonses.com"]
}

# --- Custom MAIL FROM sub-domain -----------------------------------------------
# Deliverability best-practice: bounce/feedback mail originates from a dedicated
# subdomain rather than the SES default. behavior_on_mx_failure = USE_DEFAULT_VALUE
# means SES falls back gracefully if the MX hasn't propagated yet.
resource "aws_sesv2_email_identity_mail_from_attributes" "domain" {
  count            = var.enable_ses ? 1 : 0
  email_identity   = aws_sesv2_email_identity.domain[0].email_identity
  mail_from_domain = "mail.${var.domain}"

  # Fall back to the SES default MAIL FROM if our MX hasn't propagated yet.
  behavior_on_mx_failure = "USE_DEFAULT_VALUE"
}

# MX record on the mail subdomain — points at the SES inbound SMTP feedback endpoint.
resource "aws_route53_record" "ses_mail_from_mx" {
  count   = var.enable_ses && var.enable_dns ? 1 : 0
  zone_id = aws_route53_zone.primary[0].zone_id
  name    = "mail.${var.domain}"
  type    = "MX"
  ttl     = 300
  records = ["10 feedback-smtp.${var.region}.amazonses.com"]
}

# SPF record on the mail subdomain — authorises AmazonSES to send on its behalf.
resource "aws_route53_record" "ses_mail_from_spf" {
  count   = var.enable_ses && var.enable_dns ? 1 : 0
  zone_id = aws_route53_zone.primary[0].zone_id
  name    = "mail.${var.domain}"
  type    = "TXT"
  ttl     = 300
  records = ["\"v=spf1 include:amazonses.com ~all\""]
}

# --- DMARC policy record -------------------------------------------------------
# p=none (monitor-only) is safe to start; tighten to quarantine/reject once delivery
# is confirmed healthy. rua/ruf point at ses_notification_email for aggregate reports.
resource "aws_route53_record" "dmarc" {
  count   = var.enable_ses && var.enable_dns ? 1 : 0
  zone_id = aws_route53_zone.primary[0].zone_id
  name    = "_dmarc.${var.domain}"
  type    = "TXT"
  ttl     = 300
  records = ["\"v=DMARC1; p=none; rua=mailto:${var.ses_notification_email}; ruf=mailto:${var.ses_notification_email}; fo=1\""]
}

# --- IAM SMTP user -------------------------------------------------------------
# SES v2 SMTP auth uses IAM credentials. A dedicated least-privilege user keeps
# the SMTP secret isolated from all other IAM principals in the account.
resource "aws_iam_user" "ses_smtp" {
  count = var.enable_ses ? 1 : 0
  name  = "${var.name}-ses-smtp"
  path  = "/collective/"
}

# Minimal policy: only ses:SendRawEmail — nothing else is needed for SMTP relay.
resource "aws_iam_user_policy" "ses_smtp" {
  count = var.enable_ses ? 1 : 0
  name  = "${var.name}-ses-send"
  user  = aws_iam_user.ses_smtp[0].name
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = "ses:SendRawEmail"
      Resource = "*"
    }]
  })
}

# Access key — ses_smtp_password_v4 derives the SMTP password from the secret
# key using the SES v4 HMAC-SHA256 algorithm; Terraform computes it automatically.
resource "aws_iam_access_key" "ses_smtp" {
  count = var.enable_ses ? 1 : 0
  user  = aws_iam_user.ses_smtp[0].name
}
