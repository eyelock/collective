# OpenTofu + provider pins for the GitHub integration repos module.
# Production tooling is OpenTofu (`tofu`), chosen in ADR-0076 for the open
# licence + native state encryption. The HCL here is wire-compatible with
# Terraform 1.5.x (the pre-BUSL fork point), so `terraform validate` is a valid
# offline syntax/plan check when `tofu` isn't installed — see the runbook.
#
# This module is STANDALONE: own provider, own state, no dependency on the
# AWS or Hetzner provider roots. Run `tofu init` here independently.

terraform {
  required_version = ">= 1.6.0"

  required_providers {
    github = {
      source  = "integrations/github"
      version = "~> 6.0"
    }
  }
}

provider "github" {
  # GitHub org that owns all repos — matches var.org so the same module works
  # for a fork of the project hosted under a different org.
  owner = var.org

  # Prefer the GITHUB_TOKEN env var (CI/CD-safe, no secret in state).
  # var.github_token is the escape hatch for local workflows that can't set env.
  token = var.github_token
}
