# Tutorial 65 — Internal collective marketplace: browse + install

**E2E:** `tests/e2e/65-skill-marketplace.sh`
**ADR:** [0147](../architecture/adr/0147-internal-marketplace-copy-on-approve.md), builds on [0133](../architecture/adr/0133-skills-ide-medallion-grades-and-marketplace.md) §4, [0062](../architecture/adr/0062-collective-plugin-model-skills-and-ynh-integration.md), [0109](../architecture/adr/0109-agent-ownership-transfer-by-nomination.md), [0145](../architecture/adr/0145-security-shield-scanner-adapters.md)
**PRD:** FR-TBD

---

## What this covers

The v1 marketplace named in ADR-0133 §4: a Partner can opt a skill into the
collective's internal marketplace, another Partner can browse and request an
install, and the source owner approves before anything happens. Approving
**copies** the skill into the requester's own workspace — never a live
reference, never an ownership transfer. The source owner keeps their skill;
the copy is independently owned from the moment it lands.

---

## Listing a skill

Skills list with marketplace, install requests, import and new skill buttons.

![Skills list with marketplace, install requests, import and new skill buttons](images/skill-marketplace-skills.png)

From the skills list page, a **List in marketplace** button flips
`skills.listed_at`. Listing is reversible (**Unlist**) at any time — a
withdrawn listing doesn't affect requests already pending, which the owner
can still decide.

```
POST /v1/skills/{id}/listing
DELETE /v1/skills/{id}/listing
```

## Browsing

Marketplace listing shared skills with grade, shield and capability warnings.

![Marketplace listing shared skills with grade, shield and capability warnings](images/skill-marketplace-market.png)

`GET /v1/workspaces/{slug}/marketplace/skills` returns every listed skill in
the collective **except** the caller's own workspace's skills, each with:

- the owner's username + workspace
- the derived Medallion grade (live, same lookup the editor's chip uses)
- the latest security shield status (`queued`/`running`/`clean`/`flagged`/`inconclusive`, or none)
- a **permission card** — plain-English bullets derived from the skill's
  `allowed-tools` frontmatter (e.g. "use the Bash tool"), its body (shell or
  code blocks, network calls), its shield status and its import provenance

## Requesting an install

The requester picks one of their own plugins as the destination and requests
an install:

```
POST /v1/marketplace/skills/{id}/install-requests
{"dest_plugin_id": "<their own plugin id>"}
```

Only one **pending** request may exist per (source skill, destination plugin)
pair — re-requesting while one is already pending returns `409`.

## Approval — the copy step

Install requests page.

![Install requests page](images/skill-marketplace-requests.png)

Only the source skill's owner (`skill:write` on its workspace, the same gate
that edits it) may approve or decline
(`POST /v1/install-requests/{id}/approve|decline`). Approval:

1. Decrypts the source body under the **source** workspace's AES-256-GCM key.
2. Re-encrypts it under the **destination** workspace's key.
3. Inserts a new, independently-owned `skills` row.
4. Links it into the requester's chosen plugin.
5. Stamps `imported_from_skill_id` + `imported_grade` (a one-time "as of
   import" snapshot, display-only — the copy re-earns its own live grade from
   here on; it is never a live link back to the source).

Declining leaves nothing installed; the request's terminal state records the
outcome either way.

## What this deliberately does not do

- **No live sync.** If the source skill improves after a copy is installed,
  the copy does not follow. Update-tracking for externally-sourced skills is
  #407 (S8b) — whether internal-marketplace copies ever get a similar
  update-notify path is an open question, not yet decided.
- **No self-service install.** Every install is owner-approved — considered
  and rejected in favor of consistency with every other cross-Partner grant
  in the platform (agent nomination, review threads, consultancy intent).
