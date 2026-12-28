# Gitflow: develop is the default branch and takes feature PRs; main moves only by release or
# hotfix PRs and carries the release tags. Neither takes a direct push. The branches themselves
# are git history, pushed from a clone, not created here.
#
# develop, main and hotfix/* each have one repository ruleset of required checks, and there is no
# classic branch protection. See .github/BRANCH_PROTECTION.md.

resource "github_branch_default" "develop" {
  repository = github_repository.collective.name
  branch     = "develop"
}

locals {
  # Rulesets by branch, with the status checks each requires. "All Clear" is the last job of the
  # ci workflow, which needs every other job; "Verify PR source branch" (protect-main.yml) runs
  # only on PRs into main, so main takes only develop, release/* and hotfix/*. "DCO sign-off" is
  # the DCO app's check (integration_id 15368), required on develop so every PR commit is
  # signed off. Merge methods: develop takes squash (feature PRs), merge (back-merges) and
  # rebase is blocked repository-wide; main takes merge commits only, so history on main is
  # the release and hotfix merges themselves.
  rulesets = {
    develop = {
      name   = "Develop Branch Protection"
      checks = [{ context = "All Clear" }, { context = "DCO sign-off", integration_id = 15368 }]
      merge  = ["merge", "squash", "rebase"]
    }
    main = {
      name   = "Main Branch Protection"
      checks = [{ context = "All Clear" }, { context = "Verify PR source branch" }]
      merge  = ["merge"]
    }
  }
}

resource "github_repository_ruleset" "this" {
  for_each = local.rulesets

  repository  = github_repository.collective.name
  name        = each.value.name
  target      = "branch"
  enforcement = "active"

  conditions {
    ref_name {
      include = ["refs/heads/${each.key}"]
      exclude = []
    }
  }

  # Repository admins (role 5) can bypass only through a pull request, never by pushing directly.
  bypass_actors {
    actor_id    = 5
    actor_type  = "RepositoryRole"
    bypass_mode = "pull_request"
  }

  rules {
    deletion         = true
    non_fast_forward = true

    # A pull request is required, with no approving review but every conversation resolved.
    pull_request {
      required_approving_review_count   = 0
      dismiss_stale_reviews_on_push     = false
      require_code_owner_review         = false
      require_last_push_approval        = false
      required_review_thread_resolution = true
      allowed_merge_methods             = each.value.merge
      # The live rulesets also set "require extra approval for unattributed changes" (true).
      # provider ~> 6.13 has no argument for it, so it is set in the UI and not described here.
    }

    required_status_checks {
      # Not strict: a PR need not be up to date with its base to merge (decided 2026-10-07), so
      # landing one PR does not send every other open PR round a rebase-and-rerun. ci.yml's
      # strict-check reads this flag live.
      strict_required_status_checks_policy = false
      do_not_enforce_on_create             = false

      dynamic "required_check" {
        for_each = each.value.checks
        content {
          context        = required_check.value.context
          integration_id = try(required_check.value.integration_id, null)
        }
      }
    }
  }
}

# Another ruleset, on develop and main at once: no deletion and no force-push, with no bypass actor
# at all, so it holds even for admins. It overlaps the per-branch rulesets above on purpose: the
# per-branch ones allow an admin to bypass through a pull request; this one never allows it.
resource "github_repository_ruleset" "never_delete" {
  repository  = github_repository.collective.name
  name        = "Never Delete Main or Develop"
  target      = "branch"
  enforcement = "active"

  conditions {
    ref_name {
      include = ["refs/heads/main", "refs/heads/develop"]
      exclude = []
    }
  }

  rules {
    deletion         = true
    non_fast_forward = true
  }
}

# Hotfix branches: no deletion or force-push, and the checks must pass, with no bypass actor. Not
# enforced on create, so the branch can be cut. No pull request rule.
resource "github_repository_ruleset" "hotfix" {
  repository  = github_repository.collective.name
  name        = "Hotfix Branch Protection"
  target      = "branch"
  enforcement = "active"

  conditions {
    ref_name {
      include = ["refs/heads/hotfix/*"]
      exclude = []
    }
  }

  rules {
    deletion         = true
    non_fast_forward = true

    required_status_checks {
      strict_required_status_checks_policy = false
      do_not_enforce_on_create             = true

      required_check {
        context        = "All Clear"
        integration_id = 15368
      }
      required_check {
        context        = "DCO sign-off"
        integration_id = 15368
      }
    }
  }
}

# Release tags: only repository admins (role 5) may create, move or delete a v* tag.
resource "github_repository_ruleset" "version_tags" {
  repository  = github_repository.collective.name
  name        = "Protect version tags"
  target      = "tag"
  enforcement = "active"

  conditions {
    ref_name {
      include = ["refs/tags/v*"]
      exclude = []
    }
  }

  bypass_actors {
    actor_id    = 5
    actor_type  = "RepositoryRole"
    bypass_mode = "always"
  }

  rules {
    creation = true
    update   = true
    deletion = true
  }
}

# Classic branch protection predates the rulesets and is removed once each ruleset is active, so
# the rulesets stay the single source of truth. It was never in Terraform, so it is deleted
# through the API rather than destroyed. Succeeds when the protection is already gone.
resource "terraform_data" "remove_classic_protection" {
  for_each = local.rulesets

  triggers_replace = [github_repository_ruleset.this[each.key].ruleset_id]

  provisioner "local-exec" {
    command = <<-EOT
      gh api -X DELETE repos/${var.owner}/${github_repository.collective.name}/branches/${each.key}/protection --silent \
        || ! gh api repos/${var.owner}/${github_repository.collective.name}/branches/${each.key}/protection --silent 2>/dev/null
    EOT
  }
}
