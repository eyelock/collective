# AWS implementation of the box contract (modules/README.md). Variable NAMES are
# the contract seam — identical across providers; only `region`/`instance_size`
# semantics are AWS-flavoured.

variable "name" {
  description = "Name prefix for every resource + the Project tag."
  type        = string
  default     = "collective"
}

variable "region" {
  description = "AWS region the box + bucket live in (e.g. us-east-1, eu-central-1)."
  type        = string
}

variable "instance_size" {
  description = "EC2 instance type. t3a.large is the default — the shared multi-collective stack needs the headroom."
  type        = string
  default     = "t3a.large"
}

# S8 (0.6-closeout, #435): the Graviton (t4g.*) cutover halves EC2 cost for the
# same headroom, but a Graviton instance is arm64 hardware — it can only boot an
# arm64 AMI and can only run arm64 container images. instance_arch drives BOTH
# the Ubuntu AMI SSM lookup (main.tf, data.aws_ssm_parameter.ubuntu_lts) and is
# the thing you must keep in lockstep with instance_size's CPU family. Changing
# instance_size alone (e.g. to t4g.large) without also setting this to "arm64"
# resolves an amd64 AMI on ARM hardware — the instance will not boot.
variable "instance_arch" {
  description = "CPU architecture matching instance_size's family: \"amd64\" for t3/t3a/m5/..., \"arm64\" for Graviton (t4g/m6g/...). Selects the Ubuntu AMI (main.tf) and must match the arch the release images are published for (.github/workflows/release.yml build-push-action platforms)."
  type        = string
  default     = "amd64"
  validation {
    condition     = contains(["amd64", "arm64"], var.instance_arch)
    error_message = "instance_arch must be \"amd64\" or \"arm64\"."
  }
}

variable "ssh_public_key" {
  description = "Operator/deploy SSH PUBLIC key (OpenSSH format). The private half never enters this module or state."
  type        = string

  validation {
    condition     = can(regex("^ssh-", var.ssh_public_key))
    error_message = "ssh_public_key must be an OpenSSH public key starting with \"ssh-\". For prod, create the git-ignored prod.local.tfvars (copy prod.local.tfvars.example) and pass it: tofu plan -var-file=prod.tfvars -var-file=prod.local.tfvars."
  }
}

variable "allowed_ssh_cidrs" {
  description = "CIDRs allowed to reach port 22. Narrow this — the default is open to the world. An empty list closes port 22 (no ingress rule); then operators connect through SSM Session Manager (enable_session_manager)."
  type        = list(string)
  default     = ["0.0.0.0/0"]
}

variable "deploy_user" {
  description = "Non-root operator account cloud-init creates. Must match DEPLOY_USER in the deploy pipeline."
  type        = string
  default     = "deploy"
}

variable "root_volume_gb" {
  description = "Root EBS volume size in GB (gp3)."
  type        = number
  default     = 40
}

variable "subnet_id" {
  description = <<-EOT
    Pin the box to a specific subnet (and therefore a fixed AZ) so the persistent
    data volume (AZ-local) can re-attach across box replacements (ADR-0112 P2).
    Empty = AWS picks a default subnet and NO persistent data volume is created
    (rebuilds are destructive). Set to the box's CURRENT subnet to avoid a replace
    from the subnet change. The AZ-pin tradeoff is tracked in ENH #255.
  EOT
  type        = string
  default     = ""

  validation {
    condition     = var.subnet_id == "" || can(regex("^subnet-[0-9a-f]+$", var.subnet_id))
    error_message = "subnet_id must be empty or a real subnet id (subnet-...). A placeholder means prod.local.tfvars is missing: create it from prod.local.tfvars.example and pass -var-file=prod.local.tfvars after prod.tfvars. An empty subnet would drop the data volume and replace the box."
  }
}

variable "persistent_data_volume_gb" {
  description = "Size (GB, gp3) of the persistent data volume holding Postgres/Keycloak/Caddy state. Only used when subnet_id is set."
  type        = number
  default     = 50
}

variable "enable_dns" {
  description = "Create the Route53 hosted zone + records. Off by default — domain pending."
  type        = bool
  default     = false
}

variable "domain" {
  description = "The subdomain zone to delegate to Route53, e.g. collectives.eyelock.net — NOT the apex domain (your apex has other subdomains). Required when enable_dns — enforced by the check block in main.tf."
  type        = string
  default     = ""
}

variable "dns_target_ip" {
  description = "IP the apex/wildcard/c0/c1 A-records point at. Empty = this workspace's own box. Pin it during a multi-box cutover so DNS follows the tfvars, not whichever box this state happens to hold."
  type        = string
  default     = ""

  validation {
    condition     = var.dns_target_ip == "" || can(regex("^([0-9]{1,3}\\.){3}[0-9]{1,3}$", var.dns_target_ip))
    error_message = "dns_target_ip must be empty or an IPv4 address. A placeholder means prod.local.tfvars is missing: create it from prod.local.tfvars.example and pass -var-file=prod.local.tfvars after prod.tfvars."
  }
}

variable "vpc_id" {
  description = "VPC to place the box in. Null (default) uses the account's default VPC — set this if the default VPC has been deleted or you want a specific VPC."
  type        = string
  default     = null
}

variable "tags" {
  description = "Extra tags merged onto every taggable resource."
  type        = map(string)
  default     = {}
}

# --- Secret source: SSM Parameter Store (ADR-0101) ----------------------------
# All OFF by default so the drill applies the box module with no KMS/SSM/IAM and
# no secret material. Turn on (enable_ssm = true) for a real deployment, and
# supply the secret values via TF_VAR_* or a gitignored secrets.auto.tfvars.

variable "enable_ssm" {
  description = "Create the KMS key + SecureString SSM params + the box's instance role/profile. Off for the drill; on for a real SECRET_SOURCE=ssm deployment."
  type        = bool
  default     = false
}

variable "enable_archive_read" {
  description = "Attach a minimal READ-ONLY pgBackRest-repo instance role to the box (GetObject + prefix-scoped ListBucket, no writes, no SSM/KMS). For the DR restore drill: restore.sh reads S3 via the role like prod (repo1-s3-key-type=auto) with no static keys. Independent of enable_ssm."
  type        = bool
  default     = false
}

variable "enable_archive_write" {
  description = "Add write (PutObject/DeleteObject) to the enable_archive_read role. For an ADR-0163 cutover box serving real traffic before its full enable_ssm promotion: it must archive WAL + take backups. Never set for a drill."
  type        = bool
  default     = false
}

variable "awaiting_restore" {
  description = "Stand the box up as a RESTORE TARGET (#519): cloud-init drops /var/lib/collective/awaiting-restore, so the box converges its infra layer but holds all channel deploys until restore.sh succeeds and clears the marker. Avoids the empty-cluster channel deadlock (no realms yet) and its page churn. Set for the Phase-C swap box and DR boxes; leave false for a box that should deploy channels immediately."
  type        = bool
  default     = false
}

variable "enable_box_archive_write" {
  description = "Grant the enable_ssm box role write on the pgBackRest repo (the box_backups policy). Default TRUE — a real box must archive WAL + take backups. Set FALSE for a bootstrap-rehearsal box (#519): it then gets no archive access at all, deploy.sh's backup gate fails closed to archive_mode=off, and the throwaway box cannot touch the production backup chain."
  type        = bool
  default     = true
}

variable "ingress_tls_pending" {
  description = "Box boots BEFORE public DNS points at it (#519 catch #10): Caddy issues internal (locally-trusted) certificates instead of attempting ACME, and the deploy verify gate accepts the internal issuer for its HTTPS-ingress checks. Default FALSE — a live box does real ACME and verify is strict. Flip to live on the box at DNS cutover: edit COLLECTIVE_INGRESS_TLS in /etc/collective/bootstrap.conf to \"live\"; the next autoupdate tick recreates Caddy (ACME issues within seconds) and verify returns to strict."
  type        = bool
  default     = false
}

variable "ssm_prefix" {
  description = "Prefix every boot-trust SSM parameter lives under. IAM + the boot shim are scoped to exactly this path."
  type        = string
  default     = "/collective/prod"
}

# Boot-trust/operator secret VALUES are no longer Terraform variables (#249,
# ADR-0110). COLLECTIVE_ROOT_KEY, COLLECTIVE_ROOT_KEY_NEW, COLLECTIVE_SIGNING_KEY_PEM,
# POSTGRES_PASSWORD, KEYCLOAK_ADMIN_PASSWORD, ANTHROPIC_API_KEY, the 6 DEMO_*_PASSWORD,
# GITHUB_DEPLOY_TOKEN and DESIRED_VERSION are written out-of-band with
# `aws ssm put-parameter` (gen-secrets.sh / secrets.auto.tfvars.example), so a lost
# local file can never delete a live secret. Terraform owns the KMS key + IAM only.
# The one remaining sensitive var (pgbackrest_cipher_pass) is a dormant null-gated
# escape hatch — supply it out-of-band too in normal operation.

# --- Backups: pgBackRest → S3 (ADR-0108) --------------------------------------

variable "backup_bucket" {
  description = "pgBackRest S3 repo bucket. Empty = reuse the archive/state bucket (collective-archive-<account>) under backup_prefix; set a name for a DEDICATED bucket. The box's IAM is always scoped to <bucket>/<prefix>* only — never the tofu/ state."
  type        = string
  default     = ""
}

variable "backup_prefix" {
  description = "Path prefix inside backup_bucket for pgBackRest (no leading/trailing slash). Isolates backups from the tofu/ state when sharing the archive bucket."
  type        = string
  default     = "pgbackrest"
}

variable "pgbackrest_cipher_pass" {
  description = "PGBACKREST_REPO1_CIPHER_PASS — passphrase for client-side aes-256-cbc encryption of backups + WAL. 🔴 Lose it and existing backups are unreadable. Generate with `openssl rand -base64 48`. Required when enable_ssm."
  type        = string
  sensitive   = true
  default     = null
}

variable "alert_email" {
  description = "Email subscribed to the ops SNS topic — the disk-usage alarm and the deploy-time pgbackrest-check guardrail page here (ADR-0108). Empty = topic created, no subscription."
  type        = string
  default     = ""
}

# --- SES email (ADR-0102 delivery) --------------------------------------------

variable "enable_ses" {
  description = "Create SES domain identity + DKIM records + SMTP IAM user. Requires enable_dns for the DNS records."
  type        = bool
  default     = false
}

variable "ses_notification_email" {
  description = "Email address for DMARC aggregate/forensic reports and ACME notices. Not a polled mailbox — just a destination for system reports."
  type        = string
  default     = ""
}

# --- Infrastructure / deployment control --------------------------------------

variable "acme_email" {
  description = "Email Let's Encrypt uses for cert expiry notices (CADDY_ACME_EMAIL)."
  type        = string
  default     = "ops@collective.example.com"
}

variable "parent_domain" {
  description = "Apex zone that already exists in Route53 (e.g. eyelock.net). Kept for backward compatibility — main.tf computes the parent from var.domain automatically."
  type        = string
  default     = ""
}

variable "bootstrap_tag" {
  description = <<-EOT
    Release tag cloud-init's FIRST-BOOT bootstrap pulls /opt/collective from,
    overriding the default (/collective/prod/DESIRED_VERSION in SSM). Empty =
    use SSM. Needed when the bootstrap machinery itself is newer than the tag
    prod runs (#519: the split bootstrap ships in v0.6.0-rc.N while prod's
    DESIRED_VERSION is still v0.5.x — a fresh/rehearsal box must pull the RC to
    get fetch-secrets --layout split + deploy-infra.sh). First boot only; the
    autoupdate timer converges each channel per its own SSM parameter as usual.
    Changing this re-renders user_data and REPLACES the box — set it only when
    standing up a new box in a fresh workspace, never on a live workspace.
  EOT
  type        = string
  default     = ""
}

# DESIRED_VERSION, GITHUB_DEPLOY_TOKEN and the 6 DEMO_*_PASSWORD vars were removed
# (#249, ADR-0110) — those SSM params are now written out-of-band via put-parameter
# (gen-secrets.sh), not driven by a Terraform variable. The demo persona passwords
# are still injected into the c0 realm by gen-realms.sh and surfaced to the box via
# fetch-secrets.sh; only their SOURCE moved from tfvars to put-parameter.

# --- Operator capabilities (ADR-0125 model, ADR-0126 AWS mechanism) ------------
# The HUMAN-side IAM. All OFF by default so an apply is inert until you opt in —
# the box and existing infra are untouched. See operators.tf / oidc.tf and the
# operator-roles runbook.

variable "enable_operator_roles" {
  description = "Create the six MFA-gated, assume-role operator capability roles (bootstrap / release-admin / support-operate / support-observe / observe-audit / break-glass). Requires operator_principals."
  type        = bool
  default     = false
}

variable "operator_principals" {
  description = "ARNs of the thin, assume-only BASE identities allowed to assume the capability roles (MFA-gated). E.g. [\"arn:aws:iam::<ACCOUNT_ID>:user/op-base\"] or a specific operator's IAM user. Required when enable_operator_roles."
  type        = list(string)
  default     = []
}

variable "operator_max_session_seconds" {
  description = "Max STS session length for an assumed capability role (3600 = 1h). Bound how long a held capability lasts; raise only if a long `tofu apply` needs it."
  type        = number
  default     = 3600
}

variable "enable_session_manager" {
  description = "Attach AmazonSSMManagedInstanceCore to the box role so the support roles can open SSM Session Manager sessions (and you can close port 22). Requires enable_ssm."
  type        = bool
  default     = false
}

variable "enable_github_oidc" {
  description = "Create the GitHub Actions OIDC provider + the keyless op-release-ci role (no stored AWS key). If the account already has a token.actions.githubusercontent.com provider, import it instead (see oidc.tf)."
  type        = bool
  default     = false
}

variable "github_release_subjects" {
  description = "OIDC `sub` claims allowed to assume op-release-ci (StringLike). Default pins the `production` environment the release.yml trigger job declares — works for both tag-push and manual dispatch. Requires the `production` environment to exist in the repo. Use [\"repo:eyelock/collective:ref:refs/tags/*\"] instead to pin tag refs (dispatch from a branch then can't assume)."
  type        = list(string)
  default     = ["repo:eyelock/collective:environment:production"]
}

# --- Box log shipping → CloudWatch (ADR-0125 Support·Observe) ------------------

variable "enable_log_shipping" {
  description = "Create the CloudWatch log group + grant the box role to ship to it, so Observe reads box logs with no box access. Requires enable_ssm; the Fluent Bit sidecar (compose.observability.yml overlay) does the shipping. Off by default."
  type        = bool
  default     = false
}

variable "log_retention_days" {
  description = "Retention (days) on the box CloudWatch log group. 14 is a sane default for operational logs; raise for longer audit windows."
  type        = number
  default     = 14
}
