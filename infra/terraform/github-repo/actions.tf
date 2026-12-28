resource "github_actions_repository_permissions" "collective" {
  repository      = github_repository.collective.name
  enabled         = true
  allowed_actions = "selected"
  # Live setting: actions must be pinned to a full-length commit SHA.
  sha_pinning_required = true

  # Live allow-list: GitHub's own actions plus the patterns below; verified creators are not
  # allowed as a class.
  allowed_actions_config {
    github_owned_allowed = true
    verified_allowed     = false
    patterns_allowed = [
      "aws-actions/configure-aws-credentials@*",
      "docker/build-push-action@*",
      "docker/login-action@*",
      "docker/setup-buildx-action@*",
      "docker/setup-qemu-action@*",
      "dorny/paths-filter@*",
      "pnpm/action-setup@*",
      "sigstore/cosign-installer@*",
    ]
  }
}

# Workflows get a read-only GITHUB_TOKEN unless a job asks for more, and cannot approve PRs.
resource "github_workflow_repository_permissions" "collective" {
  repository                       = github_repository.collective.name
  default_workflow_permissions     = "read"
  can_approve_pull_request_reviews = false
}

# Secrets the workflows use, by name only. GitHub never returns a secret's value, so Terraform
# owns that each secret exists and writes a value only when it creates one; after that the value
# is ignored. Each is set with `gh secret set <NAME> -R eyelock/collective` and adopted by the
# import in imports.tf, so no token passes through Terraform or its state. Rotate with gh.
locals {
  actions_secrets = toset([
    "ANNOUNCE_TOKEN",      # release.yml: announce a prod release to the c1 gateway
    "ANNOUNCE_TOKEN_EDGE", # release.yml: announce an edge release to the c0 gateway
  ])
}

data "github_actions_secrets" "collective" {
  name = github_repository.collective.name
}

resource "github_actions_secret" "this" {
  for_each = local.actions_secrets

  repository  = github_repository.collective.name
  secret_name = each.key
  # The placeholder is never written: the precondition stops a create without a real value, and
  # ignore_changes stops an update.
  value = lookup(var.actions_secrets, each.key, "unset")

  lifecycle {
    ignore_changes = [value]

    precondition {
      condition     = contains(keys(var.actions_secrets), each.key) || contains(data.github_actions_secrets.collective.secrets[*].name, each.key)
      error_message = "${each.key} does not exist yet: set it with `gh secret set ${each.key} -R eyelock/collective` (see README.md), then plan again."
    }
  }
}

# Repository variables the workflows read (release.yml). Not secrets: the gateway URLs the release
# announcement posts to. AWS_RELEASE_ROLE_ARN (release.yml's SSM trigger) is not set today; add it
# here when it is.
resource "github_actions_variable" "this" {
  for_each = {
    ANNOUNCE_GATEWAY_URL      = "https://c1.collectives.eyelock.net"
    ANNOUNCE_GATEWAY_URL_EDGE = "https://c0.collectives.eyelock.net"
  }

  repository    = github_repository.collective.name
  variable_name = each.key
  value         = each.value
}

# The environment release.yml's trigger job declares. AWS's OIDC trust for op-release-ci pins it
# (infra/terraform/providers/aws/oidc.tf), so only refs allowed here can assume that role: main and
# develop (a manual dispatch runs on a branch) and release tags. A pull request's merge ref,
# including one from a fork, matches none of them.
resource "github_repository_environment" "production" {
  repository          = github_repository.collective.name
  environment         = "production"
  can_admins_bypass   = true
  prevent_self_review = false

  deployment_branch_policy {
    protected_branches     = false
    custom_branch_policies = true
  }
}

resource "github_repository_environment_deployment_policy" "production" {
  for_each = {
    "branch:main"    = { branch_pattern = "main", tag_pattern = null }
    "branch:develop" = { branch_pattern = "develop", tag_pattern = null }
    "tag:v*"         = { branch_pattern = null, tag_pattern = "v*" }
  }

  repository     = github_repository.collective.name
  environment    = github_repository_environment.production.environment
  branch_pattern = each.value.branch_pattern
  tag_pattern    = each.value.tag_pattern
}
