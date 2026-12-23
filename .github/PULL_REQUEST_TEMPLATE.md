## What

One paragraph: the change and why now. Link the issue/walk-finding if one exists.

## Type

- [ ] Feature (new capability or model deepening)
- [ ] Fix
- [ ] Chore / docs
- [ ] Infrastructure / CI (workflows, Makefile, Terraform, repository settings)
- [ ] Release (`release/vX.Y.Z → main` only — see CONTRIBUTING.md)

## Infrastructure / CI changes only

- [ ] **Assumption tested**: I verified the core assumption works (not just "should work") — how:
- [ ] **Terraform**: `tofu plan` summary (add/change/destroy) in the description, and no unintended destroy
- [ ] **Blast radius** if this breaks:
- [ ] **Rollback**: to revert this:

## First-class deliverables (features are incomplete without these)

- [ ] **Tutorial chapter + e2e twin** in this PR (`docs/tutorial/` + `tests/e2e/NN-*.sh`) — or N/A because no capability changed
- [ ] **ADR** for any non-trivial architectural decision — or N/A
- [ ] **Tutorial README index row** updated if a chapter changed (it lags otherwise)
- [ ] **Migrations** via `make migrate-create` — baseline never edited

## Standing rules

- [ ] No raw UUID rendered to or requested from a user — names + pickers everywhere
- [ ] Description/body/content fields are rich-text multiline
- [ ] Removed, not retired — no dual code paths left behind (but CRUD ported before any page is deleted)
- [ ] E2E chapters added/changed clean up after themselves (pre + post teardown, scoped to their own data)

## Verification

- [ ] Every commit is signed off (`git commit -s`), as the [DCO section of CONTRIBUTING.md](https://github.com/eyelock/collective/blob/develop/CONTRIBUTING.md#sign-off-dco) asks; the DCO check fails the pull request otherwise
- [ ] `make check` green locally
- [ ] Relevant e2e chapters run against the live stack (list them: )
- [ ] Verified live in the browser where UI changed (what did you click?)

## Merge

- [ ] Squash-merge to `develop` (true merge only for `release/* → main`)
