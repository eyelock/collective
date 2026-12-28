# Adopt the live repository into state. On a fresh state these import; once imported they are
# no-ops. To set the repository up from nothing (a new owner or name), delete this file first.
# The rulesets were created by hand before this configuration described them, so
# they are imported (ids read with `gh api repos/eyelock/collective/rulesets`). The production
# environment's deployment policies are not imported: none exist yet, so the first apply
# creates them.

import {
  to = github_repository.collective
  id = "collective"
}

import {
  to = github_branch_default.develop
  id = "collective"
}

import {
  to = github_issue_labels.collective
  id = "collective"
}

import {
  to = github_actions_repository_permissions.collective
  id = "collective"
}

import {
  to = github_workflow_repository_permissions.collective
  id = "collective"
}

import {
  to = github_repository_vulnerability_alerts.collective
  id = "collective"
}

import {
  to = github_repository_dependabot_security_updates.collective
  id = "collective"
}

import {
  to = github_repository_environment.production
  id = "collective:production"
}

import {
  for_each = toset(["ANNOUNCE_GATEWAY_URL", "ANNOUNCE_GATEWAY_URL_EDGE"])
  to       = github_actions_variable.this[each.key]
  id       = "collective:${each.key}"
}

# Set by hand with gh, so no token enters Terraform state; this adopts them.
import {
  for_each = toset(["ANNOUNCE_TOKEN", "ANNOUNCE_TOKEN_EDGE"])
  to       = github_actions_secret.this[each.key]
  id       = "collective:${each.key}"
}

# The rulesets, by their GitHub ruleset ids. The for_each keys match local.rulesets in branches.tf.
import {
  for_each = { develop = 30308534, main = 30308535 }
  to       = github_repository_ruleset.this[each.key]
  id       = "collective:${each.value}"
}

import {
  to = github_repository_ruleset.never_delete
  id = "collective:30308537"
}

import {
  to = github_repository_ruleset.hotfix
  id = "collective:30731688"
}

import {
  to = github_repository_ruleset.version_tags
  id = "collective:30312410"
}
