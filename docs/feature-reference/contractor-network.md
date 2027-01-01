# Tutorial 32: Contractor cards + durable Associates (PRD FR5–8, FR58, FR63, FR64, FR72, FR77, FR78)

A Partner doesn't only collaborate with other Partners. They also keep a **rolodex** — the tradespeople, freelancers, and specialists they bring in for a job — and occasionally pull one of them *onto the platform* to work alongside them. This chapter is about that relationship: how a contact becomes a collaborator, how access is granted and revoked, and where it all dissolves into primitives you already know.

Two rules carry the whole model ([ADR-0077](../architecture/adr/0077-contractors-are-contacts-associates-are-durable-assignments-dissolve.md)):

> **A card is a contact, not a user.** A contractor card carries no identity, no credentials, and no ACLs — ever. It is the Partner's private reference material, nothing more.
>
> **Access rides on the work; the relationship rides on trust.** Sharing an agent happens *on a project* and lapses when that project closes. The durable relationship is removed only by a separate, deliberate act.

The automated twin is [`tests/e2e/32-contractor-network.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/32-contractor-network.sh).

> **Superseded model.** This chapter previously taught a *graduation ladder* — per-engagement `engagement.associate` roles that auto-reverted on "conclude", inside a hand-rolled `project_engagements` container. ADR-0077 retired all of that. A 2-party project ([ADR-0073](../architecture/adr/0073-one-collaboration-primitive.md)'s parties dial at 2) covers "work from me", so the third noun and its leak-prone conclude transaction are gone. "Graduate" now means exactly one thing — the [deepening ladder](./deepen-and-graduate.md) (ADR-0074) — and the membership verb is **bring on board**.

## The model

| FR | What it means now | Where it lives |
|---|---|---|
| FR6 / FR8 | a curated contractor network | **contact cards** + the Partner's private annotation (`contractor_cards`) |
| FR64 | "graduate a Contractor → Associate" | one-time **bring on board** (card → person) |
| FR72 | invitations mint an identity | the FR72 invite is struck **from a card** (ADR-0048/0069, reused) |
| FR5 / FR7 | Associate access scoped to the work | **project membership** + **project shares** (`project_shares`) |
| FR77 | revoke when the work concludes | shares **lapse automatically** when the project is archived |
| FR63 | nominate Associate → Partner | unchanged — nomination + collective-admin approval |
| FR78 | contractor ↔ Partner communication | outbound via the card's contact; in-platform messaging begins at Associate |

Three layers, each a primitive you've already met re-anchored:

- **A Contractor is a card.** `contractor_cards` is a Partner's rolodex entry — name, skills, contact, and a private note. There is **no `partners` row** behind it: a contractor who never acts on the platform meters nothing and needs no identity. Existing collective members are *not* offered as contacts — Partner↔Partner collaboration is what [projects](./collaboration-workspaces.md) are for. A card's *availability* is no longer a freetext/enum field on the card itself — the [Schedule spine](./schedule-spine.md) (ADR-0162) is the migration seam: once a card is brought on board it has a real partner identity, and the rolodex shows that person's structured weekly windows instead.
- **An Associate is a durable edge.** Bringing a card on board mints the `partners` row + member identity (the FR72 invite, ADR-0069 self-named activation) **and** a `network_membership` edge at `tier='associate'`. The edge **persists across projects** — finishing work never demotes anyone. The card flips to `converted` and links the minted member, for history.
- **A share is a project-scoped ACL.** `project_shares` mirrors an `agent_acls` grant (`subject='partner:<id>'`) so that **closing the project cascade-revokes exactly those grants** in one audited transaction ([ADR-0019](../architecture/adr/0019-acl-audit-snapshots-not-diffs.md)). Re-engagement is a *new* project with fresh grants — that friction is deliberate.

## Setup

```bash
REGISTRY_URL=http://localhost:7101
GATEWAY_URL=http://localhost:7100
for u in sam noor kai; do
  name="$(echo "$u" | tr '[:lower:]' '[:upper:]')_TOKEN"
  eval "$name=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
    -H 'Content-Type: application/x-www-form-urlencoded' \
    -d "grant_type=password&client_id=collective-platform&username=$u&password=dev" \
    | python3 -c 'import json,sys; print(json.load(sys.stdin)["access_token"])')"
done
```

## T32.1–T32.5: Curate the rolodex (FR6/FR8)

Sam adds a contractor to his rolodex. A card is created **free-form** — there's no person to look up, because a card is not a user. He lists it (status `active`, no linked member), edits it, and annotates it with a private note.

```bash
CARD=$(curl -s -X POST "$REGISTRY_URL/v1/workspaces/sam/cards" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"Dev the Florist","skills":["floristry","styling"],"contact":"dev@example.com","annotation":"recommended by a client"}')
CARD_ID=$(echo "$CARD" | python3 -c 'import json,sys; print(json.load(sys.stdin)["card_id"])')

curl -s "$REGISTRY_URL/v1/workspaces/sam/cards" -H "Authorization: Bearer $SAM_TOKEN" | python3 -m json.tool
```

The card grants **nothing** — creating it mints no network edge and no ACL. And the rolodex is private: a second Partner (Noor) asking for Sam's cards is denied `403`, because `network:manage` is scoped to the owning workspace.

## T32.6–T32.12: Bring on board (FR64/FR72) — card becomes a person

This is the one threshold crossing. Sam strikes the FR72 invitation **from the card** (owner-only `network:invite`); the contact opens the activation link, **names themselves** (ADR-0069), and signs in. In one transaction the platform mints the `partners` row, the member session token, and the durable `tier='associate'` edge — and flips the card to `converted`, linked to the new member.

```bash
INV=$(curl -s -X POST "$REGISTRY_URL/v1/workspaces/sam/invitations" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" -d '{"card_id":"'"$CARD_ID"'"}')
RAW_TOKEN=$(echo "$INV" | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')

# Anonymous accept at the GATEWAY (the token is the credential, ADR-0045);
# the invitee chooses their own username + display name.
ACCEPT=$(curl -s -X POST "$GATEWAY_URL/v1/invitations/accept" -H "Content-Type: application/json" \
  -d '{"token":"'"$RAW_TOKEN"'","username":"dev","display_name":"Dev (Floristry)"}')
MEMBER_TOKEN=$(echo "$ACCEPT" | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')
```

Notes the twin asserts:

- The minted member's tier is **`associate`** — the tier of the *personal* (card-backed) lane here (a Contractor is a card, not an invited identity). The *collective* lane mints a full **Partner** directly from the admin console, with no card and no introducer edge (ADR-0120).
- A `network_membership` edge exists at `tier='associate'`, introduced by Sam, and it **persists** across everything that follows.
- The card is `converted` and shows the new member's username.
- The **same card cannot be brought on board twice** — a converted card returns `409`.

## T32.13–T32.15: The Associate's face (ADR-0077 §5)

An Associate logs in with the member session token and gets a small, honest view: who brought them on board, and the projects they're on. `GET /v1/me/introducer` answers the first; the member-scoped project list answers the second (empty until they're added to a project).

```bash
curl -s "$REGISTRY_URL/v1/me/introducer" -H "Authorization: Bearer $MEMBER_TOKEN" | python3 -m json.tool
# → {"username":"sam","display_name":"Sam (Project Coordination)","since":"..."}
```

The member token works against **both** the registry and the gateway — the invited member is a first-class principal, verified against the collective's JWKS, with no Keycloak account at all.

## T32.16–T32.27: A 2-party project, and a share (FR5/FR7)

"Work from me" is just a **2-party project**. Sam creates one, adds the Associate as a `project.member`, and shares one of *his* agents into it — bounded. The share is a real `agent_acls` grant, mirrored by a `project_shares` row and recorded by an [ADR-0019](../architecture/adr/0019-acl-audit-snapshots-not-diffs.md) audit snapshot.

```bash
curl -s -X POST "$REGISTRY_URL/v1/projects" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" -d '{"slug":"summer-gala","display_name":"Summer gala"}'
curl -s -X POST "$REGISTRY_URL/v1/projects/summer-gala/members" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" -d '{"username":"dev","role_slug":"project.member"}'

# Share an OWNED agent with a project member (authority: caller owns the agent,
# subject is a project member). Sharing to a non-member is rejected 409.
curl -s -X POST "$REGISTRY_URL/v1/projects/summer-gala/shares" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"'"$AGENT_ID"'","member_username":"dev","level":"bounded"}'
```

The payoff: the Associate can now **exercise** the access — `GET /v1/agents/$AGENT_ID/access` with the member token resolves `allowed: true`. Before the share the same call was a 404 (a fresh agent is default-deny, and an Associate cannot see it); a card alone could never have granted it.

## T32.28–T32.34: Archive the project — shares lapse, the relationship survives

Closing the project is the terminal transition, and it does the FR77 work re-anchored: it **cascade-revokes exactly this project's shares** in one audited transaction, reporting the count.

```bash
curl -s -X POST "$REGISTRY_URL/v1/projects/summer-gala/archive" -H "Authorization: Bearer $SAM_TOKEN" \
  -d '{}' | python3 -m json.tool
# → {"status":"ok","revoked_shares":1}
```

After archive, the twin asserts the whole shape of the rule:

- the share's `agent_acls` row is **gone**, and so is its `project_shares` mirror;
- the Associate's access flips back to `allowed: false`;
- the audit trail recorded the close-revoke (the reason names the closed project);
- **but the durable associate edge is untouched** — `status='active'`, introduced by Sam.

That's the rule made concrete: *access rode on the work and died with it; the relationship rode on trust and survived.*

## T32.35–T32.36: Re-engagement is a new project

Because shares die with the project, picking the relationship back up is a *new* project with fresh grants — deliberately. Sam creates a second project, re-adds the Associate, shares the agent again, and access resolves `true` once more. No lingering grant carried over; nothing to forget to clean up.

## T32.37–T32.44: Explicit removal — the separate act on the relationship

This is the **headline** of the model. Removal is **not** a side effect of finishing work — it's its own deliberate act. Sam drops the edge, and the registry cascade-revokes everything *he* granted, in one audited transaction: the introducer's **live project shares** for this person, and the person's **memberships in the introducer's projects**.

```bash
# Read the durable edge id from Sam's Associate network list, then drop it.
EDGE_ID=$(curl -s "$REGISTRY_URL/v1/workspaces/sam/network" -H "Authorization: Bearer $SAM_TOKEN" \
  | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d["network"][0]["edge_id"])')
curl -s -X DELETE "$REGISTRY_URL/v1/network/$EDGE_ID" -H "Authorization: Bearer $SAM_TOKEN" | python3 -m json.tool
# → {"status":"ok","revoked_shares":1}
```

After removal the twin asserts:

- the live ACL is killed — the (now ex-)Associate's access resolves `false`;
- their membership in the introducer's re-engagement project is dropped;
- the edge is `status='removed'` and `GET /v1/me/introducer` now `404`s;
- **but the `partners` row is kept** — audit and attribution history outlive the relationship.

## T32.45–T32.49: Nominate Associate → Partner (FR63)

The nomination path is unchanged. Because approval also **dissolves the durable edge** — a promoted Partner is a peer now, not someone's Associate — the twin runs this on a *second* Associate (Sam brings another card on board), so the two terminal acts don't consume each other. Sam nominates them for full Partnership; a non-admin (Noor) cannot approve (`403`); Kai, the collective admin, approves, and the new Partner's workspace is provisioned. Nomination is a **collective** decision, never a single Partner's call. While still an Associate they cannot be given a collective-wide role (`403`); once promoted they can.

```bash
# (second Associate already brought on board the same way as T32.6–T32.8)
NOM=$(curl -s -X POST "$REGISTRY_URL/v1/workspaces/sam/nominations" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" -d '{"username":"alex","rationale":"ready to run their own workspace"}')
NOM_ID=$(echo "$NOM" | python3 -c 'import json,sys; print(json.load(sys.stdin)["nomination_id"])')
curl -s -X POST "$REGISTRY_URL/v1/nominations/$NOM_ID/approve" -H "Authorization: Bearer $KAI_TOKEN"
```

## From the CLI

```bash
collective card list
collective card add -name "Dev the Florist" -skills floristry,styling -contact dev@example.com -annotation "recommended"
collective card edit <card_id> -name "Dev the Florist" -skills floristry,styling,planting
collective invite create -card <card_id>          # bring the card on board → an Associate
collective invite accept -token <raw>             # the invitee; saves the member session token

collective project create -slug summer-gala -name "Summer gala"
collective project member add summer-gala dev -role project.member
collective project share add summer-gala -agent <agent_id> -member dev -level bounded
collective project share list summer-gala
# archive the project (CLI: project lifecycle) → its shares cascade-revoke automatically

collective network list                            # the durable Associate relationships
collective network annotate <edge_id> "great on tight timelines"
collective nomination create dev -rationale "ready"
collective nomination approve <nomination_id>      # collective admin only
collective network remove <edge_id>                # explicit removal → cascade-revoke
```

## In the web UI

Network page, Contacts tab with Bring on board, Edit and Archive.

![Network page, Contacts tab with Bring on board, Edit and Archive](images/contractor-network-network-contacts.png)

Network page, Associates tab.

![Network page, Associates tab](images/contractor-network-network-associates.png)

Project page with members, agents, per-member agent shares and tasks.

![Project page with members, agents, per-member agent shares and tasks](images/contractor-network-projshare.png)

Under **Network** (`/network`): the **Rolodex** holds your contact cards (add / edit / **Bring on board**), and **My Associates** lists the durable relationships — each row showing the projects they're on, the agents currently shared with them, **Nominate**, and **Remove** (with a confirm that spells out the cascade). **Sharing** an agent happens on the **project detail** page (`/projects/{slug}`), per member row. An invited Associate lands on their own read-only **face** (`/associate`): their projects, the agents shared with them, and who brought them on board. The standalone **Assignments** page is gone — see [The Web UI](./web-ui.md) §7a.

## What you learned

- **A card is a contact, not a user.** The rolodex (`contractor_cards`) carries profile material + a private note and **no identity or ACLs** — identity is minted only at bring-on-board.
- **Bring on board is one crossing.** It mints the `partners` row + member token + a **durable** `tier='associate'` edge, and converts the card. Finishing work never demotes anyone.
- **Access rides on the work.** A share is a project-scoped `agent_acls` grant (`project_shares` mirror); **archiving the project cascade-revokes exactly its shares**, audited — while the relationship edge survives.
- **Removal is separate and explicit.** Dropping the edge cascade-revokes the introducer's live shares and memberships and emits `associate.removed`; the `partners` row is kept for history.
- **The third noun is gone.** "Work from me" is a 2-party project (ADR-0073); "graduate" means only the [deepening ladder](./deepen-and-graduate.md) now.

## What's NOT here yet

- **FR78 outbound channel.** A card's "contact" action is `mailto` today; routing it through the Partner's integrations ([ADR-0070](../architecture/adr/0070-partner-level-integration-creds-and-binding-ownership.md)) is later.
- **Inline share-on-create.** Creating a 2-party project with an Associate doesn't yet prompt for agent shares in the same step — you add the member, then share.
