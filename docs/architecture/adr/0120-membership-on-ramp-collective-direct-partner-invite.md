# ADR-0120: The membership on-ramp — a collective-direct Partner invite, reconciling ADR-0069 and ADR-0077

**Status:** Accepted — **amended by ADR-0121** (the activation mechanism changes: invited members get a real Keycloak login instead of a member-session token; the on-ramp lanes and the no-introducer-edge rule below stand).
**Implementation:** Implemented (#280, v0.5.12) — activation mechanism superseded by ADR-0121.
**Date:** 2026-06-20
**Supersedes:** ADR-0069 **in part** — the card-less `tier='contractor'` invite *shape* is retired (a Contractor is a card, never invited). ADR-0069's keeper — **invitee self-named activation** — is retained and now applies to the Partner lane too.
**Amends:** ADR-0077 — adds the collective-direct **Partner** on-ramp alongside the personal Associate-from-card on-ramp; states explicitly that a collective invite creates **no** introducer edge.
**Relates:** ADR-0088 (`collective.admin` at collective scope), ADR-0095 (template agents copy-on-create), ADR-0099 (relationship-scoped visibility — stays coherent), ADR-0045/0048 (member identity & accept contract), ADR-0017 (one workspace per Partner), ADR-0063/FR63 (nomination provisioning, the reuse target)

## Context

`/admin/invite` → **Create invitation** is broken. It posts `{"tier":"contractor"}` with no
`card_id` (`services/web/handlers_admin.go:335`); the registry rejects it —
*"a card id is required to bring someone on board"* (`services/registry/invitations_logic.go:49`).

The break is not a typo — it is an **unreconciled ADR collision**:

- **ADR-0069** specified a *lighter* invite: card-less, carrying only a tier (`contractor` or
  `associate`), with the invitee self-naming at activation.
- **ADR-0077** then redefined a **Contractor as a card** — a personal rolodex entry, never an
  invited identity — and made every invitation **card-backed and associate-only**. Migration
  `20260604163748` narrowed `invitations.tier` to `CHECK (tier IN ('associate'))` and the store
  hard-codes `tier='associate'`.

The admin page still implements ADR-0069's contractor invite against ADR-0077's registry.
Neither decision was swept across all surfaces, so the contradiction sat latent until the
direct-invite use case — *an admin wants to invite a full Partner directly* — hit it.

That use case has no home in the current model. ADR-0077's only on-ramp is the **personal**
one: a Partner brings one of *their* cards on board, minting an Associate **introduced by that
Partner**. Forcing an admin's collective-level act through that pipe (create a card in the
admin's own workspace, then onboard it) would manufacture a **spurious introducer edge** — the
admin would "personally vouch for" every member they invite, and ADR-0099 would fold those
members into the admin's visibility bubble. The act's *scope* is wrong for the *shape*.

## Decision

**The scope of the act determines its shape.** A personal act hangs off a workspace and
creates a relationship edge; a collective act hangs off the collective and creates none.

The membership on-ramp has three lanes — one canonical statement, the code must match it:

| Lane | Who initiates | Mechanism | Edge? | Workspace? |
|---|---|---|---|---|
| **Contractor** | a Partner | a **card** in their rolodex (FR6/FR8) — never invited, no identity, no ACLs | — | — |
| **Associate** | a Partner | brings one of *their* cards on board from **Network** → mints an Associate | **yes** — `network_membership`, introducer = that Partner | uses the introducer's |
| **Partner** | a collective **admin** | a **collective-direct invite** — card-less, workspace-less at invite time | **no** — unattached, not personally vouched-for | provisioned *at acceptance* |

Contractor and Associate are **unchanged** (ADR-0077). This ADR adds the Partner lane.

### 1. `/admin/invite` is Partner-only

The admin page invites **Partners** and offers no associate/contractor option.
Associate-from-card stays exclusively on the **Network** page (the personal act stays personal).

### 2. Partner invites use a new collective-scoped, admin-gated endpoint

A Partner invite is a **collective-level** act, so it does **not** hang off any workspace. New
endpoints under the existing admin-gated namespace (consistent with `/v1/admin/members`,
`/v1/admin/channels`, `/v1/admin/audit`), gated on `collective:admin` at **collective** scope
(the ADR-0088 `adminGate`, *not* `network:invite`):

- `POST   /v1/admin/invitations` — create a Partner invite (token returned once)
- `GET    /v1/admin/invitations` — list this collective's Partner invites (status feed)
- `POST   /v1/admin/invitations/{id}/revoke`

Create takes an optional `{ttl_hours?}` and mints an invitation with `tier='partner'`,
`workspace_id=NULL`, `card_id=NULL`, `inviter=caller`; it returns the raw token once (the same
shape as the workspace invite). **No card lookup, no `validateBringOnBoard`.** Because the
invite is anchored to the collective, there is no card to convert and no introducer to attribute
— which is *why* this lane creates no edge. (`onboarding_context` is **dropped** from this lane:
it contextualises an introducer relationship, which a collective invite has none of.)

The admin console (`/admin`) lists these invites with their status and a per-invite **revoke**
on the Members tab, alongside the dedicated **Invite a Partner** page.

### 3. Acceptance provisions a full Partner — workspace, owner, **and templates**

`POST /v1/invitations/accept` (anonymous; the token is the credential; self-named per ADR-0069)
branches on the invitation's `tier`:

- **`partner`**: mint the `partners` row + `collective.member` role (existing path), **then
  provision their own workspace + `workspace.owner`** mirroring nomination-approve
  (`nominations_store.go:124-138`), **then copy the current template agent set** via
  `copyTemplatesInto` (ADR-0095). **No** introducer lookup, **no** `network_membership` edge,
  **no** card convert. The end-state is byte-identical to
  *invite → associate → nominate → partner*, minus the intermediate associate edge — so a
  directly-invited Partner is indistinguishable from a graduated one. *(The template copy is a
  hard invariant, not an optimization: every other partner-birth path seeds templates; omitting
  it here would birth a Partner with no agents.)*
- **`associate`**: unchanged.

### 4. No introducer edge keeps ADR-0099 coherent — by construction

ADR-0099 computes standing by **absence**: a member with no live `tier='associate'` edge falls
through to `ELSE 'partner'` (`visibility_store.go:62`), and partner↔partner is visible
collective-wide. A directly-invited Partner therefore reads as a **Partner everywhere with zero
new code** — the visibility model is already closed under this lane. This is the load-bearing
reason the "no edge" decision is safe, not merely tolerable.

## Surfaces

Everything the model touches — so the next person can verify code matches intent and this
doesn't land half-implemented like its predecessors.

**Migration** (goose; additive; up **and** down — never the baseline):
- `invitations.tier`: extend the live `CHECK (tier IN ('associate'))` →
  `CHECK (tier IN ('associate','partner'))`. *(The constraint is already `associate`-only after
  migration `20260604163748`; `'contractor'` is gone — do not re-add it.)*
- `invitations.workspace_id`: `DROP NOT NULL` (a collective invite has no originating
  workspace). `card_id` is already nullable.

**Registry** (`services/registry`):
- `invitations.go` — workspace-scoped associate endpoints **unchanged**.
- `collective_invitations.go` — new `POST/GET /v1/admin/invitations` +
  `POST /v1/admin/invitations/{id}/revoke` handlers, gated by `adminGate`; registered in `main.go`.
- `invitations_store.go` — `CreateCollectiveInvitation` (`tier='partner'`, `workspace_id NULL`),
  `ListCollectiveInvitations` (`WHERE collective_id=$1 AND tier='partner'`); reuse
  `RevokeInvitation` (already collective+id scoped); `AcceptInvitation` gains the tier branch
  (§3). **Scan note:** `workspace_id` (and `card_id`) read into `*string` now that they can be
  NULL — a non-pointer scan would error on a Partner invite. `inviter_partner_id` is selected
  too, to attribute the new `workspace.owner` grant.
- `invitations_logic.go` — `tierPartner` constant.
- stale-comment sweep: `invitations_store.go` (the `invitationView` doc + `CreateInvitation`'s
  "always associate" note now scope themselves to the workspace lane).

**Web** (`services/web`):
- `handleAdminInvite` (`handlers_admin.go`) — POST to `/v1/admin/invitations`; surface
  `InviteJoinURL = publicBaseFor(r)+"/public?invite="+token`; map 403 → "needs Collective Admin".
- `handleAdminInviteRevoke` + `POST /admin/invitations/{id}/revoke` route; `renderAdmin` fetches
  `GET /v1/admin/invitations` into `PartnerInvites`; `adminFlash` gains the revoke codes.
- `admin_invite.html` — rewritten as a **Partner** invite; `admin.html` Members tab gains the
  pending-invites table + revoke. All contractor / entry-tier / card-less language removed.

**Tables:** `invitations` (constraint + nullability), `partners`, `workspaces`,
`role_assignments`, `agents` (template copies). **No** `network_membership` write on this lane.

**Events:** `membership.invite_accepted` carries `tier='partner'` and no `edge_id` — notifier /
meter projections must tolerate the absent edge.

**Sweep follow-through (PR body):** CLI, `docs/feature-reference`, and the e2e twins
(`tests/e2e/NN`) that describe the old contractor invite — updated, or named explicitly as
tracked follow-ups. No silent contradictions.

## Consequences

- **The collision is closed.** One ADR now states the canonical on-ramp; ADR-0069 and ADR-0077
  get Status-line pointers here.
- **The direct-invite need ships:** an admin invites a Partner in one click; the Partner lands
  with their own workspace and template agents, ready to publish.
- **Two on-ramps, two shapes, no overlap:** personal (Network, edge) vs collective (admin, no
  edge). The dangerous middle — admin acting *through* a personal card — is designed out.
- **ADR-0099 untouched.** No schema or query change to visibility; correctness rides on the
  existing "absence ⇒ partner" rule.
- **`invitee_username`/`invitee_display_name`** on the invitation row remain vestigial (ADR-0069);
  still not dropped.

## Open threads

1. **Resend / regenerate a link** — a revoked or expired invite must be re-created from scratch
   (the raw token is shown once and never stored); no "resend" affordance (parked).
2. **Revoking a Partner** post-acceptance is the existing removal/withdrawal path, unchanged here.

## References

- The break: `services/web/handlers_admin.go:335`, `services/registry/invitations_logic.go:49`
- The reuse: `services/registry/nominations_store.go:124-145` (provision workspace + owner +
  templates), `services/registry/visibility_store.go:49-65` (standing-by-absence)
- ADR-0045, ADR-0048, ADR-0069, ADR-0077, ADR-0088, ADR-0095, ADR-0099; FR58, FR63, FR72
