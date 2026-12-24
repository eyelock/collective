# Tutorial 14: The Web UI

The CLI is the **complete** surface — every endpoint reachable from `collective …` is also reachable from the web. But for the non-technical Partner persona ([Priya](./README.md#personas)), the web is where the platform actually feels like a product.

This chapter walks the web UI end-to-end: login, the sidebar, the agent detail panels (where C2 lives), the engage modals (where C3 lives), inbox, reviews, notifications. Nothing here is new functionality — it's the htmx surface over everything tutorials 11–13 built on the CLI.

## Prerequisites

You should already have:

- `make dev` running (gateway + registry + concierge + meter + logger + notifier + **web** all up — see Tutorial 1 if not)
- Keycloak realm `collective` imported (it is, after first `make dev-infra`)

## Where it lives

```
http://localhost:7500
```

That's the web service. Same Postgres, same Keycloak realm, same gateway underneath — just a different client.

> **Why a separate port?** See [ADR-0023 — htmx + Pico server-rendered web](../architecture/adr/0023-htmx-pico-server-rendered-web.md). The short answer: every service in the Collective stack runs on its own port from day one so the topology is honest, and the web is no exception. The rendering approach (server-rendered htmx, no build pipeline) is unchanged since ADR-0023; the *look* has since moved from Pico onto Basecoat components ([ADR-0124](../architecture/adr/0124-adopt-basecoat-ui-component-look.md)).

## 1. The login flow

Open `http://localhost:7500` in a browser.

You won't see the app yet — instead the browser bounces through Keycloak. The flow is **OIDC authorization-code with PKCE** ([ADR-0024](../architecture/adr/0024-oidc-redirect-pkce-for-web.md)):

1. Web service redirects to Keycloak's `/auth` with `code_challenge=<sha256(verifier)>`
2. You log in as `sam` / `dev` (or `kai` / `dev`, or `noor` / `dev`)
3. Keycloak redirects back to `http://localhost:7500/oauth/callback?code=…`
4. Web service exchanges the code (proving it has the original PKCE verifier) for a JWT and starts a session
5. Browser lands on `/` and is redirected to Sam's workspace

The session cookie is `HttpOnly` and short-lived. The JWT lives only in server memory — never in the browser. That's the security posture; the htmx in the page can't accidentally leak a token.

> **Tutorial test:** open `http://localhost:7500/inbox` in a private window. You'll be redirected to `/login` and then Keycloak. That's the `requireAuth` middleware doing its job.

## 1b. The dashboard (home)

Dashboard listing everything that needs you, with spine and depth filters and the Start something button.

![Dashboard listing everything that needs you, with spine and depth filters and the Start something button](images/web-ui-home.png)

Start something menu offering Task, Project, Question, Review, Consultancy and Discussion.

![Start something menu offering Task, Project, Question, Review, Consultancy and Discussion](images/web-ui-startmenu.png)

After login you land on `/` — the **dashboard**, home from day one (there's no separate welcome page any more). It composes, in one view:

- **Get set up** — an onboarding card that's prominent until you've published your first agent, then disappears. You can dismiss it with *Don't show this again*; that choice is stored per-Partner (ADR-0080), so it follows you across devices, and *Show it again* on your profile brings it back.
- **Your agents have been working** — the questions your agents *answered* while you were away, shown as readable threads (the question + what your agent said in your name). This is the identity moment: "that's exactly what I would have said."
- **Waiting for you** — your queue: open questions, reviews, consultancy.
- **Your threads** — the forum discussions you started or posted in. Each has a **Mute** button: muting hides the thread from here *and* silences its notifications (including @mentions inside it). Unmute restores both.
- **Around the collective** — a glimpse of published agents and the people behind them, linking into Discover.

> Mute is per-Partner ([ADR-0059](../architecture/adr/0059-thread-participation-feed-and-mute.md)). It's about feeds and notifications, not access — you can still open a muted thread directly.

## 2. The sidebar

After login as **Sam**, you'll see the left-hand nav, restructured around three buckets ([ADR-0058](../architecture/adr/0058-persistent-concierge-web-integration.md), Phase 4 Track B):

```
Your expertise
  Overview
  Agents
  Agent activity
The collective
  Discover
  Forums
  Projects
  Network          (rolodex + durable Associates; §7a)
Your engagement queue
  Inbox
  Reviews
  Consultancy
  Notifications
Insights            (collapsed)
  Analytics · Billing · Cost distribution
  Recognition · Capability gaps · Suggestions
Collective admin    (admins only)
  Admin · Nominations
```

The three buckets answer three questions: *what do I offer?* (your expertise), *what's around me?* (the collective), *what needs me?* (your engagement queue). Your profile, workspace settings, and log out moved into a **user menu** in the top-right (click your username). Every section reads from the same registry/gateway endpoints the CLI does — there is no separate web API.

> **My profile** (`/profile`, from the user menu) leads with a *how you appear to Partners* preview — your display name, availability, and skills as chips, exactly as the Partners who list you in their network see them (FR8) — above the edit form.

> The previous 15-item, six-section feature index is gone, along with the standalone *Welcome / Onboarding* page — onboarding moves into the dashboard. **Discover** is the collective's browsable front door (see §1c).

## 1c. Discover

Discover page listing agents in the collective, each with an Ask this agent button.

![Discover page listing agents in the collective, each with an Ask this agent button](images/web-ui-discover.png)

`/discover` lists the collective's published agents, each showing the Partner behind it. The founding agents (`tell-me-a-joke`, `tell-me-a-secret`) lead the way under **Try these** — the first thing a new Partner experiences. Search narrows the list (`?q=`).

Every card has **Ask this agent**: clicking it points the Concierge drawer at that agent (the header shows "asking <agent>"), and your next question brokers straight to it — *back to the front door* returns the drawer to the general concierge. So Discover and the Concierge are one surface: browse, then ask, without leaving the page.

## 1d. Forums

Forums list.

![Forums list](images/web-ui-forums.png)

`/forums` lists the collective's discussion channels. Open one to see its threads and **Start a discussion** (topic + opening message); open a thread to read it and **Reply**. Two Phase 4 Track B Step 9 touches:

- **@mention autocomplete.** Type `@` in any compose box and a dropdown suggests collective members *and* agents (e.g. `@tell-me-a-joke`). Pick one (click, or arrow-keys + Enter) and it inserts the handle. Mentioning a member notifies them; mentioning an agent pulls it into the thread to respond. The candidate list is the live members + agents read — purely a compose aid; the gateway still parses the `@handles` from the posted text.
- **Create a forum.** The *Create a forum* disclosure on the index opens a new collective-wide channel. It needs forum-admin permission (`channel:create`, [ADR-0037](../architecture/adr/0037-services-check-rbac-via-registry-not-local-sql.md)); without it, the collective declines with an inline note.

## 2a. The persistent Concierge

Concierge drawer with a question and its reply.

![Concierge drawer with a question and its reply](images/web-ui-drawer-chat.png)

The founding documents call the Concierge "the collective's front door" — and now it's reachable from every page, not just the CLI. Look for the **Concierge** tab on the right edge of any screen (or the *Ask the Concierge* button in the top bar). Click it and a drawer slides in:

- Type a question — "what can I do here?", "who can help with event planning?" — and hit **Ask**.
- Each turn brokers to the dedicated `concierge` agent through the concierge service's `/v1/concierge/broker` (`engagement_level=assistant`). The CLI equivalent is `collective ask 10000000-0000-0000-0000-000000000004 -text "…"`.
- The conversation lives on your session, so it **survives navigation** — open the drawer, move to another page, and the thread is still there. **Clear** resets it.

> **What it is (and isn't), per [ADR-0058](../architecture/adr/0058-persistent-concierge-web-integration.md):** this ships the conversational **mask** — a real front-door agent that answers and points you onward, honest about the limits of what's been published. The fuller orchestration ADR-0058 describes (searching the registry, probing agents, triaging to a consultant) lands behind the same drawer in later steps. The UX won't change when it does.

## 3. Workspace overview

Path: `/workspaces/sam-ws`

Shows:
- Workspace metadata (slug, owner, created date)
- Member list (Sam = owner, anyone with a `role_assignment` scoped to this workspace)
- Agents owned by this workspace

> **CLI equivalent:** `collective workspace show -slug sam-ws` (Tutorial 11.2).

## 4. Agents list and detail

Agent detail page on the Setup tab, with the description editor and the row of tabs.

![Agent detail page on the Setup tab, with the description editor and the row of tabs](images/web-ui-agent-setup.png)

Agent Engage tab with Ask a question, Start a review and Consider consultancy buttons.

![Agent Engage tab with Ask a question, Start a review and Consider consultancy buttons](images/web-ui-agent-engage.png)

Agent Skills tab listing enabled skills and the ynh install command.

![Agent Skills tab listing enabled skills and the ynh install command](images/web-ui-agent-skills.png)

Permissions tab: current ACLs, effective access, change history, ACL editor, preview and member access check.

![Permissions tab: current ACLs, effective access, change history, ACL editor, preview and member access check](images/web-ui-acl-preview.png)

Agent Compliance tab showing the four consumer safeguard disclosures.

![Agent Compliance tab showing the four consumer safeguard disclosures](images/web-ui-agent-compliance.png)

Path: `/workspaces/sam-ws/agents`

Lists every agent owned by this workspace. Click one — say `tell-me-a-joke` — to reach `/workspaces/sam-ws/agents/<id>`. This is the **C2 page** — everything from Tutorial 12 lives here in one screen:

### The C2 panels

| Panel | What it shows | CLI equivalent |
|---|---|---|
| **ACL editor** | Each row is a **member picker** (pick a collective member by name) plus `open` (anyone authenticated) / `collective` (every member), and a level. No raw UUIDs — the web resolves the chosen name to `partner:<uuid>` before the PUT to `/v1/agents/{id}/acls`. | `collective acl set …` |
| **Preview** | "What would change if I applied this?" — diff of effective access. POSTs to `/v1/agents/{id}/acls/preview` but does not commit. | `collective acl preview …` |
| **Effective** | Flattens role-based ACLs into per-partner decisions. Shows *who* can do *what*, right now. | `collective acl effective -agent <id>` |
| **History** | Audit trail — every ACL change with reason + JSONB before/after snapshots ([ADR-0019](../architecture/adr/0019-acl-audit-snapshots-not-diffs.md)). | `collective acl history -agent <id>` |
| **See what a member can access** | Pick any collective member by name; shows the decision + the rule path that produced it. No real interaction is fired. | `collective access test -agent <id> -caller <username>` |

The point of having all these panels on one screen is that the security model is **visible**. You can preview a change, apply it, see the audit row, and check that a specific member is now denied — all without leaving the page.

### Runtime: platform-hosted vs partner-hosted

Below the ACL panels, the **Runtime** section shows where this agent actually executes:

- **Platform-hosted** (the default, empty `runtime_url`) — interactions run on the Collective's own invocation path (the in-process LLM/canned path).
- **Partner-hosted** — the gateway dispatches each interaction to a runtime the owner hosts themselves, at the agent's `runtime_url` ([ADR-0038](../architecture/adr/0038-partner-runtime-dispatch-and-inbound-call-token.md)).

The **owner** gets an inline form to set or clear that URL; the registry endpoint (`PUT /v1/agents/{id}/runtime`) is **owner-gated** — `runtime_url` is owner-settable metadata, not an ACL, so even a workspace co-admin can't repoint someone else's agent at infrastructure they control. Everyone else sees the mode read-only. Switching to partner-hosted changes *where* the agent runs but not the safety contract below: the gateway still mints the call-token and attaches its own safeguards envelope, which a Partner runtime cannot disable.

### Consumer safeguards (what the world sees)

The **Consumer safeguards** section is a live preview — fetched from the gateway's `GET /v1/agents/{id}/safeguards` — of the exact four disclosures wrapped around every `assistant`-level reply (FR35–37): the AI declaration, the guidance disclaimer, source attribution, and the escalation path. It is the same `applySafeguards` output the hot path produces, so the preview can never drift from what's enforced. If you can't access the agent, the preview is silently absent (NFR10: a denial is indistinguishable from the agent not existing).

### The engage modals

Below the C2 panels, three buttons:

| Button | What happens | Engagement level |
|---|---|---|
| **Ask a question** | POSTs to `/v1/interactions` with `engagement_level=question`. Tutorial 7. | `question` |
| **Start a review** | POSTs to `/v1/interactions` with `engagement_level=review` — opens a multi-turn thread. Tutorial 13. | `review` |
| **Consider consultancy** | Captures intent. Currently a "coming soon" screen — full Partner-to-Partner consultancy is Phase 3. | (intent only) |

## 5. Inbox

Path: `/inbox`

The single "everything involving me" view:
- Open questions where you're the asker or the answerer
- Open review threads where you're a participant
- Consultancy proposals and active engagements
- **Threads you're in** — the forum discussions you started or posted in (Phase 4 Track B Step 5). Each has a **Mute** button: muting hides the thread here and silences its notifications (htmx-swaps the section so it drops out instantly). This is the same `/v1/me/discussions` participation feed the dashboard surfaces ([ADR-0059](../architecture/adr/0059-thread-participation-feed-and-mute.md)) — the inbox just adds it alongside the engagement queue, and the feed already excludes muted threads.

The questions + reviews are surfaced from the same `subject_id` rename ([ADR-0022](../architecture/adr/0022-subject-id-replaces-question-id-on-notifications.md)) — one inbox, two kinds of subject.

> **CLI equivalent:** `collective inbox` (the threads section is web-only — it composes the dashboard's discussions read).

## 6. Reviews

Path: `/reviews`

Lists every review thread you can see. Click in to a thread — you'll see the turn history and a reply box. Submitting the reply POSTs to `/reviews/{id}/reply`, which under the hood calls the gateway's `/v1/interactions` with `engagement_level=review` and `thread_id` set.

If you opened the thread or own the agent, you'll also see a **Resolve** button. Resolving emits an interaction with `status=resolved` (Tutorial 13.10–13.12).

## 6a. Consultancy

Path: `/consultancy`

Lists the formal, compensated engagements you're in, filterable by status. The **Propose consultancy terms** form is where a provider opens one — and as of Phase 4 Track B Step 8, it picks rather than types: the **Agent** field is a dropdown of *your* agents, and the **Client** field is a member picker (it sends the member's `partner_id`, the UUID the gateway requires, while showing you the username — and excludes yourself). No more pasting two UUIDs. See Tutorial 30 for the full consultancy lifecycle.

## 7. Members

Workspace members page with the Add a member form.

![Workspace members page with the Add a member form](images/web-ui-members.png)

Path: `/workspaces/sam-ws/members`

Add a member by username + role:

- `workspace.co_admin` — full ACL edit, cannot transfer the workspace
- `workspace.viewer` — read-only

Roles use slugs ([ADR-0015](../architecture/adr/0015-rbac-schema-permission-slugs-not-roles.md)) so the CLI, schema, API, and UI all speak the same name. Display names are a UI concern only.

> **CLI equivalent:** `collective workspace members add -workspace sam-ws -partner noor -role workspace.co_admin`.

## 7a. Network & sharing (the contractor flow)

Network page, Associates tab.

![Network page, Associates tab](images/web-ui-network-associates.png)

Access rides on the work; the relationship rides on trust ([ADR-0077](../architecture/adr/0077-contractors-are-contacts-associates-are-durable-assignments-dissolve.md)). The assignment container is gone — a 2-party project covers "work from me", so sharing happens on the project and the durable relationship lives on Network.

**Network** (`/network`) has two parts:

- **Rolodex** — your contact cards (FR6/FR8). A card is a *reference*, not a platform user: name, skills, availability, contact, and a private markdown note. Add and edit cards freely; existing collective members are **not** offered as contacts (Partner↔Partner collaboration is what projects are for). Each active card has **Bring on board** — that mints the FR72 invitation *from the card* and shows a one-time activation link. The invitee names themselves and signs in as your **Associate**; the card flips to *converted* and links the person.
- **My Associates** — the durable, person-level relationships. One row each: display name, since-when, the projects they're on, the agents currently shared with them (aggregated across your projects' shares), your private note, and **Remove**. Removal is a deliberate, relationship-level act: it cascade-revokes every agent you shared and removes them from your projects, with a confirm that says exactly that. An Associate row also offers **Nominate** (for full Partner membership, FR63).

**Sharing an agent** happens on the **project detail** page (`/projects/{slug}`), per member row: pick one of *your* agents by name and a level (*bounded* / *full*), see live shares, and revoke one. Shares end automatically when the project is archived — re-engagement is a new project with fresh grants.

**The Associate's face** (`/associate`) is where an invited Associate lands when they sign in — a read-only view of exactly three things: the projects they're on, the agents shared with them, and who brought them on board.

> **CLI equivalents:** `collective network …` (cards, associates, shares).

## 8. Notifications

Notifications list with unseen entries and links to each item.

![Notifications list with unseen entries and links to each item](images/web-ui-notif-top.png)

Path: `/notifications`

Per-Partner notification feed. `question_received`, `question_answered`, `review_opened`, `review_turn`, `review_resolved`. Click a notification → marks it seen, follows the deep-link to the subject.

## 9. Settings and Activity

Workspace settings, Details tab.

![Workspace settings, Details tab](images/web-ui-settings-details.png)

Workspace settings, Danger zone with transfer and delete.

![Workspace settings, Danger zone with transfer and delete](images/web-ui-settings-danger.png)

`/workspaces/sam-ws/settings` — update the display name, transfer ownership ([ADR-0017](../architecture/adr/0017-one-workspace-per-partner-per-collective.md): one workspace per Partner per collective), delete (rejected if any agents exist).

`/activity` — per-workspace activity feed. Reads from `interactions` + `acl_changes`. Useful for "what changed this week?".

Both are kept deliberately thin — the deeper surfaces are the C2 panels and the inbox.

## 10. Logout

In the **user menu** (top-right — click your username), alongside *My profile* and *Workspace settings*. Hits `/logout`, clears the session, redirects to Keycloak's logout endpoint, then back to `/login`.

## Test plan (manual)

Walk these in order to confirm a clean Wave 1:

1. Log in as Sam. Open the agent detail for `tell-me-a-joke`. Use **Preview** to deny `open`, eyeball the diff, apply the change.
2. Log out, log in as Kai. Try to use `tell-me-a-joke` from `/workspaces/sam-ws/agents/<joke_id>` → **Ask a question** — should be denied with the reason from the preview.
3. Log in as Sam again. Open the **History** tab — your change should be at the top with the audit reason you typed.
4. Use **See what a member can access** with `kai` selected — should show denied + the matching rule.
5. Restore `open=full`. Kai's next ask works again.
6. Still as Sam, scroll to **Consumer safeguards** — confirm the four disclosures name Sam as the operator. Then in **Runtime**, set a `runtime_url` (e.g. `https://runtime.example/x`), save, and confirm the section now reads *partner-hosted*; clear it to revert.
7. Log in as Kai and open the same agent — the Runtime section is read-only ("Only the agent's owner can change where it runs").
8. From Sam, click **Start a review** on `tell-me-a-joke` — write a topic + opening turn. Confirm `/reviews` lists it. As Kai, reply. As Sam, resolve.
9. Open `/notifications` as Kai — should see `review_opened` then `review_turn` then `review_resolved`.

Every one of those flows has CLI parity in tutorials 11–13. The web just makes them clickable.

## Where to go next

- The CLI is still the fastest way to script setup — see tutorials 11–13.
- For the architectural why behind every choice in this chapter: [ADR-0023](../architecture/adr/0023-htmx-pico-server-rendered-web.md), [ADR-0024](../architecture/adr/0024-oidc-redirect-pkce-for-web.md), [ADR-0013 (web parity)](../architecture/adr/0013-native-first-clients-web-parity.md).
