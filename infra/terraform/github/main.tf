# GitHub integration repos for the Collective demo collective (c0).
# ADR-0070 (github-issues adapter) and the Store spine (ADR-0079) use GitHub
# repos as persistence backends for tasks, forum discussions, and store entries.
#
# Naming convention: c{N}-{persona}-gh{Kind}{NN}
#   N       = collective sequence number (0 → c0)
#   persona = partner slug (kai, noor, sam, priya, marcus, jo) or "collective"
#   Kind    = Issues | Discuss | Store | All  (All = multi-adapter target)
#   NN      = 2-digit sequence (01, 02, ...)
# The general workspace repo breaks convention: collective-{slug} (no persona).
#
# for_each (not count) so state keys are stable repo names — renaming one entry
# won't silently destroy/recreate an unrelated repo.

locals {
  repos = {
    # General collective workspace — the canonical repo for the collective itself.
    "collective-${var.collective_slug}" = {
      description     = "Collective ${var.collective_slug} — general workspace repo"
      kind            = "all"
      has_issues      = true
      has_discussions = true
      has_projects    = false
      has_wiki        = false
    }

    # Collective-scoped integration target (issues + discussions + store).
    "${var.collective_slug}-collective-ghAll01" = {
      description     = "Collective ${var.collective_slug} integration — issues + discussions + store"
      kind            = "all"
      has_issues      = true
      has_discussions = true
      has_projects    = false
      has_wiki        = false
    }

    # Kai — tasks backend.
    "${var.collective_slug}-kai-ghIssues01" = {
      description     = "Kai (${var.collective_slug}) — tasks/issues backend"
      kind            = "issues"
      has_issues      = true
      has_discussions = false
      has_projects    = false
      has_wiki        = false
    }

    # Kai — forum discussions backend.
    "${var.collective_slug}-kai-ghDiscuss01" = {
      description     = "Kai (${var.collective_slug}) — discussions/forums backend"
      kind            = "discussions"
      has_issues      = false
      has_discussions = true
      has_projects    = false
      has_wiki        = false
    }

    # Kai — store backend.
    "${var.collective_slug}-kai-ghStore01" = {
      description     = "Kai (${var.collective_slug}) — store backend"
      kind            = "store"
      has_issues      = false
      has_discussions = false
      has_projects    = false
      has_wiki        = false
    }

    # Noor — combined integration target (issues + discussions).
    "${var.collective_slug}-noor-ghAll01" = {
      description     = "Noor (${var.collective_slug}) — combined integration target"
      kind            = "all"
      has_issues      = true
      has_discussions = true
      has_projects    = false
      has_wiki        = false
    }
  }
}

resource "github_repository" "collective_repos" {
  for_each = local.repos

  name        = each.key
  description = each.value.description
  visibility  = var.default_visibility

  has_issues      = each.value.has_issues
  has_discussions = each.value.has_discussions
  has_projects    = each.value.has_projects
  has_wiki        = each.value.has_wiki
  has_downloads   = false

  # auto_init ensures a default branch exists from creation — the platform
  # clones the repo before any content is pushed, so this is required.
  auto_init = true

  # Squash preferred; rebase off to keep history linear and attribution clear.
  allow_squash_merge     = true
  allow_merge_commit     = true
  allow_rebase_merge     = false
  delete_branch_on_merge = true
}

# NOTE: github_repository_webhook resources are intentionally absent.
# Webhook URLs are GATEWAY_PUBLIC_URL/integrations/{id}/inbound — the gateway
# must be live before the URL is known. Register webhooks via the platform UI
# after the stack is deployed (Settings → Integrations → "Connect webhook").
