<!-- audience: operator -->
# Merging a security advisory fix

A security advisory's fix is merged with **Merge pull request(s)** on the advisory page. Status
checks don't run in the temporary private fork, so the branch rulesets block the button:
*"may only be merged by someone that can bypass branch protections"*. This runbook loosens the
rulesets for the length of one merge, then puts them back and checks them.

GitHub's page on
[temporary private forks](https://docs.github.com/en/code-security/security-advisories/working-with-repository-security-advisories/collaborating-in-a-temporary-private-fork-to-resolve-a-repository-security-vulnerability)
says protection rules are not enforced on this merge. With this repository's rulesets, they were.

> **Danger:** a human approves every loosening, each time. Nobody else, script or agent, changes
> a ruleset without that yes. While a ruleset is loosened, any repository admin can push to its
> branch with no checks, so keep the window short and do nothing else in it.

You need admin on the repository, plus `gh` and `jq`.

## Before you start

- **Run the tests yourself** on the fix. No check runs in the private fork, the DCO sign-off
  check included.
- Every open pull request in the private fork is ready (not a draft) and has no conflicts. The
  button merges **all of them at once**, and only one may target `main`.
- List every branch those pull requests target. All of them are loosened in the same run.

| Target branch | Ruleset to loosen | Normal admin bypass | Has a merge been made this way? |
|---|---|---|---|
| `develop` | [Develop Branch Protection](https://github.com/eyelock/collective/rules/30308534) (30308534) | pull requests only | Yes, 2026-12-28 |
| `main` | [Main Branch Protection](https://github.com/eyelock/collective/rules/30308535) (30308535) | pull requests only | No |
| `hotfix/*` | [Hotfix Branch Protection](https://github.com/eyelock/collective/rules/30731688) (30731688) | none | No |

For `hotfix/*`: the ruleset requires status checks and nobody can bypass it, so this merge will
**probably** need a temporary admin bypass. That has not been tried. Correct this page after the
first one.

Leave [Never Delete Main or Develop](https://github.com/eyelock/collective/rules/30308537)
(30308537) alone. See [If the button is still greyed out](#if-the-button-is-still-greyed-out).

## With the script

Run it from a terminal, naming every target branch. Look first:

```bash
tools/advisory-merge.sh --dry-run develop
tools/advisory-merge.sh develop
tools/advisory-merge.sh develop hotfix/<name>   # two targets, one button press
```

It shows each bypass list now and during the merge, and asks you to type `loosen`. Then:

1. **Reload** the advisory page, so the button reflects the change.
2. Press **Merge pull request(s)**.

The script restores the rulesets when it sees the merge on every branch, when you press Enter,
after 15 minutes (`--timeout`), or if it fails or is interrupted. It then compares each ruleset
with the copy it saved. **Read the last lines:** each ruleset must say `restored and checked`.

If the script was killed outright, or a line says `NOT RESTORED`, restore from the saved copy,
whose directory it printed:

```bash
tools/advisory-merge.sh --restore <state directory>
```

The script has been tested against a stand-in for `gh` (`tools/advisory-merge_test.sh`) and with
`--dry-run`. It has **not** yet loosened or restored a real ruleset.

It detects the merge by GitHub's `Merge commit from fork` message, seen on `develop` only. If the
advisory page shows the pull requests merged and the script is still waiting, press Enter.

It needs a terminal to ask its question, so an agent session can't run it. An agent asks the
human first, then follows the steps by hand.

## By hand

For each ruleset in the table. Keep the saved copies outside the repository.

```bash
id=30308534
dir=$(mktemp -d); echo "$dir"

# 1. Save the current state.
gh api "repos/eyelock/collective/rulesets/$id" > "$dir/$id.json"
jq -c .bypass_actors "$dir/$id.json"
```

**Stop here and compare** the printed list with [Normal state](#normal-state). If it differs, an
earlier loosening was not restored, and step 5 would call that loose state `restored`. Put the
ruleset back to its normal state first (in the web UI, below), then run step 1 again. Go on only
when they match, in the same shell:

```bash
# 2. Loosen, only after a human says yes: repository admins (role 5) bypass "always".
jq '{bypass_actors: ([.bypass_actors[] | select(.actor_type != "RepositoryRole" or .actor_id != 5)]
     + [{actor_id: 5, actor_type: "RepositoryRole", bypass_mode: "always"}])}' "$dir/$id.json" |
  gh api -X PUT "repos/eyelock/collective/rulesets/$id" --input -

# 3. Reload the advisory page and press "Merge pull request(s)".

# 4. Restore, whether or not the merge worked.
jq '{bypass_actors}' "$dir/$id.json" |
  gh api -X PUT "repos/eyelock/collective/rulesets/$id" --input -

# 5. Check: no output and "restored" means the ruleset is as step 1 saved it.
strip='del(.updated_at, .current_user_can_bypass, ._links)'
diff <(jq -S "$strip" "$dir/$id.json") \
     <(gh api "repos/eyelock/collective/rulesets/$id" | jq -S "$strip") && echo restored
```

The same can be done in the web UI: Settings → Rules → Rulesets → the ruleset → Bypass list.

## Normal state

If there is no saved copy, this is what to restore:

| Ruleset | `bypass_actors` |
|---|---|
| 30308534 (develop) | `[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"pull_request"}]` |
| 30308535 (main) | `[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"pull_request"}]` |
| 30308537 (never delete) | `[]` |
| 30731688 (hotfix) | `[]` |

The `develop`, `main` and never-delete rulesets are declared in
`infra/terraform/github-repo/branches.tf`. The hotfix ruleset is not, so no plan will show it
left loose.

## If the button is still greyed out

1. Reload the page again, and check that the loosening is in place for **every** target branch.
2. Only then, and with a second yes from a human, loosen 30308537 as well
   (`--also 30308537`, or the hand steps with that id). It applies to `main` and `develop` and
   is what stops them being deleted or force-pushed, so restore it at once.

## After the merge

- Check every ruleset is back to normal, as above.
- The rule log shows the merge as `bypass` and which rules it did not meet:

  ```bash
  gh api "repos/eyelock/collective/rulesets/rule-suites?ref=refs/heads/develop&time_period=day"
  gh api repos/eyelock/collective/rulesets/rule-suites/<id>
  ```

  For a merge into `main` or `hotfix/<name>`, change the `ref` to match.

- CI first sees the fix on the push to the target branch. Watch that run.

## What is known from the first merge

[GHSA-q4j3-7638-hr2v](https://github.com/eyelock/collective/security/advisories/GHSA-q4j3-7638-hr2v),
into `develop`, 2026-12-28. Times are UTC, from the rulesets' version history and the rule log.

| Time | What happened |
|---|---|
| 13:49:31 | 30308534 set to admin bypass `always`. The button was reported still greyed out |
| 14:17:12 | 30308537 given admin bypass `always`, and the page was reloaded |
| 14:18:19 | Merged. The rule log says `bypass` |
| 14:19:02 | Both rulesets restored |

The only rule the merge did not meet was the required status checks in 30308534. Both rules in
30308537 (deletion, force-push) **passed**, so the push did not need its bypass. That points to
the reload as what unblocked the button. It is **not proven**: the log records what the push
needed, not why the page greyed the button out, and settling that means changing a live ruleset.
