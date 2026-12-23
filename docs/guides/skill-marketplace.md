<!-- audience: user -->
# Browsing and installing skills from the marketplace

Your collective's internal marketplace lets any member share a skill they've authored, and lets everyone else browse and adopt what's on offer — without giving up ownership either way. This guide covers both sides: listing your own skill, and installing someone else's.

---

## Listing your skill

From your skill's page, click **List in marketplace**. That's it — the skill now shows up in every other member's browse view. Click **Unlist** any time to pull it back; unlisting doesn't cancel install requests already pending, which you still get to decide on individually.

![The Skills list with the Marketplace column showing List in marketplace and Listed — unlist buttons](images/skill-marketplace-skills-list.png)

## Browsing

Open the collective's **Marketplace** page to see every skill your fellow members have listed (not your own — you already have those). Each entry shows:

- who owns it, and which workspace it lives in
- its current Medallion grade (🥉/🥈/🥇 or Ungraded — see [Grading a skill](/guides/skills-ide.md))
- its security shield status
- a plain-English **permission card** — what the skill is allowed to do (e.g. "uses the Bash tool"), so you know what you're adopting before you ask for it

![The Marketplace table listing each skill with its owner, grade, shield status, what it can do and a Request install button](images/skill-marketplace-browse.png)

> **Note:** the permission card currently reflects the skill's declared tool access, not everything bundled inside it (scripts, reference files) — treat an unscanned or flagged skill's stated capabilities as a floor, not a ceiling, until its shield says clean.

## Requesting an install

Pick a skill, choose which of your own plugins to install it into, and click **Request install**. The source owner is notified and has to approve before anything happens — you can't self-serve someone else's skill in. Only one pending request is allowed per skill-and-destination pair at a time.

## What approval actually does

When the owner approves, the platform **copies** the skill body into your workspace as an independently-owned skill — it is never a live link back to theirs. If they later improve their version, your copy doesn't change; if you improve yours, theirs doesn't either. Declining an install request leaves nothing installed on your side.

![The Install requests page with one pending request and Approve and Decline buttons](images/skill-marketplace-approve.png)

---

## Going deeper

The [Internal collective marketplace](/feature-reference/skill-marketplace.md) feature-reference chapter covers the API surface (`POST /v1/skills/{id}/list`, `POST /v1/marketplace/skills/{id}/install-requests`) if you're scripting this.
