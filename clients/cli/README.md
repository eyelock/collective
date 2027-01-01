# collective CLI

Partner-facing CLI for the Phase 1 walking-skeleton platform. Stdlib-only Go binary.

## Build + install

```bash
cd clients/cli
go install .
# binary lands at $GOBIN/cli or $GOPATH/bin/cli — rename to `collective` for ergonomics:
ln -sf $(go env GOBIN)/cli ~/.local/bin/collective 2>/dev/null \
  || ln -sf $GOPATH/bin/cli ~/.local/bin/collective
```

For a quick test run without installing:
```bash
go run . login -user kai
go run . discover -q joke
```

## Commands

| Command | Description |
|---|---|
| `collective login [-user <name>] [-password <pw>]` | Acquire a JWT via Keycloak password grant, cache it at `~/.collective/token` |
| `collective whoami` | Decode the cached token and show selected claims |
| `collective discover [-q <term>]` | Search the registry through the concierge |
| `collective interact <agent_id> [-payload '{…}'] [-engagement <level>]` | Broker a call to the gateway via the concierge |
| `collective usage [-partner <uuid>] [-agent <uuid>] [-since YYYY-MM-DD] [-status <s>]` | Query the meter's usage aggregates: your agents, your own calls and collective-owned agents; admins see every agent |
| `collective ask <agent_id> -text "..."` | Submit a question to a Partner via their agent (FR27) |
| `collective inbox` | List open questions targeting the authenticated Partner |
| `collective question <question_id>` | Fetch one question (with its answer if answered) |
| `collective answer <question_id> -text "..."` | Reply to a question — only the target Partner is permitted |
| `collective notifications [-include-seen]` | List the caller's notifications (unseen by default) |
| `collective mark-seen <notification_id>` (or `-all`) | Mark one notification seen, or all unseen at once |
| `collective eval run -skill <id> \| -agent <id> [-tier silver\|bronze] [-max-cost <dollars>] [-timeout <duration>] [-ignore-hints] [-json]` | Estimate, start and wait for an eval run ([Eval runs](#eval-runs)) |
| `collective eval list -skill <id> \| -agent <id> [-json]` | The runs of a skill or agent |
| `collective eval show -skill <id> \| -agent <id> <run id> [-json]` | One run, with each failed case and its reason |

Flags may come before or after the other arguments of a command; after `--`
nothing is read as a flag. The CLI refuses an argument it cannot use: an extra
word, a flag the command does not have, or a flag given twice.

## Eval runs

`eval run` prints the estimate, the models and who pays, starts the run, waits
for it, and prints each failed case with its reason and the actual cost. The
default tier of a skill is silver; `-tier` is for a skill only. These three
commands call the gateway only (`GATEWAY_URL`).

- With `-max-cost` it does not ask. Without it, it asks at a terminal; with no
  terminal, or with an access token, `-max-cost` is required.
- The maximum is compared with the estimate only. It is not a spending limit: a
  run that costs more than its estimate is not stopped.
- The start request is sent once. When the wait ends early (`-timeout`, 30m by
  default), a silver or agent run continues: read it with `eval show`. A bronze
  run lives only as long as its start request, so a `-timeout` that ends before
  the answer cancels it.

| Exit code | Meaning |
|---|---|
| 0 | The run passed |
| 1 | It could not run or finish: refused, ended in error, no connection, or the wait ended |
| 2 | Wrong usage; nothing was started |
| 3 | It ran and failed |

## Sign-in from the environment

`COLLECTIVE_TOKEN` is used before the saved sign-in, by every command. With an
evals token (`cpt_…`, scope `evals:run`) only the `eval` commands run:

```bash
COLLECTIVE_TOKEN="$EVALS_TOKEN" collective eval run -skill "$SKILL_ID" -max-cost 0.50
```

## Examples

```bash
collective login -user kai
collective whoami
collective discover                              # all agents
collective discover -q joke                      # filtered
collective interact 10000000-0000-0000-0000-000000000001
collective interact 10000000-0000-0000-0000-000000000002 -engagement probe
collective usage -partner 00000000-0000-0000-0000-000000000001
```

## Environment overrides

```
KEYCLOAK_URL           default http://localhost:8080
REALM                  default c0
CLIENT_ID              default collective-platform
CONCIERGE_URL          default http://localhost:7200
METER_URL              default http://localhost:7300
COLLECTIVE_CONFIG_DIR  default ~/.collective
```

Token file is `mode 0600` and contains the raw access token (no refresh-token handling yet).
