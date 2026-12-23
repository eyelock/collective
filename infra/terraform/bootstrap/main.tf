# Bootstrap: create the S3 buckets that everything else stores state + backups in.
#
# This is the chicken-and-egg resolver. It runs with LOCAL state (no backend
# block here on purpose) because the buckets it creates are what the real backend
# needs. Run it once per account; thereafter the providers/<name> roots point
# their S3 backend at the tfstate bucket.
#
# TWO buckets, both locked down identically (versioned / SSE / public-access
# blocked / prevent_destroy):
#   - archive (`<name>-archive-<account>`): pgBackRest repo (ADR-0108) + deploy
#     artifacts. The box's IAM is path-scoped to this bucket's backup prefix only.
#   - tfstate (`<name>-tfstate-<account>`): OpenTofu remote state, ONE bucket per
#     jurisdiction holding EVERY box's state keyed `<provider>/<installation>/box.tfstate`
#     (ADR-0111). Separate from archive so the box never has any reach to state,
#     and so a box's backup blast-radius can never touch the state of its siblings.

terraform {
  required_version = ">= 1.6.0"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.71"
    }
  }
}

provider "aws" {
  region = var.region
  default_tags {
    tags = {
      Project   = var.name
      ManagedBy = "opentofu"
      Purpose   = "tofu-state-and-archive"
    }
  }
}

variable "region" {
  description = "AWS region for the state/archive bucket."
  type        = string
}

variable "name" {
  description = "Name prefix (matches the providers/<name> var of the same name)."
  type        = string
  default     = "collective"
}

data "aws_caller_identity" "current" {}

# --- Archive bucket: pgBackRest repo + deploy artifacts -----------------------
# (Resource label kept as `state` to avoid relabelling existing local state; it
# is the ARCHIVE bucket. Remote tofu state now lives in `tfstate` below.)
resource "aws_s3_bucket" "state" {
  bucket = "${var.name}-archive-${data.aws_caller_identity.current.account_id}"

  # Guard against `tofu destroy` nuking the bucket that holds all backups.
  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_s3_bucket_versioning" "state" {
  bucket = aws_s3_bucket.state.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "state" {
  bucket = aws_s3_bucket.state.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
    bucket_key_enabled = true
  }
}

resource "aws_s3_bucket_public_access_block" "state" {
  bucket                  = aws_s3_bucket.state.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

# S8 (0.6-closeout, #435): versioning was enabled with no lifecycle rule, so
# every noncurrent pgBackRest/deploy-artifact version has accumulated forever —
# pure storage-cost waste with no operational value (pgBackRest already manages
# its own retention via PGBACKREST_REPO1_RETENTION_FULL; a noncurrent S3 version
# is not that retention, it's an accidental second copy of whatever the repo
# overwrote). 90 days of noncurrent-version history is ample "oops, undo an
# overwrite" cover; incomplete multipart uploads (an interrupted large restore
# artifact push) are aborted after 7 days so they stop being billed at all.
resource "aws_s3_bucket_lifecycle_configuration" "state" {
  bucket = aws_s3_bucket.state.id

  rule {
    id     = "expire-noncurrent-versions"
    status = "Enabled"

    # Empty filter = apply to every object in the bucket (no prefix scoping).
    filter {}

    noncurrent_version_expiration {
      noncurrent_days = 90
    }

    abort_incomplete_multipart_upload {
      days_after_initiation = 7
    }
  }
}

# --- tfstate bucket: OpenTofu remote state (ADR-0111) -------------------------
# One per jurisdiction; every box's state lives here under its own key. The
# providers/<name> backend points here (NOT the archive bucket). The box never
# touches this bucket — its IAM is scoped to the archive backup prefix only.
resource "aws_s3_bucket" "tfstate" {
  bucket = "${var.name}-tfstate-${data.aws_caller_identity.current.account_id}"

  # Guard against `tofu destroy` nuking the bucket that holds all remote state.
  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_s3_bucket_versioning" "tfstate" {
  bucket = aws_s3_bucket.tfstate.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "tfstate" {
  bucket = aws_s3_bucket.tfstate.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
    bucket_key_enabled = true
  }
}

resource "aws_s3_bucket_public_access_block" "tfstate" {
  bucket                  = aws_s3_bucket.tfstate.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

# S8 (0.6-closeout, #435): same rationale as the archive bucket above — this
# bucket holds one box.tfstate per installation (tiny objects, but versioned
# with no expiry since ADR-0111 stood it up). 90-day noncurrent-version expiry
# still leaves plenty of "revert a bad apply's state" headroom; state files
# never multipart-upload in practice, but the abort rule is free insurance.
resource "aws_s3_bucket_lifecycle_configuration" "tfstate" {
  bucket = aws_s3_bucket.tfstate.id

  rule {
    id     = "expire-noncurrent-versions"
    status = "Enabled"

    # Empty filter = apply to every object in the bucket (no prefix scoping).
    filter {}

    noncurrent_version_expiration {
      noncurrent_days = 90
    }

    abort_incomplete_multipart_upload {
      days_after_initiation = 7
    }
  }
}

output "archive_bucket" {
  description = "pgBackRest repo + deploy artifacts bucket (the box's IAM is path-scoped to its backup prefix)."
  value       = aws_s3_bucket.state.bucket
}

output "tfstate_bucket" {
  description = "Remote OpenTofu state bucket. Feed to `tofu init -backend-config=bucket=<this>` (or set `bucket` in the git-ignored providers/aws/<installation>.backend.hcl)."
  value       = aws_s3_bucket.tfstate.bucket
}
