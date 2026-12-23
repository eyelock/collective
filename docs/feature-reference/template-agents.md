# Tutorial 51: Seeded Template Agents (ADR-0095)

`tell-me-a-joke` and `tell-me-a-secret` were seeded once, into Kai's workspace,
with fixed UUIDs. Every collective got exactly those two rows, forever, owned
by whoever happened to be the seed partner — and a partner created *after* the
seed got nothing. But these agents were never platform machinery like the
Concierge ([ADR-0094](../architecture/adr/0094-collective-owned-agents.md)) —
they are **examples**: the first thing a new partner should see in their own
workspace, ready to poke at and make their own.

This tutorial covers the fix: **seeded template agents, copy-on-create**. The
canonical demo agents become **collective-owned templates** the collective
curates over time; every new partner receives their **own copy** at creation —
taken at the moment they join, and theirs from then on.

The automated twin is [`tests/e2e/51-template-agents.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/51-template-agents.sh).

## Why

Two distinct things were wanted, and one row can't be both:

- a **canonical template** — admin-editable, improving over time, never
  invoked from anyone's personal surface; and
- a **partner-owned copy** — the onboarding moment, fully the partner's:
  editable, publishable, hideable, deletable.

## How it works

[ADR-0095](../architecture/adr/0095-seeded-template-agents-copy-on-create.md)
splits the mould from the cast:

- **Templates live at collective scope.** `tell-me-a-joke` (…0001) and
  `tell-me-a-secret` (…0002) keep their fixed UUIDs but flip to
  `owner_scope='collective'` with a new `is_template` flag. A template is a
  real collective agent row — editable by a collective admin through the
  ADR-0094 `agent:manage_collective` gate — but it is the mould, not a cast:
  it renders under admin → Agents → **Collective agents** (marked
  `template`), never on Discover, the Directory, or anyone's `/me`.
- **Copy-on-create — on every partner-birth path.** The copy happens inside
  the same transaction that mints the workspace: `ProvisionPartner`
  (tools/provision-partner, direct mode) **and** nomination-approve (the
  registry path most real partners arrive by — associate → Partner, FR63).
  Each copies the **current** template set: fresh UUID, the template's name /
  description / classification / system prompt / response field as they stand
  right now, **plus its ACLs** (the joke's `open=full` and the secret's
  `open=denied` posture carries). The copy holds no link back to the template.
- **One-time backfill.** The implementing migration seeded the existing cast
  (Kai, Noor, Sam, Priya, Marcus, Jo) with the same copies a fresh partner
  gets — idempotent, keyed on the `(collective_id, owner_partner, name)`
  unique constraint. Associates (no workspace) are excluded by construction.
- **No sync, ever.** When an admin edits a template, **existing copies are
  untouched** — a partner's copy is *theirs*, and silently rewriting an agent
  someone may have edited would be the opposite of ownership. New partners get
  the newer template; everyone who already has a copy keeps theirs.
- **The admin escape hatch.** `POST /v1/partners/{username}/seed-templates`
  (gated by `agent:manage_collective`; a button on admin → Agents) runs the
  same copy for a chosen partner on demand — re-seed after a delete, or seed a
  partner who predates the feature. Idempotent: already-present names are
  skipped, never overwritten.
- **Hide ≠ delete.** A partner who doesn't want the demo can **hide** their
  copy — `hidden_at`, a reversible soft mark set/cleared via
  `POST /v1/agents/{id}/hide` / `/unhide`. A hidden copy drops from `/me`,
  Discover, the Directory, the marketplace listing, and its plugin's bundle
  (a new clone or ZIP; copies already installed do not change), but stays fully
  editable (and restorable) from the partner's own agents view. Delete stays
  available beside it — hide is the gentler default. The standing rule holds:
  a partner never loses CRUD on their own agent.

Billing needs no new work: copies are partner-owned, and the uncopied
collective fixtures already bill the **caller**
([ADR-0094](../architecture/adr/0094-collective-owned-agents.md), tutorial 50).

## Walkthrough

All steps run against a stack with the cast seeded (`make dev`). Kai is a
collective admin; Noor and Sam are plain partners.

### 51A — Templates at collective scope; the cast holds copies

```bash
# T51.1/T51.2 — the joke template, by its preserved fixed UUID
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/agents?collective_id=c0" \
  | jq '.results[] | select(.agent_id=="10000000-0000-0000-0000-000000000001")
        | {owner_scope, is_template}'
```

**Expected:** `owner_scope: "collective"`, `is_template: true`.

```bash
# T51.3–T51.6 — Kai's own copy: fresh UUID, carried ACLs, real owner
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/workspaces/kai/agents?collective_id=c0" \
  | jq '.agents[] | select(.name=="tell-me-a-secret") | .agent_id'
```

**Expected:** a UUID that is *not* `…0002`. Sam's access check on it returns
`open deny` (the copied ACL); Kai's returns `owner` (the override moved onto
the copy, where it belongs).

### 51B — Admin-curated templates; no sync

```bash
# T51.7/T51.8 — a collective admin edits the template and reads it back
curl -s -X PATCH -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"description":"T51 curated demo","system_prompt":"T51 V2 PROMPT — dad jokes only."}' \
  "$REGISTRY_URL/v1/agents/10000000-0000-0000-0000-000000000001?collective_id=c0"
```

**Expected:** `200`; the same edit from Noor is `403` (T51.9 — the ADR-0094
gate). Sam's existing copy still carries the *old* prompt (T51.10 — no sync).
On the web this lives at **admin → Agents → Collective agents → Edit**
(`/admin/agents/{id}`), behind the `IsCollectiveAdmin` display hint; the
registry enforces the permission on every write (ADR-0091).

### 51C — The seed escape hatch

```bash
# T51.11–T51.15 — Noor deletes her copy; an admin re-casts it
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/partners/noor/seed-templates?collective_id=c0"
```

**Expected:** `{"seeded":["tell-me-a-joke"],"skipped":["tell-me-a-secret"]}` —
only the missing template is copied, and the fresh copy carries the **current**
(edited) template prompt: future copies only. Re-running seeds nothing
(T51.15). A plain partner gets `403` (T51.16); seeding an associate without a
workspace is a clean `409` (T51.17).

### 51D — Hide ≠ delete

```bash
# T51.18–T51.21 — reversible, keeps CRUD
curl -s -X POST -H "Authorization: Bearer $NOOR_TOKEN" \
  "$REGISTRY_URL/v1/agents/$NOOR_SECRET/hide?collective_id=c0"
```

**Expected:** `hidden_at` set on her workspace listing (still listed there —
that's where the **Unhide** affordance lives, on the agent's Setup tab); the
copy drops from `/me`, Discover, and the Directory; a PATCH while hidden still
works (T51.20); unhide clears the mark (T51.21). Hiding a *template* is `400`
(T51.22) — it never sat on a partner surface; and Sam can't hide Noor's copy
(`403`, T51.23).

## Where you'll see it

Collective admin list of collective-owned agents, with template badges.

![Collective admin list of collective-owned agents, with template badges](images/template-agents-admin-agents-collective.png)

Admin edit page for a collective-owned agent.

![Admin edit page for a collective-owned agent](images/template-agents-adminagent.png)

- **A new partner's workspace** starts with their own `tell-me-a-joke` and
  `tell-me-a-secret` — the onboarding moment, actually theirs.
- **admin → Agents → Collective agents** shows the templates marked
  `template`, with Edit (`/admin/agents/{id}`) and the **Seed templates to a
  partner** form.
- **The agent's Setup tab** (workspace view) carries the Visibility panel —
  Hide / Unhide.
