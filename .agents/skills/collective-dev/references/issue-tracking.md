# Issue tracking & roadmap — full procedure

Collective tracks all work in **GitHub Issues + Milestones + the "Collective Roadmap"
Project board** (`eyelock` project #2, repo-linked). Issues are the single source of
truth — there is **no bespoke tracker doc**. A hand-maintained markdown
tracker was retired precisely because a hand-maintained doc drifts out of
sync with reality. Do not recreate a punch-list / status doc; file issues instead.

Use the `gh` CLI for every operation here, **never the GitHub MCP tools** (see the
`gh-cli` skill).

## When to file

File an issue the moment you find a bug or gap that you are **not** fixing in the
current change. Don't bury it in a code `// TODO` or only in a commit message — it gets
lost. (If you *are* fixing it now, you don't need an issue; reference the fix in your PR.)

Before filing, rule out duplicates and already-done work:

```bash
gh issue list --search "<keywords>" --state all          # already filed?
git log --oneline -30 origin/develop | grep -i <keyword>  # already fixed by a merged PR?
```

The second check matters — "open" issues are sometimes already satisfied by a merged PR
and just need closing (see *Closing*).

## Labels

One primary label per issue — almost always `bug` or `enhancement`:

| Label | Use for |
|---|---|
| `bug` | Something is broken or behaves wrong |
| `enhancement` | A new capability, feature, or request |
| `documentation` | Docs-only work |
| `question` | Needs info before it's actionable |
| `good first issue`, `help wanted` | Triage hints |
| `duplicate`, `invalid`, `wontfix` | Close reasons |

## Milestones — a release commitment, not a title prefix

**Never put `[vX.Y]` in the issue title.** Assign a milestone; the board groups by it.

| Milestone | Meaning |
|---|---|
| `v0.5` | Gates general use — must be done before general use |
| `v0.6` | Committed next; does not block `v0.5` |
| _(none)_ | Real but uncommitted or conditional (e.g. depends on multi-box, ADR-0111). Still shows as a Todo on the board. |

When you are unsure which release something belongs to, **leave it unmilestoned and
flag it for the maintainer** — do not guess a release.

A GitHub PR carries its own `milestone` field, separate from any issue it closes — a PR
whose linked issue is milestoned can still show up unmilestoned on the Pulls page. A PR's
milestone should mirror its linked issue's (`Closes #N` / `Fixes #N` / `Resolves #N` /
`Refs #N` in the body); if no issue is linked, or the linked issue is also unmilestoned,
fall back to this same table. Never guess when linked issues disagree, or when a PR's own
milestone conflicts with its linked issue's — flag it for a human call.

## Recipes

File a new issue:

```bash
gh issue create \
  --title "<imperative summary — no [vX.Y] prefix>" \
  --label bug \
  --milestone "v0.5" \
  --body "<problem · why it matters · what to do>"
```

Add it to the roadmap board so it's visible:

```bash
gh project item-add 2 --owner eyelock --url <issue-url>
```

Set or change a milestone later:

```bash
gh issue edit <N> --milestone "v0.6"
```

## Closing

Close the loop in the PR that fixes an issue — put `Closes #<N>` in the **PR body** so
the merge auto-closes the issue and links the fixing PR. One issue ↔ one fixing PR is
the audit trail.

When a *merged* PR already satisfied an open issue, close it **with a comment citing the
PR — never silently**:

```bash
gh issue comment <N> --body "Resolved by #<PR> (<commit>) — <one line>."
gh issue close <N>
```

## Milestones at release time

A release closes its milestone. When cutting `vX.Y` (see the `collective-release`
skill), confirm every issue in the `vX.Y` milestone is resolved or moved to the next
milestone, then close the milestone.
