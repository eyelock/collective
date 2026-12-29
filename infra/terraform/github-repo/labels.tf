# Authoritative: a label created in the UI and not listed here is removed on apply. So every label
# something else creates must be listed too: Dependabot's (dependencies and one per ecosystem,
# .github/dependabot.yml), the templates' (.github/ISSUE_TEMPLATE, DISCUSSION_TEMPLATE) and the
# workflows' (run-e2e, e2e-nightly.yml).
locals {
  labels = {
    # GitHub's defaults
    "bug"              = { color = "d73a4a", description = "Something isn't working" }
    "documentation"    = { color = "0075ca", description = "Improvements or additions to documentation" }
    "duplicate"        = { color = "cfd3d7", description = "This issue or pull request already exists" }
    "enhancement"      = { color = "a2eeef", description = "New feature or request" }
    "good first issue" = { color = "7057ff", description = "Good for newcomers" }
    "help wanted"      = { color = "008672", description = "Extra attention is needed" }
    "invalid"          = { color = "e4e669", description = "This doesn't seem right" }
    "question"         = { color = "d876e3", description = "Further information is requested" }
    "wontfix"          = { color = "ffffff", description = "This will not be worked on" }

    # Collective's own
    "accessibility"  = { color = "f143ab", description = "Barrier affecting people with disabilities" }
    "chore"          = { color = "B1D51C", description = "" }
    "refactor"       = { color = "aaaaaa", description = "" }
    "idea"           = { color = "c5def5", description = "An idea from Discussions" }
    "infrastructure" = { color = "1d76db", description = "CI, workflows, branch protection, deployment" }
    "run-e2e"        = { color = "fbca04", description = "Run the full E2E suite on this PR (e2e-nightly.yml)" }
    "walk-finding"   = { color = "e99695", description = "Found while live-driving a partner journey" }

    # How the maintainer merges a pull request
    "merge: merge commit" = { color = "5319e7", description = "Merge with a merge commit" }
    "merge: squash"       = { color = "0E8A16", description = "Squash-merge this pull request" }

    # Dependabot
    "dependencies"   = { color = "0366d6", description = "Pull requests that update a dependency file" }
    "docker"         = { color = "21ceff", description = "Pull requests that update Docker code" }
    "github_actions" = { color = "000000", description = "Pull requests that update GitHub Actions code" }
    "go"             = { color = "16e2e2", description = "Pull requests that update Go code" }
    "javascript"     = { color = "168700", description = "Pull requests that update JavaScript code" }
    "terraform"      = { color = "5c4ee5", description = "Pull requests that update Terraform code" }
  }
}

resource "github_issue_labels" "collective" {
  repository = github_repository.collective.name

  dynamic "label" {
    for_each = local.labels
    content {
      name        = label.key
      color       = label.value.color
      description = label.value.description
    }
  }
}
