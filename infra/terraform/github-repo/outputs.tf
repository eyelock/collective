output "html_url" {
  description = "Repository URL."
  value       = github_repository.collective.html_url
}

output "rulesets" {
  description = "Ruleset IDs by branch."
  value       = { for branch, rs in github_repository_ruleset.this : branch => rs.ruleset_id }
}

output "docs_url" {
  description = "The public docs site (GitHub Pages)."
  value       = github_repository_pages.docs.html_url
}
