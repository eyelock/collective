# OpenTofu + provider pins for the AWS implementation of the box contract.
# Production tooling is OpenTofu (`tofu`), chosen in ADR-0076 for the open
# licence + native state encryption. The HCL here is wire-compatible with
# Terraform 1.5.x (the pre-BUSL fork point), so `terraform validate` is a valid
# offline syntax/plan check when `tofu` isn't installed — see the runbook.

terraform {
  required_version = ">= 1.6.0"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.70"
    }
  }
}
