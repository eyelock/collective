# infra/terraform/github-repo — this repository's settings

OpenTofu for the `eyelock/collective` repository itself, so its settings can be checked for drift
and set up again from nothing. (The sibling [`../github`](../github/README.md) root manages
something else: the demo collective's integration repos.)

| File | What it manages |
|---|---|
| `repository.tf` | The repository: description, topics, visibility, features, merge options |
| `branches.tf` | Gitflow: `develop` as the default branch, and a repository ruleset on each of `develop` and `main`: a pull request with conversations resolved and "All Clear" green (plus "DCO sign-off" into `develop`, and "Verify PR source branch" into `main`, so it takes only `develop`, `release/*` and `hotfix/*`), merge commits only into `main`, not required to be up to date, no force-push or delete, repository admins can bypass only through a pull request; "Never Delete Main or Develop", with no bypass at all; "Hotfix Branch Protection" on `hotfix/*` (checks green, no force-push or delete, no bypass); and "Protect version tags" (only repository admins create, move or delete a `v*` tag). Removes the classic branch protection the rulesets replace. See [`.github/BRANCH_PROTECTION.md`](../../../.github/BRANCH_PROTECTION.md) |
| `labels.tf` | Issue and PR labels, authoritatively: a label not listed is removed, so Dependabot's are listed too |
| `actions.tf` | Actions permissions, the read-only default `GITHUB_TOKEN`, the release announcement's secrets (by name) and repository variables (both optional), and the `production` environment with the refs that may deploy |
| `pages.tf` | GitHub Pages for the user-facing docs (what the in-app Help serves), deployed by `.github/workflows/pages.yml`. The site is public |
| `security.tf` | Dependabot alerts and security updates, and private vulnerability reporting (public repositories only). Secret scanning and push protection are in `repository.tf`, on when `visibility` is `public` |
| `imports.tf` | Import blocks that adopt the live repository into a fresh state |

Not managed here: anything committed to the repository (`.github/`).

Set in the GitHub UI only, because the provider (`~> 6.13`) has no argument for them, so `plan`
cannot see them drift: the rulesets' "require extra approval for unattributed changes" (expected:
on), and "approval for fork pull requests" (public repositories only; set it in Settings, Actions,
General).

## Secrets

The `ANNOUNCE_*` secrets and variables are optional: `release.yml` posts its announcement only when
they are set. Terraform skips each one, and its import, until it exists on GitHub, and never
creates one. GitHub never returns a secret's value, so Terraform only tracks that a secret exists.
Set or rotate one with gh, so the value never passes through Terraform:

```bash
gh secret set ANNOUNCE_TOKEN -R eyelock/collective
```

A variable is set the same way, with `gh variable set`. The import blocks in `actions.tf` adopt
what exists into state on the next apply.

## Use

Needs OpenTofu 1.10 or later, a GitHub token with the `repo` and `workflow` scopes and admin on
the repository (rulesets and security settings), the `gh` CLI on `PATH` (the API-only steps), and
AWS credentials that can use the tfstate bucket. State is in
`s3://collective-tfstate-<ACCOUNT_ID>/github/collective/repo.tfstate` (ADR-0111), locked with a
`.tflock` object beside it. It holds no secrets, and if it is ever lost the import blocks rebuild
it from the live repository.

```bash
cd infra/terraform/github-repo
export GITHUB_TOKEN="$(gh auth token)"
cp github.backend.hcl.example github.backend.hcl   # git-ignored; set the tfstate bucket name
tofu init -backend-config=github.backend.hcl
tofu plan     # no changes means the repository matches this configuration
tofu apply
```

To change a setting, edit the `.tf` file, `plan`, then `apply`. A change made in the GitHub UI
shows as drift in the next `plan`; either copy it into the configuration or `apply` to undo it.

Apply only after the change that introduced a required check has merged, so the check already
reports before a ruleset requires it.

The repository has `prevent_destroy` and `archive_on_destroy`, so `tofu destroy` stops, and
removing that guard archives the repository rather than deleting it.

## Changing visibility

Read the plan before applying. GitHub refuses to change visibility and enable secret scanning in
one request, so switch visibility first
(`gh repo edit <owner>/<repository> --visibility <visibility> --accept-visibility-change-consequences`),
then set `visibility` in `variables.tf` or `terraform.tfvars`, `plan` and `apply`.

## Set up from nothing

For a new owner or name, set `owner` and `repository`, then:

1. Delete `imports.tf`: there is nothing to import.
2. Create only the repository: `tofu apply -target=github_repository.collective`.
3. Push `main` and `develop` from a clone. The protection and the default branch need them to exist.
4. Apply the rest: `tofu apply`. To have the release announcement, first set its secrets and
   variables (above).
