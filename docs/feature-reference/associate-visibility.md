# Relationship-Scoped Associate Visibility

> **Executable twin:** [`tests/e2e/52-associate-visibility.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/52-associate-visibility.sh)
> **Decision:** [ADR-0099](../architecture/adr/0099-relationship-scoped-associate-visibility.md)

An Associate is vouched-for help, not a member-lite. ADR-0077 made the
relationship durable and introducer-owned; this chapter shows the visibility
rule that follows from it — who can see, reach, and pull in an Associate, and
what happens when the work ends.

Network page, Associates tab.

![Network page, Associates tab](images/associate-visibility-network-associates.png)

## The rule

Directory of partners, associates and agents with filter tabs.

![Directory of partners, associates and agents with filter tabs](images/associate-visibility-directory.png)

One rule, applied symmetrically:

> Member **A** sees Associate **B** iff **A introduced B**, **A and B share an
> ACTIVE project**, or **A and B are associates of the same introducer** (one
> Partner Bubble).

Otherwise B does not exist for A: no `/v1/members` row, no directory entry, no
person page, nothing to open. The same rule governs what the Associate sees
looking out — their introducer, the partners on their active projects, their
bubble-mates, and the agents shared with them. Partners see each other
collective-wide, as before.

## Walking it

**The crossing.** Sam brings a contact on board exactly as in the
[contractor network chapter](./contractor-network.md): card → invite →
self-named activation. Hana is now his Associate, with a member session token.

**Visibility off by default.** Sam sees Hana in `/v1/members` (the introducer's
view is durable). Noor — a Partner with no edge and no shared work — does not:
Hana is absent from her member list, her directory, her pickers. Hana's own
view is the mirror image: Sam yes, Noor no. And her `/v1/agents` is empty —
the collective's catalogue (including collective-owned agents) stays invisible
until something is shared *with her*.

**The Partner Bubble.** Two associates introduced by the same partner can see
and contact each other from day one — no shared project required; they're the
same trust circle. The bubble has walls: associates of *different* introducers
stay invisible to each other even as co-members of one N-party project
(rosters render them; contact is partner-mediated).

**Containers are Partner-minted.** Hana cannot create a project (403) — she is
pulled into projects by her introducer, never the other way round. And only
Sam can add her to a project — Noor attempting the same add gets 403: *another
partner's route to an Associate is an introduction, not a member-add.*

**Forums: no surface, but participation.** Hana's member token gets 403 on the
forum surface — no browsing, no starting discussions. But Sam can give her the
**quick intro**: he @mentions her in a discussion ("Hana could do this much
better than me") and that one thread opens to her — she reads it, replies, and
it shows in her participating list, reached via her notifications. The draw-in
is introducer-only: Noor's mention of Hana silently resolves to nothing (her
thread stays a 404 to Hana), and the mention picker only offers mentions that
can land. Cross-bubble quick intros may later arrive with introducer approval.

**Initiation follows visibility.** Noor cannot open a consultancy (or a review
thread) with a member outside her visibility set — the gateway's initiation
guard rejects it. Responding inside an existing live context is untouched:
turns stay party-guarded as before.

**A shared active project flips it on — both directions.** Sam's project pulls
Noor and Hana into shared ongoing work. Now Noor sees Hana, Hana sees Noor
("I'm working with you, I can ask you stuff"), and a share minted for Hana
makes exactly that one agent appear in her `/v1/agents`.

**Grants are personal.** An agent with an `open` ACL admits any Partner — but
not Hana. An Associate is admitted only by grants minted *for them* (the
project-share mechanism); blanket subjects never apply. To her, an agent she has
neither a share of nor a grant for is a 404 by id too, and a shared one can be
asked but not read: its prompt and runtime address stay with those who can edit it.

**Lapse freezes, it does not erase.** Archiving the project ends the
visibility, the share, and the reach — both directions — exactly as shares
have always died with the project. But history is not rewritten:
`/v1/members/names` (the names-only read the web's resolver uses) still
resolves the lapsed counterparty, so old turns keep naming real people.
Re-engagement is a new project via the introducer — the same deliberate
friction as share re-grants.

**Removal hides for good.** When Sam removes the edge, Hana becomes a *former*
member: hidden from every list, even Sam's. The partners row is kept for
audit/attribution, and names still resolve in history. (Graduation is the
other way out — a nominated-and-approved Associate becomes a full Partner and
is visible collective-wide; the registry tells these apart even though both
end with a removed edge.)

## Where it is enforced

Hiding rows in a template would make Associates *hidden*, not *private* — so
the boundary lives server-side:

| Seam | What changed |
|---|---|
| Registry `GET /v1/members` | caller-scoped per the rule; `former` hidden from non-admin reads |
| Registry `GET /v1/members/names` | NEW — names-only over the caller's historical counterparties |
| Registry `GET /v1/agents` + access checks | Associates see/reach only agents shared to them on active projects |
| Registry project create / member add | Partner-only; Associate member-adds are introducer-only |
| Gateway review-open / consultancy-propose | initiation party guard via `GET /v1/internal/members/{viewer}/visible/{target}` |
| Gateway forums | surface is `partnerOnly`; discussion reads/replies admit drawn-in participants (`partnerOrParticipant` + `discussion_participants`) |
| Web | renders what it is given; member sessions redirect off Partner-only pages |
