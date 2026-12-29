<!-- audience: user -->
# Offboarding a member

This guide covers taking a member out of your collective from the web UI — pausing their access when they leave, and permanently removing them when the law requires it.

You'll need `collective:admin` on the collective to do any of this.

The only active platform model admin can be neither deactivated nor purged until someone else holds the role.

---

## Deactivate — the everyday case

Deactivating a member is **soft and reversible**. Use it whenever someone leaves, takes a leave of absence, or you need to pause their access.

From **Admin console → Members**, find the member's row, click **Deactivate**, choose a reason and click **Confirm deactivate**.

![A member row expanded after clicking Deactivate, with the reason picker, optional note and Confirm deactivate button](images/member-offboarding-deactivate.png)

![The admin Members table: active rows with a Deactivate button and one muted row marked deactivated with Reactivate and Remove buttons](images/member-offboarding-members.png)

### What stops

Access stops as soon as you deactivate them, including in a browser or command line where they are already signed in. Anything already on its way at that moment can still arrive.

- They cannot sign in, and everything they try with an existing session is refused. That covers reading, posting, approving requests to their agents and managing their stores, as well as any admin rights.
- Their personal access tokens and their calendar feed address stop working.
- Nothing is sent to their own email or Slack notification channels. Their notifications are still recorded.
- Email replies from their proven address are refused.
- Their personal integrations are not used: incoming webhooks are refused, nothing is sent out through them, their calendar is not fetched and their own model key is not used.
- A store that reads from S3 or GitHub with their own credentials cannot be read or written by anyone. Exporting or installing a skill bundle that includes files from such a store fails as a whole, even when the skill belongs to someone else.
- Approvals waiting on them are stopped, and the people who asked are notified. Invitations they sent that are still pending are revoked, and a pending nomination of them for full membership is declined.
- Their agents that need approval take no new requests. The person asking is told that the agent is not taking requests at the moment. A mention in a forum gets that as a reply in the thread.
- They disappear from the member directory and from anyone building a new ACL rule or invite.

Integrations and stores that use the collective's own credentials carry on as before.

### What carries on

- **Nothing they made is deleted.** Their past questions, reviews, tickets and forum posts stay where they were, and their name still shows on that history, marked as belonging to a deactivated member.
- **Their agents keep answering** under the ACLs already set, except those that need their approval.
- **Skill evaluations they enrolled keep running**, without their own model key.
- **Comments that arrive through a collective-owned integration** under a handle they proved are still recorded as theirs, until you release the handle.
- A page they still have open may notice that something changed, but cannot load anything.
- Admins still see them in the Members table, with the muted badge.

Deactivating someone does not hand their agents to anyone else. Changing an agent's owner is a separate step.

### Release a handle so that a colleague can use it

A handle a member has proven (their id in Slack, GitHub or Jira, or an email address) stays theirs while they are deactivated, so nobody else can prove it. This matters when, for example, a shared address or account passes to a colleague.

In the **Admin console**, under **Members**, find **Handles held by deactivated members** and click **Release** beside the handle. The colleague then links it on their own profile and proves it.

- Messages already credited to the member who left stay theirs. Only new ones go to the colleague.
- Handles proven through the member's own integrations are not listed and cannot be released.
- If you reactivate the member later, their link shows as not proven.

From the command line: `collective member handles`, then `collective member release-handle <id>`.

### Reconnect a forum or ticket that used their connection

A forum or ticket connected to Slack, GitHub or email through the member's personal integration keeps working in Collective, but its link to the outside service pauses in both directions. On the forum's **Spines** tab and on the ticket, the connection is marked **Paused: its owner is deactivated**. A collective admin also sees **Connect a collective-owned credential to replace it** under it.

To replace it with a connection the collective owns:

1. In the **Admin console**, open **Spines → Credentials** and check there is a collective credential for that service. If not, add one with **Add credential**.
2. Open the forum and select its **Spines** tab, or open the ticket and find its **Spines** panel.
3. Under **Credential**, choose the collective credential, then fill in **Channel / container**.
4. Click **Add binding**. It replaces the paused connection of the same type.

Messages written while the link was paused are not sent later. A discussion that already had its own Slack or GitHub thread stays paused; new discussions use the new connection. A replaced ticket connection points at what you entered, not at the issue it was linked to before.

You can only do this for a forum or ticket you can open. A ticket you have no access to, such as one in the member's own workspace, stays paused until you reactivate them.

### Reactivate

Click **Reactivate** on their row. Their login works again, they reappear in the directory, and their tokens, integrations, stores and connections work again with nothing to set up. A session they still hold that has not expired works again too.

Their agents that need approval take requests again.

Some things do not come back:

- Approvals that were stopped, invitations that were revoked and nominations that were declined stay that way.
- Webhooks and messages missed in the meantime are not replayed, and notifications are not sent late.
- A connection you replaced or removed stays replaced or removed.

---

## Purge — the GDPR / never-activated case

Purge is a **hard, permanent delete** — the member's row and their Keycloak account are both removed. There is no undo.

Use it only for:
- an invited member who never activated (an orphaned invite), or
- an explicit data-erasure request you're obligated to honor.

Click **Purge** on the member's row. If they have *any* recorded history — an interaction, a discussion post, a project role, anything — the platform blocks the purge and tells you why. Deactivate them first if you need them gone from view immediately; purge stays blocked until their history is otherwise resolved (or until you're purging a true orphan with no history at all).

![The People page after a refused removal, with a message saying the member has activity history](images/member-offboarding-remove-blocked.png)

---

## Going deeper

The [Member Offboarding](/feature-reference/member-offboarding.md) feature-reference chapter walks the same flow via the CLI (`collective member reactivate` and `remove`; deactivating is from the console or the API) and covers the guard conditions (self-offboarding is blocked, admin-only) in detail — useful if you're scripting this.
