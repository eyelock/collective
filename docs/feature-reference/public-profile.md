# Tutorial 42: Profile Visibility + Public Showcase (FR69, FR71)

A Partner controls who can see them, and the collective controls what the outside world sees.
This chapter covers profile visibility (FR69) and the unauthenticated public capability showcase
(FR71), introduced in [ADR-0068](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0068-profile-visibility-and-public-showcase.md).

The automated twin is [`tests/e2e/42-public-profile.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/42-public-profile.sh).

## Profile visibility (FR69)

My profile tabs: Profile, API tokens, Data and Privacy, Integration identities, Concierge.

![My profile tabs: Profile, API tokens, Data and Privacy, Integration identities, Concierge](images/public-profile-profile-profile.png)

Every Partner has a `profile_visibility` setting, independent of their agent access policies:

| Value | Who can see the profile |
|-------|-------------------------|
| `public` | Anyone — including unauthenticated visitors on the public page |
| `collective` (default) | Any authenticated member of the collective |
| `private` | Only the Partner themselves (and collective admins) |

It is orthogonal to agent ACLs: you can be `private` and still own open agents, or `public` while
your agents stay restricted. You set it on your **Profile** page, or via:

```
PATCH /v1/partners/{username}   { "profile_visibility": "public" }
```

Allowed for the target Partner (self) or a collective admin. The members list honours it:

```
GET /v1/members
```

returns every `public`/`collective` Partner, but hides `private` Partners from everyone except
themselves and admins.

A `public` profile also lists that member's [published agents](./ynh-export.md) to people who are
not signed in. With any other value, only signed-in members see them.

## The public showcase (FR71)

Public showcase page of the collective.

![Public showcase page of the collective](images/public-profile-public.png)

The collective's one deliberately-public surface is served, unauthenticated, at:

```
GET /v1/public/collective?collective_id=c0
```

and rendered by the web app at `/public`. It returns the collective `name`, its `public_tagline`,
and a list of agents — each with its `owner_username` for attribution.

An agent appears on the showcase only when **both** are true:

1. its **owner** has `profile_visibility = 'public'`, and
2. the **agent** has an `open` ACL (`subject = open`, `level != denied`).

This means the page can only ever reveal capability a Partner has opted into. It never leaks the
membership roster: a non-public Partner contributes nothing, and a public Partner's non-open agents
are excluded. There is no separate "enable public profile" switch — setting your profile to
`public` is the control.

> Becoming a member from the public page is **out of scope** — entry to the collective is
> Partner-mediated through invitations (FR72). The public page is a showcase, not a sign-up funnel.

## Setup

```bash
source tests/e2e/lib.sh   # from the repository root; defines acquire_token
KAI_TOKEN=$(acquire_token kai)
SAM_TOKEN=$(acquire_token sam)
NOOR_TOKEN=$(acquire_token noor)
```

## Walkthrough

### The showcase is reachable without a token

**Expected (T42.1):** `GET /v1/public/collective?collective_id=c0` returns `200` with
`name = "Collective Zero"` — no `Authorization` header required.

### A public Partner's open agent appears

Kai creates an open agent and sets her profile to `public`:

```bash
# create an agent in kai's workspace, then:
PUT  /v1/agents/{id}/acls   { "acls": [ { "subject": "open", "level": "full" } ] }
PATCH /v1/partners/kai      { "profile_visibility": "public" }
```

**Expected (T42.2–T42.5):** the agent is created; Kai's PATCH returns `status: ok`; the agent now
appears in the showcase's `agents` array, carrying `owner_username = "kai"`.

### Visibility is the exposure lever

Flip Kai back to `collective`:

**Expected (T42.6):** the agent disappears from the showcase — a non-public owner exposes nothing.

### Only open agents show

Make Kai `public` again but deny the agent's open ACL:

**Expected (T42.7):** the agent stays off the showcase — a public Partner's non-open agents are
excluded.

### Private profiles are hidden from peers, not from self

Noor sets `profile_visibility = private`:

**Expected (T42.8):** `GET /v1/members` as Sam does **not** list Noor.
**Expected (T42.9):** `GET /v1/members` as Noor **does** list Noor — you can always see yourself.

## What this proves

- Visibility (FR69) is a first-class, three-state control independent of ACLs.
- The public showcase (FR71) is safe by construction: capability in, roster never out.
- One control governs both surfaces — there is no hidden collective-level toggle.
