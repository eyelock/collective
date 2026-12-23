# OpenTofu + provider pins for the collective repository's own settings.
#
# STANDALONE root, like ../github (which manages the demo collective's integration
# repos, not this one): own provider, own state. Production tooling is OpenTofu
# (ADR-0076).

terraform {
  # use_lockfile (native S3 lock) needs OpenTofu 1.10+.
  required_version = ">= 1.10.0"

  required_providers {
    github = {
      source  = "integrations/github"
      version = "~> 6.13"
    }
  }

  # The jurisdiction's tfstate bucket (ADR-0111), keyed by what this root manages.
  # The bucket name holds the AWS account id, so it is not committed: supply it with
  # `tofu init -backend-config=github.backend.hcl` (copy github.backend.hcl.example).
  # State holds repository metadata only: no secret values (actions.tf).
  backend "s3" {
    key          = "github/collective/repo.tfstate"
    region       = "us-east-1"
    use_lockfile = true
    encrypt      = true
  }
}

# The token comes from GITHUB_TOKEN (`export GITHUB_TOKEN="$(gh auth token)"`); it
# needs the repo and workflow scopes and admin on the repository (rulesets, security).
provider "github" {
  owner = var.owner
}
