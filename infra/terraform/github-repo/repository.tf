locals {
  public = var.visibility == "public"
}

resource "github_repository" "collective" {
  name        = var.repository
  description = "A platform for trusted groups to pool their professional expertise — amplified by AI agents, governed by per-consumer access policies, and metered from day one."
  visibility  = var.visibility
  topics = [
    "ai-agents",
    "golang",
    "htmx",
    "keycloak",
    "mcp",
    "postgresql",
  ]

  # The user-facing docs site (pages.tf).
  homepage_url = "https://${var.owner}.github.io/${var.repository}/"

  has_issues      = true
  has_discussions = true
  has_projects    = true
  has_wiki        = false
  is_template     = false

  # Gitflow (branches.tf): feature PRs are squash-merged into develop; release and hotfix PRs
  # into main, and the back-merges, are true merges. The per-branch rulesets restrict which
  # method each branch takes (main: merge only); these flags are the repository-wide ceiling.
  # Web-commit sign-off adds a Signed-off-by to commits made in the GitHub web UI, for the DCO.
  allow_squash_merge          = true
  allow_merge_commit          = true
  allow_rebase_merge          = false
  allow_auto_merge            = false
  allow_update_branch         = true
  delete_branch_on_merge      = true
  squash_merge_commit_title   = "COMMIT_OR_PR_TITLE"
  squash_merge_commit_message = "COMMIT_MESSAGES"
  merge_commit_title          = "MERGE_MESSAGE"
  merge_commit_message        = "PR_TITLE"
  web_commit_signoff_required = true

  # A destroy archives the repository instead of deleting it.
  archive_on_destroy = true

  # Secret scanning and push protection only work once the repository is public. Alerts and
  # security updates are separate resources (security.tf).
  security_and_analysis {
    secret_scanning {
      status = local.public ? "enabled" : "disabled"
    }
    secret_scanning_push_protection {
      status = local.public ? "enabled" : "disabled"
    }
  }

  lifecycle {
    prevent_destroy = true
  }
}
