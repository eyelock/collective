# Tutorial 30: Consultancy Engagement Level

`engagement_level=consultancy` is the fourth and heaviest level of the engagement spectrum (probe → assistant → question → **consultancy**) — the formal, *compensated* counterpart to [review](./review-level.md). Where a review is goodwill multi-turn, a consultancy is a deliberate professional engagement: the agent **owner proposes terms**, the **client accepts or declines**, and only then do the two exchange turns until either resolves it.

Until now consultancy was *intent capture* only ("coming soon"). This tutorial shows the real engagement level (ADR-0044, FR26 + FR28).

The automated twin is [`tests/e2e/30-consultancy-level.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/30-consultancy-level.sh).

> **Compensation is advisory.** The amount you propose is a *recorded agreed figure*, not money — there is no payment rail, invoice, or escrow (ADR-0033/ADR-0044). When real billing lands it supersedes this.

## Roles

| Role | Who | Can |
|---|---|---|
| **provider** | the agent owner | propose terms, post turns, resolve |
| **client** | the Partner the proposal is for | accept / decline, post turns, resolve |

## Setup

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")

KAI_ID="00000000-0000-0000-0000-000000000001"   # provider (owns the joke agent)
SAM_ID="00000000-0000-0000-0000-000000000003"   # client
# Kai's own copy of tell-me-a-joke (the collective owns the seeded template)
JOKE_ID=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0" \
  | python3 -c "import json,sys; print(next(a['agent_id'] for a in json.load(sys.stdin)['agents'] if a['name']=='tell-me-a-joke'))")
```

The collective owns the two seeded agents, `tell-me-a-joke` and `tell-me-a-secret`, as [templates](./template-agents.md). Each Partner has their own copy with a new ID. Only the owner of an agent can propose a consultancy on it, so this chapter uses Kai's copy, which the Setup block finds by name.

## T30.1–T30.3: The provider proposes terms

Kai owns the agent and proposes a formal engagement to Sam. `propose` flows through `/v1/interactions` with `engagement_level=consultancy` and **no** `engagement_id` in the payload.

```bash
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{
        \"client_partner\":\"$SAM_ID\",
        \"topic\":\"Quarterly advisory\",
        \"scope\":\"two 90-minute advisory sessions + written follow-up\",
        \"compensation_amount\":\"500.00\",
        \"compensation_currency\":\"USD\",
        \"compensation_note\":\"fixed\",
        \"sla_note\":\"first response within 2 business days\"}}" \
  http://localhost:7100/v1/interactions)
echo "$RESP" | python3 -m json.tool
EID=$(echo "$RESP" | python3 -c "import json,sys; print(json.load(sys.stdin)['engagement_id'])")
```

Expected: `status: "ok"` and an `engagement_id` UUID. A row lands in `consultancy_engagements` (status `proposed`) plus an `interaction.executed` event (`engagement_level=consultancy`, `status=proposed`). Only the **agent owner** may propose — anyone else gets `403`.

## T30.4: The client is notified

```bash
sleep 2
curl -s -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7100/v1/notifications | python3 -m json.tool
```

Expected — a `consultancy_proposed` notification to Sam, `subject_id == $EID`, preview = the topic. (The notifier routes `proposed → client`, `accepted/declined → provider`, `turn/resolved → other party`.)

## T30.5–T30.8: The guards before acceptance

```bash
# Sam (not the owner) cannot propose on Kai's agent → 403
curl -s -o /dev/null -w "%{http_code}\n" -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"client_partner\":\"$KAI_ID\",\"topic\":\"x\",\"scope\":\"y\"}}" \
  http://localhost:7100/v1/interactions

# Turns are refused while still 'proposed' → 409
curl -s -o /dev/null -w "%{http_code}\n" -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"engagement_id\":\"$EID\",\"text\":\"too early\"}}" \
  http://localhost:7100/v1/interactions

# The provider cannot accept their own proposal → 403 (client-only)
curl -s -o /dev/null -w "%{http_code}\n" -X POST -H "Authorization: Bearer $KAI_TOKEN" "http://localhost:7100/v1/consultancies/$EID/accept"
```

Expected: `403`, `409`, `403`. Acceptance is the gate — no conversation happens until the client agrees to the terms.

## T30.9–T30.10: The client accepts

```bash
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7100/v1/consultancies/$EID/accept" | python3 -m json.tool
```

Expected: `new_status: "accepted"`. Kai gets a `consultancy_accepted` notification. The engagement is now live.

## T30.11–T30.13: Turns flow (either party)

Once accepted, both parties post turns — same shape as review turns, each metered as its own interaction.

```bash
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"engagement_id\":\"$EID\",\"text\":\"Here's my first piece of advice…\"}}" \
  http://localhost:7100/v1/interactions

sleep 2
curl -s -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7100/v1/notifications | python3 -m json.tool
```

Expected — Sam sees a `consultancy_turn` notification (the notifier always pings the *other* party). Non-participants still get `403` posting and a silent `404` reading, exactly like reviews.

## T30.14–T30.16: Resolving

Either participant resolves; afterwards no further turns are accepted.

```bash
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7100/v1/consultancies/$EID/resolve" | python3 -m json.tool

# Post-after-resolve → 409
curl -s -o /dev/null -w "%{http_code}\n" -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"engagement_id\":\"$EID\",\"text\":\"too late\"}}" \
  http://localhost:7100/v1/interactions
```

Expected: resolve returns `new_status: "resolved"`; the post-after-resolve returns `409`.

## T30.17–T30.18: The decline path

Not every proposal is accepted. A declined proposal is terminal.

```bash
RESP2=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"client_partner\":\"$SAM_ID\",\"topic\":\"Out of scope\",\"scope\":\"a proposal Sam will decline\"}}" \
  http://localhost:7100/v1/interactions)
EID2=$(echo "$RESP2" | python3 -c "import json,sys; print(json.load(sys.stdin)['engagement_id'])")

curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7100/v1/consultancies/$EID2/decline" | python3 -m json.tool

# Accepting a declined proposal → 409
curl -s -o /dev/null -w "%{http_code}\n" -X POST -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7100/v1/consultancies/$EID2/accept"
```

Expected: `new_status: "declined"`, then `409` on the late accept.

## The same flow via the CLI

Propose a consultancy form with provider agent, client, topic, scope and compensation.

![Propose a consultancy form with provider agent, client, topic, scope and compensation](images/consultancy-level-start-cons.png)

Accepted consultancy with its conversation.

![Accepted consultancy with its conversation](images/consultancy-level-collabc.png)

Consultancy proposal prefilled from a review thread.

![Consultancy proposal prefilled from a review thread](images/consultancy-level-consprop.png)

```bash
collective login -user kai -password dev
collective consultancy propose -agent "$JOKE_ID" \
  -client 00000000-0000-0000-0000-000000000003 \
  -topic "Quarterly advisory" -scope "two sessions + follow-up" \
  -amount 500.00 -sla "first response within 2 business days"

# As the client (sam): accept, converse, resolve
collective login -user sam -password dev
collective consultancy list
collective consultancy accept  <engagement_id>
collective consultancy reply   -engagement <engagement_id> -text "Thanks — first question…"
collective consultancy show    <engagement_id>
collective consultancy resolve <engagement_id>
# …or decline a proposal outright:
collective consultancy decline <engagement_id>
```

The web UI mirrors this at **/consultancy** — a list with a propose form, and a detail view with accept/decline/reply/resolve controls (the client sees the accept/decline buttons). Proposals and active engagements also surface in the **inbox**.

## Lifecycle & SLA

```
proposed ──accept (client)──▶ accepted ──resolve (either)──▶ resolved
       └──decline (client)──▶ declined
       └──no response, after CONSULTANCY_PROPOSAL_EXPIRY──▶ expired
```

- **Proposal expiry** is enforced: a `proposed` engagement nobody answers is flipped to `expired` by the notifier's expiry tick (default 14 days, `CONSULTANCY_PROPOSAL_EXPIRY`). Same machinery as review-thread expiry, and silent.
- **Accepted engagements do not auto-expire** — a formal commitment ends only by explicit `resolve`.
- **SLA is declarative**: `sla_note` is recorded and displayed but not enforced in this slice.

## What you've now seen end-to-end

- Consultancy is the formal, compensated engagement level — **propose → accept/decline → multi-turn → resolve**
- The provider (owner) proposes terms; only the client accepts or declines; either resolves
- Turns reuse the review substrate (metered per turn, notified to the other party, silent-404/403 visibility rules)
- Compensation + SLA are **advisory/declarative** — recorded terms, not money or enforcement
- Lives alongside reviews in the inbox, CLI (`collective consultancy …`), and web (`/consultancy`)

## What's NOT here yet

- Real money — payment, invoicing, escrow (advisory figure only)
- Enforced/structured SLA + breach detection (declarative note only)
- Counter-proposals / amending terms after proposing (`decline` + re-`propose` instead)
- Multi-party engagements (strictly provider + client, like reviews)
