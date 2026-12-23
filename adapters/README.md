# Adapters

This directory is the home of integration adapters and their shared contracts
(ADR-0066). It parallels `services/` in the monorepo structure.

## Two kinds of adapter

| Kind | What it does | Contract | Lives in |
|---|---|---|---|
| **Domain adapter** | Bidirectional integration with a Discussion or Track system (Slack, GitHub Issues, email) | `DiscussionAdapter` / `TaskAdapter` (this dir) | `adapters/<name>/` |
| **Channel adapter** | Outbound notification delivery (one transport, one message) | `ChannelAdapter` (C7) | `services/notifier/channels/` |

Slack satisfies both — the domain adapter (bidirectional discussion sync) and
the channel adapter (notification delivery) share one HTTP client via the
unified `adapters/slack/` package (ADR-0066 slice 1).

## Spine-and-adapter pattern (ADR-0066)

Every Discussion and Task has exactly one **spine** — a Collective-owned local
record capturing identity, RBAC, members, and per-message stubs. Zero or more
external adapters bind on top, syncing bidirectionally. The spine is always
written; audit, metering, and search always have something to read.

```
user posts via Collective
  → gateway writes spine row
  → enqueues outbound mirror(s) to bound adapters

user types in Slack / opens GitHub issue
  → external event hits our ingress
  → adapter writes the spine stub as a trace
  → notifier fan-out to other bound adapters
```

## Contract packages (Go module: `github.com/eyelock/collective/adapters`)

| Package | Contents |
|---|---|
| `adapters/contract` | Shared types: `Metadata`, `ExternalRef`, `PartnerRef`, `Container`, `ListContainers*` |
| `adapters/discussion` | `DiscussionAdapter` interface + `SpineWriter` + all Drive/Observe request types |
| `adapters/task` | `TaskAdapter` interface + `SpineWriter` + all Drive/Observe request types |

## Implemented adapters

| Adapter | Package | Domain | ADR | Status |
|---|---|---|---|---|
| Slack | *(slice 1)* | Discussion | ADR-0066 slice 1 | Planned |
| Email | *(slice 3)* | Discussion | ADR-0066 slice 3 | Planned |
| GitHub Issues | *(slice 5)* | Task | ADR-0066 slice 5 | Planned |

## Slicing plan (ADR-0066 §2.10)

Each slice is its own branch + PR + ADR:

1. **Slack package** — unify `services/notifier/channels/slack.go` + `services/gateway/slack_mirror.go` into `adapters/slack/`
2. **Discussion contract** — wrap Forum as the basic `DiscussionAdapter`; gateway routes through the contract
3. **Email adapter** — wraps existing inbound/outbound under the Discussion contract
4. **Task contract + Tickets** — greenfield Track domain with `TaskAdapter` + basic Tickets implementation
5. **GitHub Issues** — `TaskAdapter` with REST + webhooks, bidi sync

## Adding a new adapter

Implement the `DiscussionAdapter` or `TaskAdapter` interface in a new
`adapters/<name>/` directory, register it at startup. Never add a switch arm.
