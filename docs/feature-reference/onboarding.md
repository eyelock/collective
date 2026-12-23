# Tutorial 19: Guided onboarding (start here)

If you're brand-new to Collective and just want to get your first agent published, this is the only tutorial you need. The other 18 are deep dives — useful, but optional.

The onboarding flow is itself a Collective agent: `onboarding-guide`. You talk to it, it tells you what to do next, you go do it. It knows where you are because it derives your progress from the platform's existing tables — no extra state, no checklist forms.

Dashboard listing everything that needs you, with spine and depth filters and the Start something button.

![Dashboard listing everything that needs you, with spine and depth filters and the Start something button](images/onboarding-home.png)

## The three milestones

```
[1] Workspace exists       →  [2] First agent       →  [3] First publish
```

Each can be done in one short session. The guide tells you which one you're on and what to do next.

## Walkthrough

Welcome page with onboarding progress and the guide form.

![Welcome page with onboarding progress and the guide form](images/onboarding-welcome.png)

### 0. Boot the stack

```bash
make dev
```

That brings up Postgres, Keycloak, GreenMail, and all the services. Wait until `http://localhost:7500/health` returns OK.

### 1. Log in for the first time

Open `http://localhost:7500` in a browser. You'll be redirected to Keycloak. Log in as one of the seeded Partners — say `sam` / `dev`.

If you've never logged in before AND you don't yet have a workspace + agent + publish, you'll land on **`/welcome`** instead of your workspace overview. That's by design.

### 2. The welcome page

You'll see:

- **Track selection** (FR54) — on your very first visit (no workspace yet) you'll be asked one question: *"Are you a developer / AI engineer, or a consultant / domain expert?"* Pick your track. The page then shows CLI commands (technical) or wizard links (non-technical) as appropriate.
- **AI literacy notice** (FR55) — a collapsible "What you need to know about AI agents" section. It's expanded on your first visit, collapsed once you have a workspace. It covers: agents are AI not humans; responses are guidance not professional advice; how to find an agent's owner.
- **Permission demo** (FR56) — a "See what you can access" panel showing the `tell-me-a-joke` agent (open ACL, accessible) and a private agent (open/denied ACL, shown as `[private agent]`). This makes the permission model concrete before you've created anything.
- **Progress strip** showing the three milestones (`○ ○ ○` for brand-new)
- **Ask the guide** form

Type "what's next?" in the guide form. Click **Ask**. The guide replies — for a level-1 Partner, something like:

> Workspace ✓. Next: create your first agent. The wizard is the easiest path — Sidebar → Agents → New agent...

Follow the suggestion. Come back to `/welcome` whenever you're stuck — the guide adapts.

### 3. Create your first agent

Sidebar → **Agents → + New agent**. That's the wizard from [Tutorial 15](./agent-builder.md). Pick a name + description, accept defaults for everything else, give yourself ACL access, save.

Refresh `/welcome` — the second milestone is now ✓. Ask the guide again. It'll tell you to publish.

### 4. Publish your agent

```bash
collective publish <your-new-agent-id>
```

(The wizard's confirmation page shows the agent ID, or check `collective workspace agent list`.)

Refresh `/welcome`. Three ✓. You're onboarded.

### 5. After onboarding

You can keep asking the guide forever — but at progress_level 3 it'll politely step out of the way and point you at the next layers (channel adapters, reviews, the marketplace, etc.).

The `/welcome` page stays in the sidebar as a permanent "I'm new" anchor. The redirect from `/` stops once you're at level 3 — you'll land on your workspace overview by default.

## CLI

Same flow, terminal-only:

```bash
# Find the onboarding agent + ask it directly
collective interact 10000000-0000-0000-0000-000000000003 -payload '{"query":"what's next?"}'
```

Or via the agent name in `collective workspace agent list` if you've forgotten the UUID.

## What the guide knows

The `onboarding-guide` agent reads (live, per call):

- Does the caller have a workspace? (`SELECT EXISTS ... FROM workspaces WHERE slug = caller.username`)
- Does the caller own any agents? (`agents WHERE owner_partner = caller`)
- Has the caller published anything? (`agent_publications WHERE owner_partner = caller`)

Those three booleans collapse to a `progress_level` (0–3). The guide's response is keyed off it — both the canned-fallback path (no LLM key) and the LLM-augmented path (LLM gets the progress as additional context in its system prompt).

## Changing your track

If you picked the wrong track, or want to switch later:

```bash
curl -s -X PATCH \
  -H "Authorization: Bearer <your-token>" \
  -H "Content-Type: application/json" \
  -d '{"track":"non-technical"}' \
  http://localhost:7101/v1/partners/<your-username>/onboarding
```

Valid values: `technical`, `non-technical`.

## Manual test plan

1. **Brand-new** — log in with a fresh Partner (or reset `onboarding_track` to NULL in psql). Land on `/welcome`. Confirm track-selection form appears.
2. **Pick technical** — submit the form. Confirm page reloads with CLI-focused copy and the form is gone.
3. **AI literacy** — confirm the "What you need to know" section is expanded on first visit, collapsed once you have a workspace.
4. **Permission demo** — confirm `tell-me-a-joke` shows ✓ and the private agent shows ✗ in the "See what you can access" panel.
5. **Ask the guide** — type "what's next?". Confirm a response appears inline (htmx swap, no page reload).
6. **After workspace** — progress strip shows `✓ ○ ○`. Ask again; response should talk about creating an agent.
7. **After first agent** — `✓ ✓ ○`. Response should talk about publishing.
8. **After publish** — `✓ ✓ ✓`. Response should congratulate + point at next layers. `/` should now redirect to your workspace overview, not `/welcome`.

E2E (`tests/e2e/19-onboarding.sh`) covers levels 0–3 + the track API (T19.8–T19.12).

## What's not in this capability

- **Per-step recap** — the guide focuses on the current next-step only. Use the full feature reference at `/docs/feature-reference/` if you want depth.
- **Multi-turn memory** — each call is independent. For longer help, open a real review thread with the guide using `engagement_level=review` (it's still just an LLM-driven agent — your mileage may vary).
- **Onboarding for non-`c0` collectives** — seeded only in `c0`. When a Phase 3 capability adds collective creation, the same agent template gets re-seeded into each new collective.

## Under the hood

- **Schema:** `tools/migrate/migrations/20260529010000_partner_onboarding_track.sql` — `onboarding_track` column on `partners`
- **Registry:** `services/registry/handlers_onboarding.go` — `GET/PATCH /v1/partners/{username}/onboarding`
- **Seeded agent:** `onboarding-guide` at `10000000-...-0003`, ACL'd open=full
- **Gateway:** `services/gateway/onboarding.go` — `onboardingProgress` + `invokeOnboardingCanned`
- **Web:** `services/web/handlers_welcome.go` + `services/web/templates/welcome.html`
- **Root redirect:** `services/web/main.go::handleRoot` — `/` → `/welcome` when progress < 3
