# ADR-0121: Invited members get a real Keycloak login at activation (both tiers)

**Status:** Accepted
**Implementation:** Implemented with this ADR — branch `fix/activation-keycloak-login`; migration `20260621194318_invitation_email`; realm changes in `infra/keycloak/realm-*.json` + the prod template.
**Date:** 2026-06-21
**Amends:** ADR-0120 (replaces the member-session activation mechanism for the Partner lane), ADR-0077 (the Associate bring-on-board lane now also mints a real login), ADR-0069 (self-named activation now also sets a password)
**Supersedes:** ADR-0045 **in part** — the member-session token (gateway-signed, no refresh) is retired as the *human onboarding* credential; the token type and middleware verification remain for any non-human use.
**Relates:** ADR-0104 (realm-per-collective), ADR-0088 (`collective.admin`), ADR-0095 (template copy-on-create), ADR-0099 (standing by absence of an edge), ADR-0125/0126 (least-privilege operator roles — the provisioner client is the same instinct)

## Context

ADR-0120 shipped the collective-direct Partner invite (v0.5.12). Dogfooding it
immediately exposed that the **activation mechanism itself was broken for every
invited member**, both the new Partner lane and the pre-existing Associate lane:

1. **No login is ever created.** Activation minted a **member-session token**
   (ADR-0045): a gateway-signed JWT, 12-hour default, **no refresh path and no
   Keycloak user**. The web turned it into a session and the member appeared
   "logged in" — once.
2. **Logging out = locked out.** A full login goes through Keycloak/OIDC. With no
   Keycloak identity, the moment the session ended (logout, or the 12-hour token
   expired) the member hit `/login`, bounced to Keycloak, which had **no account
   for them**. Permanently stranded. This directly contradicts ADR-0077, which
   calls an Associate a *"durable, person-level relationship."*
3. **Wrong home.** The web equated "member session" with "Associate" and routed
   every activated member to `/associate` — so a directly-invited **Partner**
   landed on the read-only Associate face.

The member-session model only ever suited a genuinely ephemeral actor. Neither a
durable Associate nor a Partner is ephemeral. The fix is not to patch the routing
— it is to give every onboarded human a **real Keycloak identity**.

## Decision

**Activation creates a real Keycloak login for both tiers. The member-session
token is retired from the human onboarding path.** The only thing that differs by
tier is the platform rows written (Associate → introducer edge; Partner → own
workspace); the auth mechanism is identical.

### 1. The gateway creates the Keycloak user at accept

The gateway is the identity boundary, so it owns this. It holds a **realm-scoped
service-account client** (`collective-provisioner`) whose only power is
`realm-management:manage-users` on that collective's realm — **not** master
admin, **not** a human password. One client per realm (realm == collective); the
secret is shared across an installation's realms and delivered out-of-band (env
in dev, SSM in prod), never in git.

Accept flow (anonymous — the invite token is the credential):
1. **Describe** (read-only peek) the invitation → tier + invitee email + realm.
2. **Create** the Keycloak user (username + email + password, enabled) → the new
   user id is the token **`sub`**.
3. **Accept** at the registry with `partner_id = sub` → provision the tier's rows.
4. On registry failure, **delete** the Keycloak user (never leave a login the
   platform rejects).

No member token is minted. The invitee then signs in via normal OIDC.

### 2. No per-user identity attributes — the realm carries them

The old model needed three per-user Keycloak attributes (`partner_id`,
`partner_role`, `collective_id`), written via the admin API (the Keycloak-24
`unmanagedAttributePolicy` trap). Two observations remove that entirely:

- **`collective_id`** is realm-invariant → it becomes a **hardcoded realm-constant
  claim mapper** (every token from realm `cN` carries `collective_id=cN`). No
  per-user attribute; correct for new and existing users alike.
- **`partner_id`** already falls back to the token `sub` in `libs/auth`. Setting
  `partners.id = sub` means a newly-created user needs **no `partner_id`
  attribute**. (`partner_role` is consumed by no authorization path — authz is
  DB-driven via `role_assignments` — so it is irrelevant.)

So an invited member is created with **zero custom attributes**. Existing seeded
users keep their attribute mappers and are unaffected.

### 3. Who supplies what

- **Email**: the **admin** supplies it at invite time (Partner lane) or it comes
  from the **card's contact** (Associate lane). Keycloak requires an email; a
  card without a contact email cannot be brought on board.
- **Username + password + display name**: the **invitee** sets these at
  activation (ADR-0069's self-naming, now including a password).
- After activation the invitee is sent to **`/login`** and signs in once — a real
  OIDC session with refresh. Tier-aware home routing keys off the member's actual
  standing (introducer edge present ⇒ Associate ⇒ `/associate`; absent ⇒ Partner
  ⇒ dashboard), not a session flag.

## Surfaces

- **Migration** `20260621194318_invitation_email` — `invitations.invitee_email`.
- **Realm** (`infra/keycloak/realm-c0.json`, `realm-c1.json`, prod template):
  `collective_id` mapper → `oidc-hardcoded-claim-mapper`; new
  `collective-provisioner` confidential client (`manage-users`, `fullScopeAllowed`
  so the role reaches the token). **Existing realms are migrated via the admin
  API, not re-import (import is boot-only).**
- **Gateway**: `keycloak.go` (provisioner client: token / createUser / deleteUser
  / name-sanitize); `invitations.go` accept rewritten (describe → create → accept
  → rollback; no member token); `COLLECTIVE_PROVISIONER_SECRET` env.
- **Registry**: `CreateCollectiveInvitation`/`CreateInvitation` carry email;
  `DescribeInvitation` (anonymous peek); `AcceptInvitation` takes the supplied
  `partner_id`; `/v1/invitations/describe` route + public-path allowlist.
- **Web**: activation form gains password + confirm; `handlePublicActivate` →
  `/login` (no session); admin invite form gains email; home routing via
  `isAssociate` probe, not `IsMember`.
- **CLI**: `invite accept` takes `-username/-password`, saves no token.
- **Events**: `membership.invite_accepted` unchanged (Partner lane carries no
  `edge_id`).

## Consequences

- **The lockout is gone.** Both tiers get a durable login; logout→login works
  forever. Proven by e2e chapter 55 (login via password grant after activation)
  and a manual browser round-trip.
- **Least privilege.** The one new credential is a realm-scoped, users-only
  service account — the narrowest thing that can create a user. No service holds
  master admin.
- **Simpler identity.** Invited members carry no custom Keycloak attributes; the
  `unmanagedAttributePolicy` trap is designed out.
- **Self-service preserved, invite-gated.** Keycloak self-registration stays off
  (ADR-0068); account creation is gated by the single-use invite + the gateway.
- **`partner_id`/`partner_role` attributes** remain only on pre-existing seeded
  users; new users rely on the `sub` + the hardcoded `collective_id` mapper.

## Open threads

1. **Members created without a login** must be removed and re-invited.
2. **Smoother post-activation** (auto-login instead of one explicit sign-in) is a
   later UX nicety; the explicit login is the robust, real-OIDC path.

## References

- The break: member-session activation (ADR-0045) + `handlePublicActivate`.
- The fix: `services/gateway/keycloak.go`, `services/gateway/invitations.go`,
  `services/registry/invitations*.go`, `infra/keycloak/realm-*.json`.
- e2e `tests/e2e/55-partner-invite.sh`; ADR-0120, ADR-0077, ADR-0069, ADR-0045.
