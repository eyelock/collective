# Dependabot alerts and security updates, on. Secret scanning and push protection are set on the
# repository itself (repository.tf) and follow its visibility.
resource "github_repository_vulnerability_alerts" "collective" {
  repository = github_repository.collective.name
  enabled    = true
}

resource "github_repository_dependabot_security_updates" "collective" {
  repository = github_repository.collective.name
  enabled    = true

  depends_on = [github_repository_vulnerability_alerts.collective]
}

# Private vulnerability reporting (SECURITY.md points reporters at it). The GitHub provider has no
# resource for it, so it is switched on through the API, once, when the repository is public:
# GitHub returns 404 for it while the repository is private. Needs gh on PATH and GITHUB_TOKEN,
# as the provider does.
resource "terraform_data" "private_vulnerability_reporting" {
  count = local.public ? 1 : 0

  triggers_replace = [github_repository.collective.name]

  provisioner "local-exec" {
    command = "gh api -X PUT repos/${var.owner}/${github_repository.collective.name}/private-vulnerability-reporting"
  }
}
