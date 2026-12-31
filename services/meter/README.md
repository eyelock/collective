# meter

Projects per-`(caller, agent, day, status)` usage counts from the `interactions` table.

The logger turns outbox events into immutable interaction history; the meter turns interaction history into rolled-up `usage_aggregates`. Other rollups (per-collective, per-engagement-level, per-skill) layer onto the same source later.

## Projection model

- Reads `interactions WHERE recorded_at > checkpoint` in batches of 500
- `INSERT … ON CONFLICT … DO UPDATE` into `usage_aggregates` (count++)
- Advances `meter_checkpoint.last_recorded_at`
- Idempotent on restart: checkpoint persists; re-running cannot double-count

## HTTP Surface

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/health` | Liveness + DB ping |
| `GET` | `/v1/usage[?partner=<uuid>][&agent=<uuid>][&since=YYYY-MM-DD][&to=YYYY-MM-DD][&status=<s>]` | Filtered usage rows joined with `partners.username` and `agents.name` |
| `GET` | `/v1/usage?group_by={agent\|caller\|day\|week\|month\|status\|collective}` | Rolled-up `SUM(interaction_count)` per dimension; `week`/`month` bucket `period_day` via `date_trunc`, `collective` totals the whole tenant (FR47) |
| `GET` | `/v1/usage?...&format=csv` | Same data as CSV; headers match the active `group_by` |
| `GET` | `/v1/usage/distribution[?since=]` | Per-Partner **true-cost** split — sums `computed_cost` from the `llm_usage` ledger under the collective's `cost_distribution_policy` (`even`/`usage_proportional`/`agent_owner`, per-key-source markups, `concierge_cost_allocation`), live (FR46, ADR-0118). Each Partner row carries interactions + billed `cost` + `true_cost`; interactions still come from `usage_aggregates` (the side-by-side). Cost from a ledger row that names no member stays in the totals: an even split shares it out, otherwise it is reported as `unattributed_cost` / `unattributed_true_cost`. Requires `billing:read`, checked via the registry (ADR-0037) |

| `GET` | `/v1/analytics/agents[?since=&to=]` | Per-agent volume, status and engagement mix, escalation rate (FR73) |

**Who sees what** (ADR-0040): in `/v1/usage`, every grouping and CSV, an admin (`collective:admin`) sees every agent in the collective. A member sees the agents they own, their own calls to other members' agents, and collective-owned agents. `/v1/analytics/agents` gives an admin every agent and a member the agents they own and collective-owned agents. The meter asks the registry for `collective:admin` and returns `502` if it cannot.

## PRD Mapping

- FR44 — Metering consumer reads from the event stream
- FR46 — Admin-configured cost distribution across Partners (`/v1/usage/distribution`)
- FR45 — Itemised usage reports
- FR47 — Roll-up reports per Partner, per Agent, per period

## Run

```bash
make dev
# or:
cd services/meter && go run .
```

Default port: `:7300` (override with `METER_PORT`).
