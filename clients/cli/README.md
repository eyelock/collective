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

Flags may come before or after the other arguments of a command; after `--`
nothing is read as a flag. The CLI refuses an argument it cannot use: an extra
word, a flag the command does not have, or a flag given twice.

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
