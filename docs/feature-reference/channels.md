# Notification delivery: routes & identities

Notifications live in the web UI bell, but Partners want to be reached where they already are — email, Slack, later Teams. Delivery is **one model** (ADR-0122): a **route** = `(adapter, carrier integration, address)` attached to a recipient. Email/Slack/Teams differences live only inside each adapter's `Deliver`, never in the model.

Notifications list with unseen entries and links to each item.

![Notifications list with unseen entries and links to each item](images/channels-notif-top.png)

Collective admin oversight of notification delivery routes.

![Collective admin oversight of notification delivery routes](images/channels-admin-channels.png)

## The shape

**The in-app bell is not a route.** The `notifications` table *is* the bell — the recipient's bucket, always written regardless of any route. Routes are opt-in external *mirrors* that drain that bucket outward.

Two split primitives (the old dual-job `channels` table is gone):

- **`delivery_routes`** (outbound — "reach me there"): `(collective_id, adapter, integration_id, address)` → recipient `(kind, id)`. The `integration_id` is the **carrier** — the credentialed instance that carries the message. `NULL` carrier = unsendable (disabled).
- **`external_identities`** (inbound — "recognise me as this"): a member's claim to an outside handle, `(collective_id, adapter, address, integration_id)`. It has no carrier, and it **counts only once proven**: a Slack or email handle by a one-time code sent to it, a GitHub or JIRA handle by a line posted from it. See [inbound-channels](./inbound-channels.md) and [ADR-0135](../architecture/adr/0135-external-identity-resolution.md).

Plus the delivery log:

- **`channel_deliveries`** — one row per (notification × route), with status (`pending` / `ok` / `retry` / `permanent_failure`) and attempt count. `route_id` references `delivery_routes`.

One adapter contract (in `adapters/channels`, shared so it runs behind the gateway):

```go
type ChannelAdapter interface {
    Type() string  // "email" | "slack" | …
    Deliver(ctx, DeliveryRequest) (status, error)
}
```

## Credentials never leave the gateway

Per-route delivery means *something* must decrypt an arbitrary integration's credentials per send. That stays in **one** place — the gateway:

1. The **notifier** owns the queue. Its projection tick writes `notifications` + fans out a `channel_deliveries` row per enabled, carrier-bound route of the recipient. Its delivery tick drains `pending`/`retry`.
2. To send one, the notifier POSTs the gateway's internal **`/v1/internal/deliver`** (call-token auth, audience `collective:internal/deliver`) with the route's `integration_id` + payload — **no credentials**.
3. The **gateway** decrypts that integration's creds (the same `resolveCredentials` path the forum fan-out uses), builds the adapter, sends, and returns the `StatusOK/Retry/PermanentFailure` verdict. The notifier records it.

The notifier never becomes a second service that can read every partner's secrets. There is no global `SLACK_BOT_TOKEN` — a Slack route names a Slack integration, resolved per-route.

## Carriers

When you add a route you pick a **carrier** by name from `{your own integrations} ∪ {integrations the collective offers}` for that adapter. A collective email sender is a valid carrier for anyone (broad reach); for Slack you generally route through **your own** Slack integration.

> **Reach is validated at send time, not selection** (ADR-0122). Every carrier of the adapter is offered; an unreachable one (e.g. a collective Slack carrier for your own-workspace address) **fails at send** — recorded as a failed delivery — rather than being hidden from the list.

## Using it

Workspace settings, Delivery tab.

![Workspace settings, Delivery tab](images/channels-settings-delivery.png)

**Web:** Workspace settings → **Delivery** tab → choose a carrier, enter the address, **Add route**. **Send test** confirms it end to end.

**CLI:**

```bash
collective channels carriers -adapter email          # your carrier choices (by name + id)
collective channels add -adapter email -carrier <id> -address you@example.com
collective channels list                             # your delivery routes
collective channels test <route_id>
collective channels enable|disable <route_id>
collective channels remove <route_id>
```

(Inbound identities use `collective channels link | prove | identities | unlink` — see [inbound-channels](./inbound-channels.md).)

## Failure modes

| Status | Meaning | What happens |
|---|---|---|
| `pending` | Just queued | Picked up on the next delivery tick |
| `retry` | Adapter returned a transient error (5xx/429/timeout) | Re-attempted; bumps `attempts` + `last_error` |
| `permanent_failure` | Unrecoverable (bad address, vanished carrier, app-level `ok:false`) OR `attempts >= 5` | No more attempts; recorded for partner visibility |
| `ok` | Delivered | `delivered_at` set |

The in-product notification (the bell) is ALWAYS written regardless of route state. Routes are an extra delivery layer, never the canonical surface.

## What's not here (deferred — ADR-0122 open questions)

- **Collective / `#ops` recipients.** The schema accepts a `collective` recipient kind, but nothing emits collective-scoped notifications and no collective routes are created yet — that's a future slice (with its own subscribe-ACL). Also deferred: `agent:` / `role:` recipients.
- **Create-time reach hint (`Probe()`).** Optional; not implemented — reach is send-time only.
- **Slack OAuth install UX, per-engagement-level routing, HTML email, bounce handling.**

## Under the hood

- **Schema:** `tools/migrate/migrations/20260621221122_notification_routing_one_model.sql` — `delivery_routes`, `channel_deliveries`, and the polymorphic `notifications.recipient_kind`/`recipient_id`. `tools/migrate/migrations/20261228201712_external_identities.sql` — `external_identities`, `external_identity_challenges`, `integration_moves`.
- **Adapters:** `adapters/channels/` (email, slack, the `Registry` of per-send credential-bound factories).
- **Gateway:** `services/gateway/internal_deliver.go` (`/v1/internal/deliver`); `services/gateway/internal/identityproof/` (proving a handle).
- **Notifier:** `services/notifier/channels_store.go` (`fanOutChannelDeliveries` + `drainDeliveries` → gateway dispatch).
- **Registry:** `services/registry/channels.go` — delivery-routes + identity-links + carriers CRUD; `held_handles.go`, the admin's release.
- **CLI:** `clients/cli/channels.go`. **Web:** the settings Delivery tab.
- **Dev infra:** GreenMail at `docker-compose.yml`, `:1025` (SMTP) + `:3143` (IMAP).
- **E2E:** `tests/e2e/18-channels.sh` (routes incl. a Slack-per-partner leg) + `20-inbound-channels.sh`.

## Where to go next

- [Inbound channels](./inbound-channels.md) — how inbound email is attributed to a proven address and reaches a thread
- [Notifications](./notifications.md) — the underlying notification projection
- [ADR-0122](../architecture/adr/0122-notification-routing-one-model.md) — the one-model decision
- [ADR-0022](../architecture/adr/0022-subject-id-replaces-question-id-on-notifications.md) — the `subject_id` cross-channel key
