# GitHub Pages for the user-facing docs: exactly what the in-app Help site (/help/) serves, built
# by tools/build-help-site.sh and deployed by .github/workflows/pages.yml. The site is public even
# while the repository is private (Pages on a private repository needs a paid plan; restricting a
# site's readers needs Enterprise Cloud). Its URL is https://<owner>.github.io/<repository>/.
resource "github_repository_pages" "docs" {
  repository = github_repository.collective.name
  build_type = "workflow"
}
