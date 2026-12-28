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

# The secrets and variables the release announcement uses (release.yml). All are optional: each is
# managed, and imported, only once it exists on GitHub. Until then plan skips it, and Terraform
# never creates one. The import blocks are here, not in imports.tf, so they stay when that file is
# deleted to set up from nothing: without them an apply would overwrite a secret set with gh.
data "github_actions_secrets" "collective" {
  name = var.repository
}

data "github_actions_variables" "collective" {
  name = var.repository
}

# Secrets, by name only. GitHub never returns a secret's value, so Terraform owns only that each
# one exists. Set or rotate with `gh secret set <NAME> -R eyelock/collective`, so no token passes
# through Terraform or its state.
locals {
  actions_secrets = setintersection(
    [
      "ANNOUNCE_TOKEN",      # release.yml: announce a prod release to the c1 gateway
      "ANNOUNCE_TOKEN_EDGE", # release.yml: announce an edge release to the c0 gateway
    ],
    data.github_actions_secrets.collective.secrets[*].name,
  )
}

import {
  for_each = local.actions_secrets
  to       = github_actions_secret.this[each.key]
  id       = "${var.repository}:${each.key}"
}

resource "github_actions_secret" "this" {
  for_each = local.actions_secrets

  repository  = github_repository.collective.name
  secret_name = each.key
  # The argument is required. The placeholder is never written: the secret is imported, and
  # ignore_changes stops an update.
  value = "unset"

  lifecycle {
    ignore_changes = [value]
  }
}

# Repository variables. Not secrets: the gateway URLs the release announcement posts to. Create one
# with `gh variable set`; from then on Terraform holds it at the value here. AWS_RELEASE_ROLE_ARN
# (release.yml's SSM trigger) is not set today; add it here when it is.
locals {
  actions_variables = {
    for name, value in {
      ANNOUNCE_GATEWAY_URL      = "https://c1.collectives.eyelock.net"
      ANNOUNCE_GATEWAY_URL_EDGE = "https://c0.collectives.eyelock.net"
    } : name => value
    if contains(data.github_actions_variables.collective.variables[*].name, name)
  }
}

import {
  for_each = local.actions_variables
  to       = github_actions_variable.this[each.key]
  id       = "${var.repository}:${each.key}"
}

resource "github_actions_variable" "this" {
  for_each = local.actions_variables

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
