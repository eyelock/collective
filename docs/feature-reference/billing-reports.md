# Tutorial 17: Billing reports

A read-only view of your collective's interaction usage — filter, group, export to CSV. No new schema; this is a UI + a couple of meter endpoint extensions on top of the existing `usage_aggregates` table that the meter has been projecting since Tutorial 3.

Costs page, Your costs tab.

![Costs page, Your costs tab](images/billing-reports-costs-yours.png)

Costs page, Collective tab with billed and true cost totals.

![Costs page, Collective tab with billed and true cost totals](images/billing-reports-costs-collective.png)

## The shape

- **Web page** at `/billing` — filter form + totals strip + breakdown table + CSV download.
- **Meter endpoint extensions:**
  - `GET /v1/usage?group_by={agent|caller|day|week|month|status|collective}` — aggregated rows
  - `GET /v1/usage?to=<YYYY-MM-DD>` — upper-bound date filter (matches the existing `since` lower-bound)
  - `GET /v1/usage?format=csv` — same data, returned as CSV with appropriate headers

The `day`/`week`/`month` modes roll the same `period_day` up to coarser
buckets (week/month via `date_trunc`, so each row's key is the bucket's start
date); `collective` totals the whole tenant into a single row. These period
roll-ups are FR47.

When `group_by` is unset, the response stays granular per-(caller, agent, day, status), unchanged from Tutorial 3.

## Walkthrough

Costs page, Usage tab with filters, group-by and Download CSV.

![Costs page, Usage tab with filters, group-by and Download CSV](images/billing-reports-costs-usage.png)

Boot the stack (`make dev`) and drive a few interactions so there's data to look at:

```bash
source tests/e2e/lib.sh   # from the repository root; defines acquire_token
KAI_TOKEN=$(acquire_token kai dev)
for i in 1 2 3; do
  curl -s -o /dev/null -X POST http://localhost:7200/v1/concierge/broker \
    -H "Authorization: Bearer $KAI_TOKEN" \
    -H "Content-Type: application/json" \
    -d '{"agent_id":"10000000-0000-0000-0000-000000000001"}'
done
sleep 2   # give the logger + meter their 500ms ticks
```

### 1. Open the page

Log in at `http://localhost:7500` and click **Billing** in the sidebar (under Insights, between Activity and Settings).

You'll see:

- Filter form: date range, optional caller / agent UUIDs, group-by radio buttons
- Totals strip: total interactions, OK count, denied count, row count
- Breakdown table per the active group-by

These `curl` reads need a bearer token, and return what that member may see: an admin (`collective:admin`) gets every agent, and a member gets the agents they own, their own calls to other members' agents, and collective-owned agents. The totals and CSV follow the same rule.

### 2. Group by agent

Pick **agent** under Group by, hit **Apply**. The table now shows one row per agent with the summed interaction count, ordered by activity.

URL underneath (try it directly):
```bash
curl -s "http://localhost:7300/v1/usage?collective_id=c0&group_by=agent" | jq
```

Response shape:
```json
{
  "group_by": "agent",
  "results": [
    {"agent_id": "10000000-...", "agent_name": "tell-me-a-joke", "interaction_count": 3}
  ]
}
```

### 3. Group by status — see the OK / denied split

```bash
curl -s "http://localhost:7300/v1/usage?collective_id=c0&group_by=status" | jq
```

Useful for spot-checking whether ACL denials are spiking.

### 4. Date range filtering

```bash
curl -s "http://localhost:7300/v1/usage?collective_id=c0&since=2026-05-01&to=2026-05-31&group_by=day" | jq
```

`since` and `to` are inclusive on `period_day`.

### 5. CSV download

Click **Download CSV** on the billing page. You'll get `usage.csv` with headers matching the active group-by:

- `group_by=agent` → `agent_id,agent_name,interaction_count`
- `group_by=caller` → `caller_partner,caller_username,interaction_count`
- `group_by=day` → `period_day,interaction_count`
- `group_by=week` → `week_start,interaction_count`
- `group_by=month` → `month_start,interaction_count`
- `group_by=status` → `status,interaction_count`
- `group_by=collective` → `collective_id,interaction_count`
- no group_by → granular: `caller_partner,caller_username,agent_id,agent_name,period_day,status,interaction_count`

Or hit the meter directly:
```bash
curl -s "http://localhost:7300/v1/usage?collective_id=c0&group_by=agent&format=csv" > usage.csv
```

## Configuring cost distribution (Admin) — true cost (FR46, ADR-0118)

Collective admin cost policy form and skill runtime mode.

![Collective admin cost policy form and skill runtime mode](images/billing-reports-admin-cost-policy.png)

The Admin configures a **cost-distribution policy** on top of the read-only reports above. Distribution sums **real money** — `Σ computed_cost` over the `llm_usage` ledger (ADR-0117) — superseding the old `interaction_count × unit_cost` proxy ([ADR-0118](../architecture/adr/0118-true-cost-distribution-supersedes-interaction-proxy.md) retires `unit_cost`; ADR-0033 §2 RBAC stands). The Admin picks *how* the collective's true cost is split, not per-Partner numbers.

Every `key_source` (which key paid the vendor, ADR-0119) is a **billable bucket with its own markup**:

- `markup_multiplier` (platform key, default **1.0**) — the cost the platform fronted; `1.0` = pass-through cost-sharing, `>1.0` recovers ops overhead.
- `collective_key_markup` (default **0.0**) — the collective's own shared key paid the vendor out of band; not re-billed by default.
- `partner_key_markup` (default **0.0**) — a Partner's own (BYOK) key paid out of band; not re-billed by default (no double-charge).

A row's bill = `computed_cost ×` its bucket's markup. Recovering or taxing collective-/own-key usage later is just raising a value — no model change. The raw `computed_cost` always surfaces as **true cost** beside the billed figure, so BYOK/collective usage is visible even when it bills 0.

Authorization is by permission slug (ADR-0015): `billing:read` to view, `billing:configure` to change. Both are carried by the **`collective.admin`** role; on a fresh stack **kai** is the seeded founding admin. The policy lives at the registry — `collective_id` comes from your token, never the URL (ADR-0021):

```bash
KAI_TOKEN=$(acquire_token kai dev)

# Read it — an unconfigured collective reports the cost-sharing defaults
# (markup 1.0, key markups 0, concierge even)
curl -s -H "Authorization: Bearer $KAI_TOKEN" http://localhost:7101/v1/billing/policy | jq

# Configure it — pro-rata by each Partner's spend, pass-through (no markup)
curl -s -X PUT -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"method":"usage_proportional","markup_multiplier":1.0,"concierge_cost_allocation":"even","currency":"USD"}' \
  http://localhost:7101/v1/billing/policy | jq
```

`method` splits the **agent-attributable** cost:

- `even` — collective total split evenly across participating Partners
- `usage_proportional` — pro-rata by each Partner's own spend (default)
- `agent_owner` — attribute each call's cost to the agent's owner

`concierge_cost_allocation` is a **separate dial** for the collective-borne **concierge-discovery** cost (rows with no agent owner, ADR-0117 §5):

- `even` (default) — the discovery pool splits evenly across Partners (a heavy browser isn't penalised)
- `per_caller` — attribute each discovery row to the Partner who triggered it

A non-admin (e.g. sam) gets `403` on both verbs; an unknown `method`, a negative markup, or an unknown `concierge_cost_allocation` is a `400`. An omitted `markup_multiplier` defaults to `1.0` (pass-through).

### Viewing the distribution

Once usage exists, the **meter** computes the per-Partner split live from the `llm_usage` ledger — `GET /v1/usage/distribution[?since=YYYY-MM-DD]`:

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" http://localhost:7300/v1/usage/distribution | jq
```

```json
{
  "method": "usage_proportional",
  "markup_multiplier": 1.0,
  "collective_key_markup": 0.0,
  "partner_key_markup": 0.0,
  "concierge_cost_allocation": "even",
  "currency": "USD",
  "total_interactions": 5,
  "total_cost": 0.0111,
  "total_true_cost": 0.0148,
  "unpriced_calls": 0,
  "partners": [
    {"partner_id": "…0001", "username": "kai", "interactions": 3, "cost": 0.0111, "true_cost": 0.0111, "unpriced_calls": 0},
    {"partner_id": "…0003", "username": "sam", "interactions": 2, "cost": 0.0,    "true_cost": 0.0037, "unpriced_calls": 0}
  ]
}
```

Each Partner row carries their `interactions` (still from `usage_aggregates`, the volume signal for a side-by-side sanity check), their billed `cost` (after markups), and their `true_cost` (raw vendor spend). Here sam's calls ran on her own BYOK key, so they bill `0` but her `true_cost` shows what they really cost. `total_cost` is the billed total; `total_true_cost` is the raw spend. Usage that names no member is never dropped: an even split shares it between the Partners, and otherwise it is reported as `unattributed_cost` and `unattributed_true_cost`, which are included in the totals. A call on a model with no price is never given a made-up cost (ADR-0117): it adds 0 to the JSON costs and is counted in `unpriced_calls`, on each Partner row and on the response. Where that leaves a figure at zero, the Costs page reads **no price set** instead of 0.

Like the policy itself, this needs **`billing:read`** — the meter enforces it by asking the registry (ADR-0037), so a non-admin gets `403`. The figures are true cost; settlement still happens out of band (no invoicing).

### From the web

Non-technical Admins don't need curl. The role-aware **Costs** page (`/costs`) shows everyone the collective total, true cost, and their own billed + true cost; Collective Admins additionally see the per-Partner breakdown (billed + true cost columns). The **policy editor** lives in **Collective admin → Cost policy** (`/admin#cost-policy`) — editing how cost is shared is a governance action (ADR-0073):

- a **policy form** — method + the three key-source markups + concierge allocation + currency, saved via the registry (`billing:configure`);
- `/costs` renders the resulting values **read-only** for everyone with cost visibility.

A Partner without the Collective Admin role sees the read-only view; the page reflects the registry/meter authorization, it doesn't reimplement it (`services/web/handlers_costs.go` + `handlers_admin.go`, `templates/costs.html` + `admin.html`).

### From the CLI

The same operations are available as `collective billing` verbs — useful in scripts and over SSH. They forward your cached JWT, so log in first (`collective login`); the services enforce the same `billing:read` / `billing:configure` slugs.

```bash
# Read the policy (billing:read) — cost-sharing defaults on a fresh collective
collective billing policy

# Configure it (billing:configure) — pro-rata by spend, 20% ops markup, BYOK untouched
collective billing policy set -method usage_proportional -markup 1.2 \
  -collective-key-markup 0 -partner-key-markup 0 -concierge-allocation even -currency USD

# Read the live per-Partner split from the meter (billing:read)
collective billing distribution [-since 2026-05-01]
```

`-method` is one of `even | usage_proportional | agent_owner`; `-markup` defaults to `1.0`, the key markups to `0`, `-concierge-allocation` to `even`, `-currency` to `USD`. A non-admin gets `HTTP 403` surfaced as a non-zero exit — the CLI relays authorization, it doesn't reimplement it (`clients/cli/billing.go`).

> E2E coverage: `tests/e2e/22-billing-admin-rbac.sh` (policy API) + `tests/e2e/17-billing-reports.sh` (distribution) + `tests/e2e/35-billing-cli.sh` (CLI parity) + `tests/e2e/58-true-cost-distribution.sh` (the true-cost split, markup, BYOK zero-charge, concierge dial).

## Manual test plan

1. **Group switch.** Switch between agent / caller / day / status. Confirm the table reshapes correctly each time.
2. **Filter narrows totals.** Set `since` to a date in the future. Confirm totals drop to 0.
3. **CSV matches table.** Group by agent. Download CSV. Confirm the rows match what's on screen.
4. **Granular CSV.** Switch group-by to "no grouping". Download CSV. Confirm 7-column granular shape.
5. **Unknown group_by 400s.** Try `?group_by=banana` directly — confirm 400.

E2E (`tests/e2e/17-billing-reports.sh`) covers the meter endpoint shape across all seven group-by modes + CSV headers + date filtering.

## What's NOT here

- **Charts.** Table only. The htmx + Pico stack doesn't include a chart lib by default; deferred.
- **Invoicing / payment rails.** Distribution figures are now true cost (`Σ computed_cost`, ADR-0118), but who-pays-whom is still settled out of band — no invoicing or payment rails. See the cost-distribution section above + ADR-0118 §5.
- **Real-time updates.** The page is request/response. Refresh to see new data.
- **Cross-collective views.** A Partner sees only the collective they're logged into.

## Under the hood

- **Reports:** `usage_aggregates` is the existing data source (Tutorial 3 covers its projection) — no new table for the read-only views.
- **Meter:** `services/meter/usage_grouped.go` adds the grouped query + CSV writer; `main.go` dispatches on `group_by` and `format`.
- **Cost policy:** one `cost_distribution_policy` row per collective (`method`, `markup_multiplier`, `collective_key_markup`, `partner_key_markup`, `concierge_cost_allocation`, `currency`); registry `services/registry/billing_http.go` (+ the `billingStore` seam) serves `GET`/`PUT /v1/billing/policy`.
- **Distribution (true cost):** `services/meter/distribution.go` sums `computed_cost` from `llm_usage` (`partnerCostSQL`), merges per-Partner with the interaction counts, and applies the policy in the pure `computeDistribution` (ADR-0118).
- **Web:** `services/web/handlers_costs.go` (the `/costs` page) + `handlers_admin.go` (the Cost-policy editor); `templates/costs.html` + `admin.html`.

## Where to go next

- [Tutorial 3](./observability.md) — the outbox → logger → meter pipeline that feeds usage_aggregates in the first place.
- [Tutorial 14](./web-ui.md) — the broader web walkthrough; billing is the latest sidebar entry.
