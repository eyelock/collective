# Outputs for the GitHub integration repos module.

output "repo_clone_urls" {
  description = "HTTPS clone URLs for all created repos, keyed by repo name. Useful for wiring the platform's integration config."
  value = {
    for name, repo in github_repository.collective_repos :
    name => repo.html_url
  }
}

output "repo_names" {
  description = "All repo names created (or managed) by this module."
  value       = keys(github_repository.collective_repos)
}
