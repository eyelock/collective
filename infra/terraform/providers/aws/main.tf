# AWS implementation of the Collective box contract.
#   EC2 (Ubuntu LTS via SSM, never a hardcoded AMI) + security group (22/80/443)
#   + the shared cloud-init + gp3 root + an S3 bucket (versioned/encrypted/locked)
#   + optional Route53 behind enable_dns.

provider "aws" {
  region = var.region

  default_tags {
    tags = merge(
      {
        Project   = var.name
        ManagedBy = "opentofu"
        Contract  = "modules/README.md"
      },
      var.tags,
    )
  }
}

locals {
  # The shared, provider-agnostic box bootstrap. Written once at the contract
  # level; every provider feeds the SAME user-data (ADR-0076).
  user_data = templatefile("${path.module}/../../modules/cloud-init.yaml.tftpl", {
    deploy_user        = var.deploy_user
    deploy_user_pubkey = var.ssh_public_key
    aws_region         = var.region
    base_domain        = var.domain
    acme_email         = var.acme_email
    # Persistent data volume (ADR-0112 P2): when a subnet (→ fixed AZ) is pinned a
    # separate EBS volume holds Postgres/Keycloak/Caddy data so it survives box
    # replacement. cloud-init mounts it + the deploy applies the bind-mount overlay.
    # The device is DISCOVERED at boot (the only non-root disk) — never pinned to a
    # name — because Nitro renames /dev/sdf → /dev/nvme*n1 unpredictably.
    data_volume_enabled = var.subnet_id != ""
    # When off (the DR drill), cloud-init skips the SSM secret-fetch, release
    # bootstrap, and auto-updater — the box comes up as a clean docker host the
    # operator drives by hand. Keeps SSH + docker + the cloud-init.done marker.
    ssm_enabled = var.enable_ssm
    # First-boot tarball tag override (#519) — see the variable's description.
    bootstrap_tag = var.bootstrap_tag
    # Restore-target hold + archive-write posture (#519) — see the variables.
    awaiting_restore = var.awaiting_restore
    archive_write    = var.enable_box_archive_write
    # Pre-DNS-flip TLS posture (#519 catch #10) — see the variable.
    ingress_tls = var.ingress_tls_pending ? "pending" : "live"
  })

  # Parent zone name for subdomain delegation (e.g. "eyelock.net" from
  # "collectives.eyelock.net"). Only used when enable_dns = true; safe because
  # the check block enforces domain is non-empty in that case.
  parent_zone_name = var.enable_dns ? join(".", slice(split(".", var.domain), 1, length(split(".", var.domain)))) : ""
}

# --- AMI: latest Ubuntu LTS via the public SSM parameter (never a pinned id) ---
# Canonical publishes the current Ubuntu 24.04 LTS AMI id per region under this
# well-known SSM path; resolving it keeps the module region-portable and patched.
data "aws_ssm_parameter" "ubuntu_lts" {
  # arch segment tracks var.instance_arch (S8, 0.6-closeout #435) — Graviton
  # (t4g.*) needs the arm64 AMI; the amd64 default matches today's t3a.large.
  name = "/aws/service/canonical/ubuntu/server/24.04/stable/current/${var.instance_arch}/hvm/ebs-gp3/ami-id"
}

# --- SSH key pair -------------------------------------------------------------
# ADR-0172: gated to non-default workspaces, same pattern as DNS/KMS's own
# `terraform.workspace == "default"` singleton gate, inverted — the box lives in
# whichever workspace is currently promoted (e.g. cutover2), never "default".
# Without this, "default" still declares the box unconditionally even after its
# state is stripped during a decommission (#563), and a blanket apply there
# would silently stand up a second, duplicate box.
resource "aws_key_pair" "deploy" {
  count      = terraform.workspace != "default" ? 1 : 0
  key_name   = "${local.box_name}-deploy"
  public_key = var.ssh_public_key
}

# --- Networking: default VPC lookup (skipped when vpc_id is supplied) ---------
data "aws_vpc" "default" {
  count   = var.vpc_id == null ? 1 : 0
  default = true
}

locals {
  vpc_id = var.vpc_id != null ? var.vpc_id : data.aws_vpc.default[0].id

  # Box resources (keypair, security group, instance, data volume) must not
  # collide with a prod box in the SAME AWS account — the DR/portability drill
  # runs in its own OpenTofu workspace alongside prod. The default workspace
  # (prod) keeps the bare var.name so its state never drifts; any other
  # workspace (e.g. "drill") gets a workspace-suffixed box name. The archive
  # bucket lookup and the Project tag deliberately stay on var.name — they
  # reference shared/real resources, not the throwaway box.
  box_name = terraform.workspace == "default" ? var.name : "${var.name}-${terraform.workspace}"
}

resource "aws_security_group" "box" {
  count       = terraform.workspace != "default" ? 1 : 0
  name        = "${local.box_name}-box"
  description = "Collective box: SSH (restricted) + HTTP/HTTPS (world)."
  vpc_id      = local.vpc_id

  # No rule at all when allowed_ssh_cidrs is empty (port 22 closed; use SSM Session
  # Manager). An ingress block with an empty cidr_blocks list is not a valid rule.
  dynamic "ingress" {
    for_each = length(var.allowed_ssh_cidrs) > 0 ? [1] : []
    content {
      description = "SSH (restricted to allowed_ssh_cidrs)"
      from_port   = 22
      to_port     = 22
      protocol    = "tcp"
      cidr_blocks = var.allowed_ssh_cidrs
    }
  }

  ingress {
    description = "HTTP (Caddy ACME + redirect)"
    from_port   = 80
    to_port     = 80
    protocol    = "tcp"
    cidr_blocks = ["0.0.0.0/0"]
  }

  ingress {
    description = "HTTPS (Caddy TLS - the app)"
    from_port   = 443
    to_port     = 443
    protocol    = "tcp"
    cidr_blocks = ["0.0.0.0/0"]
  }

  egress {
    description = "All outbound (image pulls, ACME, S3 archive, SMTP relay)"
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

# KMS, IAM, and SecureString SSM params live in secrets.tf (ADR-0101).

# --- The box ------------------------------------------------------------------
resource "aws_instance" "box" {
  count                  = terraform.workspace != "default" ? 1 : 0
  ami                    = data.aws_ssm_parameter.ubuntu_lts.value
  instance_type          = var.instance_size
  key_name               = aws_key_pair.deploy[0].key_name
  vpc_security_group_ids = [aws_security_group.box[0].id]
  # Pin the box to a subnet (→ fixed AZ) when set, so the persistent data volume
  # (AZ-local) re-attaches across box replacements. Unset = AWS default subnet
  # (no persistent volume — see var.subnet_id).
  subnet_id = var.subnet_id != "" ? var.subnet_id : null
  # Boot-trust identity for SECRET_SOURCE=ssm (ADR-0101). Null when enable_ssm is
  # off (the drill) — no role attached, so no SSM/KMS reach. This IS the trust
  # root: the box reads its secrets via this identity, no bootstrap secret on disk.
  iam_instance_profile = var.enable_ssm ? aws_iam_instance_profile.box[0].name : (var.enable_archive_read ? aws_iam_instance_profile.drill[0].name : null)
  user_data            = local.user_data

  # Re-create (not in-place) if the bootstrap changes — the box is cattle.
  user_data_replace_on_change = true

  root_block_device {
    volume_type           = "gp3"
    volume_size           = var.root_volume_gb
    encrypted             = true
    delete_on_termination = true
  }

  metadata_options {
    http_tokens   = "required" # IMDSv2 only
    http_endpoint = "enabled"
    # Containers (the pgBackRest sidecar uses the instance role via IMDS, with
    # repo1-s3-key-type=auto) reach IMDSv2 only through an extra network hop off
    # the docker bridge, so the token TTL must allow ≥ 2 hops. The AWS default of
    # 1 lets the HOST reach IMDS but silently starves in-container AWS clients —
    # which left a fresh box unable to take any backup (ADR-0108). In-place change.
    http_put_response_hop_limit = 2
  }

  tags = { Name = "${local.box_name}-box" }
}

# --- Persistent data volume (ADR-0112 P2) -------------------------------------
# A separate EBS volume holds the box's stateful Docker volumes (Postgres,
# Keycloak, Caddy certs) bind-mounted at /mnt/collective-data via the
# compose.data-volume.yml overlay. Because it is its own resource (NOT the
# instance's root_block_device), it SURVIVES box replacement — cloud-init mounts
# it on the new instance and the data is intact. AZ-local, so the box is pinned
# to one subnet/AZ (var.subnet_id) for it to re-attach; see ENH #255.
#
# Only created when a subnet is pinned. The cutover MUST happen while the box has
# no real data (fresh empty volume) — once real tenant data exists, switching is
# a live migration. prevent_destroy guards the data against `tofu destroy`.
resource "aws_ebs_volume" "data" {
  count             = var.subnet_id != "" && terraform.workspace != "default" ? 1 : 0
  availability_zone = data.aws_subnet.box[0].availability_zone
  size              = var.persistent_data_volume_gb
  type              = "gp3"
  encrypted         = true

  tags = { Name = "${local.box_name}-data" }

  lifecycle {
    prevent_destroy = true
  }
}

data "aws_subnet" "box" {
  count = var.subnet_id != "" ? 1 : 0
  id    = var.subnet_id
}

resource "aws_volume_attachment" "data" {
  count       = var.subnet_id != "" && terraform.workspace != "default" ? 1 : 0
  device_name = "/dev/sdf"
  volume_id   = aws_ebs_volume.data[0].id
  instance_id = aws_instance.box[0].id
  # On box replacement the old instance is terminated (volume freed cleanly), then
  # this re-attaches to the new instance. No force_detach — the data is live. If a
  # rare detach-race makes the apply error ("VolumeInUse"), just re-run `tofu apply`
  # once the old instance has fully terminated; nothing is lost.
}

# --- S3 bucket: pgBackRest archive + deploy artifacts + state -----------------
# ONE bucket per account, created by bootstrap/ (it must pre-exist to hold THIS
# root's state — the chicken-and-egg). We reference it here rather than declaring
# it, so a single bucket transparently serves state + archive + artifacts and the
# two roots never fight over the same global name. (versioned/encrypted/locked is
# guaranteed by bootstrap.)
data "aws_caller_identity" "current" {}

data "aws_s3_bucket" "archive" {
  bucket = "${var.name}-archive-${data.aws_caller_identity.current.account_id}"
}

# Guard: DNS on requires a domain. A check block (not a var validation) so the
# cross-variable rule works across tofu + terraform 1.5+.
check "dns_needs_domain" {
  assert {
    condition     = !var.enable_dns || length(var.domain) > 0
    error_message = "domain must be set when enable_dns = true."
  }
}

# --- Optional DNS (off by default — domain pending) ---------------------------
# Look up the existing parent zone (e.g. eyelock.net) to wire the subdomain
# delegation automatically. Requires the parent zone to already be a hosted
# zone in this AWS account.
#
# Every resource below is gated on `terraform.workspace == "default"` in
# addition to var.enable_dns — the DNS zone/records are a real singleton, and
# prod.tfvars (which sets enable_dns = true) is shared across every workspace
# in this account (default/cutover2/drill/...), same as box_name's gating
# above. Without the workspace check, `tofu plan` in any non-default
# workspace tries to CREATE A SECOND HOSTED ZONE alongside the real one
# (found live, #578) — the zone only actually exists in the default
# workspace's state.
locals {
  # What the A-records point at: this box, unless pinned (var.dns_target_ip).
  # The DNS records below only ever materialize in the "default" workspace,
  # where (post-ADR-0172) aws_instance.box never exists — so dns_target_ip must
  # stay pinned for a real deploy; the box fallback only resolves in a
  # non-default workspace's own (unused, since its DNS records are gated off).
  dns_target = var.dns_target_ip != "" ? var.dns_target_ip : aws_instance.box[0].public_ip
}

data "aws_route53_zone" "parent" {
  count        = var.enable_dns && terraform.workspace == "default" ? 1 : 0
  name         = local.parent_zone_name
  private_zone = false
}

resource "aws_route53_zone" "primary" {
  count = var.enable_dns && terraform.workspace == "default" ? 1 : 0
  name  = var.domain
}

# NS delegation: tells resolvers that collectives.eyelock.net is authoritative
# in the new zone. Terraform manages this — no manual registrar step required.
resource "aws_route53_record" "subdomain_ns" {
  count   = var.enable_dns && terraform.workspace == "default" ? 1 : 0
  zone_id = data.aws_route53_zone.parent[0].zone_id
  name    = var.domain
  type    = "NS"
  ttl     = 300
  records = aws_route53_zone.primary[0].name_servers
}

resource "aws_route53_record" "apex" {
  count   = var.enable_dns && terraform.workspace == "default" ? 1 : 0
  zone_id = aws_route53_zone.primary[0].zone_id
  name    = var.domain
  type    = "A"
  ttl     = 60
  records = [local.dns_target]
}

# Wildcard so app subpaths/subdomains resolve to the one box (Caddy fans out).
resource "aws_route53_record" "wildcard" {
  count   = var.enable_dns && terraform.workspace == "default" ? 1 : 0
  zone_id = aws_route53_zone.primary[0].zone_id
  name    = "*.${var.domain}"
  type    = "A"
  ttl     = 60
  records = [local.dns_target]
}

# Explicit A records for the initial two collectives. DNS resolves explicit
# records ahead of the wildcard, making these the authoritative targets.
# When provision-collective adds a new collective, add a matching record here.
resource "aws_route53_record" "collective_c0" {
  count   = var.enable_dns && terraform.workspace == "default" ? 1 : 0
  zone_id = aws_route53_zone.primary[0].zone_id
  name    = "c0.${var.domain}"
  type    = "A"
  ttl     = 60
  records = [local.dns_target]
}

resource "aws_route53_record" "collective_c1" {
  count   = var.enable_dns && terraform.workspace == "default" ? 1 : 0
  zone_id = aws_route53_zone.primary[0].zone_id
  name    = "c1.${var.domain}"
  type    = "A"
  ttl     = 60
  records = [local.dns_target]
}

# --- Deployment-control SSM params: now out-of-band (#249, ADR-0110) ----------
# DESIRED_VERSION (operator/release-owned) and GITHUB_DEPLOY_TOKEN (secret) are no
# longer Terraform resources — they are written with `aws ssm put-parameter` and
# decoupled from state in removed.tf. The release process owns DESIRED_VERSION;
# Terraform applying it used to reset the live tag to a stale var, undoing releases.

# --- ADR-0172: box resources gained a count in this change -------------------
# These resources already exist live (in whichever workspace is currently
# promoted — cutover2 today) as bare, non-indexed resources. `moved` is
# Terraform's declarative address-rename mechanism: no destroy/create, no
# manual `terraform state mv`, verified zero-diff by `tofu plan` before it's
# ever applied for real. Safe to delete these once every workspace has applied
# past this change (state no longer remembers the old address either way).
moved {
  from = aws_key_pair.deploy
  to   = aws_key_pair.deploy[0]
}

moved {
  from = aws_security_group.box
  to   = aws_security_group.box[0]
}

moved {
  from = aws_instance.box
  to   = aws_instance.box[0]
}
