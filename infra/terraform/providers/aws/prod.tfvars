# Non-secret config for the `prod` box (a shared multi-tenant installation). COMMITTED so it travels with every checkout (#249, ADR-0110), and
# per-box so it never bleeds across boxes (ADR-0111) — pass it EXPLICITLY:
#   tofu init  -backend-config=prod.backend.hcl
#   tofu apply -var-file=prod.tfvars -var-file=prod.local.tfvars
# (There is deliberately no auto-loaded terraform.tfvars — that would merge into
# every box.) Nothing here is a secret: the SSH key is the PUBLIC half, the rest is
# region/domain/sizing. Secret VALUES live out-of-band in SSM (put-parameter — see
# secrets.auto.tfvars.example / gen-secrets.sh). var.region is THIS box's region.
#
# ⚠️ Before any `tofu apply`, drive `tofu plan` to ZERO changes on existing infra.
#    Several values below feed the box's cloud-init (user_data_replace_on_change =
#    true) or the key pair, so a wrong value makes the plan REPLACE the box (new
#    public IP → DNS break) or the key pair. The four marked VERIFY/FILL must match
#    what is actually deployed — confirm each against reality, then plan, then apply.

region     = "us-east-1"
domain     = "collectives.eyelock.net"
enable_dns = true
enable_ssm = true

# --- Instance size ------------------------------------------------------------
# Graviton (t4g.large, arm64). Changing instance family replaces the box, and an arm64
# box needs release images that publish linux/arm64 manifests (check with
# `docker manifest inspect ghcr.io/eyelock/collective-gateway:<tag>`). Sequence and
# rollback: docs/runbooks/change/aws-cost-reduction.md
instance_size = "t4g.large"
instance_arch = "arm64"

# Backups (ADR-0108). backup_prefix isolates the pgBackRest repo inside the shared
# archive/state bucket; alert_email subscribes to the ops SNS topic (confirm once).
backup_prefix = "pgbackrest"
alert_email   = "support@eyelock.net"

# --- VERIFY against the live box before apply (a mismatch is destructive) ------

# FILL: the EXACT deploy PUBLIC key, byte-for-byte (contents of
# ~/.ssh/collective_deploy.pub). A mismatch replaces aws_key_pair.deploy and,
# because it also feeds cloud-init, the box itself.
# The placeholder below is rejected by variable validation; the real key comes from the
# git-ignored prod.local.tfvars (see prod.local.tfvars.example), passed after this file.
ssh_public_key = "<ssh-public-key>"

# VERIFY: the email the box's Caddy currently uses for Let's Encrypt (CADDY_ACME_EMAIL).
# Feeds cloud-init → a mismatch REPLACES the box. Confirm against the running box.
acme_email = "support@eyelock.net"

# An empty list means no SSH ingress rule; operators connect through SSM Session Manager
# (enable_session_manager below): `aws ssm start-session --target <box-instance-id>`.
# Read the whole plan before applying, and stop if it would replace the box.
allowed_ssh_cidrs = []

# VERIFY: the CURRENT root EBS size in GB (`aws ec2 describe-volumes`). A smaller value
# than the live volume forces a replacement (data loss).
root_volume_gb = 80

# --- persistent data volume (ADR-0112 P2) -------------------------------------
# VERIFY: the box's CURRENT subnet id (`aws ec2 describe-instances` → SubnetId,
# or the tofu plan's aws_instance.box.subnet_id). Pinning it to the EXISTING
# subnet keeps the AZ fixed so the persistent data volume re-attaches across box
# replacements.
# ⚠️ A box replacement destroys the root volume's data. Setting subnet_id to the CURRENT
#    subnet only avoids an ADDITIONAL replace cause; it does not make a replacement
#    non-destructive. Empty here = no data volume at all. AZ-pin tradeoff: ENH #255.
# The real subnet id is kept OUT of git, in prod.local.tfvars (see prod.local.tfvars.example).
# The placeholder is rejected by variable validation, so a plan without that file fails
# loudly: an empty subnet_id would drop the data volume and REPLACE the box.
subnet_id = "<subnet-id>"

# Size of the persistent data volume (Postgres + Keycloak + Caddy certs). It is created
# empty; changing volumes once it holds data is a migration.
persistent_data_volume_gb = 50

# The box runs in its own workspace; the default workspace owns the shared singletons
# (Route53 zone and records, KMS secrets key, SNS alerts, backup-config SSM params) and
# points DNS at the box through this pin (ADR-0172).
# The real IP is kept OUT of git, in prod.local.tfvars (see prod.local.tfvars.example),
# passed after this file so it wins. The placeholder is rejected by variable validation.
dns_target_ip = "<box-ip>"

# --- Operator capabilities (ADR-0125/0126) — OFF until you enable them ---------
# Left commented so these flags change nothing until enabled. To roll out the human IAM:
#   1. Create/confirm your thin assume-only BASE identity and put its ARN below.
#   2. Uncomment enable_operator_roles + operator_principals, plan, review, apply.
#   3. With Session Manager enabled and SSH closed, verify a session connects with
#      `aws ssm start-session`.
#   4. Enable the GitHub OIDC release role and wire the workflow's role-to-assume
#      to the `release_ci_role_arn` output.
# See docs/runbooks/operator-roles.md.
#
# enable_operator_roles = true
# operator_principals   = ["arn:aws:iam::<ACCOUNT_ID>:user/<your-base-identity>"]
enable_session_manager = true
# enable_github_oidc     = true
# github_release_subjects = ["repo:eyelock/collective:ref:refs/tags/*"]
#
# Box log shipping → CloudWatch (Support·Observe reads box logs with no box
# access). Apply this flag, THEN add the overlay to /etc/collective/env:
#   COLLECTIVE_COMPOSE_OVERLAY=/opt/collective/compose.observability.yml
# enable_log_shipping = true
# log_retention_days  = 14
