// fanout.go — outbound mirroring driven by discussion_bindings and
// task_bindings (ADR-0066 Slice E, updated ADR-0070). When a spine write
// succeeds, fan out to every bound external adapter.
//
// Credential resolution order (ADR-0070 §2):
//  1. binding.partner_integration_id — decrypt from partner_integrations
//  2. collective_integrations fallback for the binding's adapter_type
//  3. Neither configured — log warning and skip
//
// Failures are logged, never fatal — the spine is the system of record,
// adapter writes are best-effort projections (ADR-0050 §3 stance).
package bindings

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	emailadapter "github.com/eyelock/collective/adapters/email"
	githubdiscussions "github.com/eyelock/collective/adapters/github-discussions"
	githubissues "github.com/eyelock/collective/adapters/github-issues"
	jiraadapter "github.com/eyelock/collective/adapters/jira"
	slackadapter "github.com/eyelock/collective/adapters/slack"
	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/libs/outbound"
	"github.com/eyelock/collective/services/gateway/internal/identityproof"
	"github.com/eyelock/collective/services/gateway/internal/tickets"
)

// MirrorDiscussionViaBindings posts a message to every adapter bound to the
// given discussion. Uses credentials loaded from collective_integrations.
// mirrorDiscussionViaBindings fans out the just-written spine message to every
// bound external adapter. spineMessageID is the discussion_messages.id row that
// originated this content — recorded in adapter_outbound_log for echo
// suppression (ADR-0066 §2.8) when the external system mirrors it back to us.
//
// Exported: forums (internal/forums' forumsBindingsAdapter, via package
// main's mirrorDiscussionViaBindings thin forwarding wrapper) calls this
// directly.
func (d *Deps) MirrorDiscussionViaBindings(ctx context.Context, collectiveID, discussionID, spineMessageID, body, authorLabel, authorPartner string) {
	if d.Store == nil || d.Integrations == nil {
		return
	}
	bindings, err := d.Store.ListBindingsForDiscussion(ctx, collectiveID, discussionID)
	if err != nil {
		d.Logger.Warn("binding fanout: list bindings failed", "err", err, "discussion", discussionID)
		return
	}
	// A Slack discussion mirrors as ONE channel message (the topic anchor) with
	// every later message threaded under it. The anchor's channel:ts ref is
	// materialised as a discussion-scoped binding, so when both a forum-scoped
	// template row and its materialised row apply, only the materialised one
	// posts — otherwise every reply would also land flat in the channel.
	// GitHub Discussions follows the same anchor pattern: a forum-scoped
	// CATEGORY template (owner/repo#categoryId) opens one GitHub Discussion
	// per spine discussion; once its thread row is materialised, the template
	// must skip or every reply would open another GitHub Discussion.
	slackThreads := map[string]bool{} // channel → a materialised thread exists
	ghdThread := false                // a materialised github-discussions thread exists
	for _, b := range bindings {
		if b.AdapterType == "slack" && b.ScopeType == "discussion" {
			if ch, ts, ok := strings.Cut(b.ExternalRef, ":"); ok && ts != "" {
				slackThreads[ch] = true
			}
		}
		if b.AdapterType == "github-discussions" && b.ScopeType == "discussion" {
			ghdThread = true
		}
	}
	for _, b := range bindings {
		switch b.AdapterType {
		case "slack":
			if b.ScopeType == "forum" && slackThreads[b.ExternalRef] {
				continue // its thread is materialised; the discussion row posts
			}
			d.mirrorDiscussionToSlack(ctx, collectiveID, b, discussionID, spineMessageID, body, authorLabel, authorPartner)
		case "github-discussions":
			if b.ScopeType == "forum" && ghdThread {
				continue // its thread is materialised; the discussion row posts
			}
			d.mirrorDiscussionToGitHubDiscussions(ctx, collectiveID, b, discussionID, spineMessageID, body)
		case "email":
			d.mirrorDiscussionToEmail(ctx, collectiveID, b, discussionID, spineMessageID, body)
		}
	}
}

// resolveCredentials returns the decrypted credential map for a binding's
// integration instance (either owner scope — ADR-0086). Bindings always name
// their instance; the old adapter-type fallback to collective config is gone,
// so a nil id is a legacy/broken row: rebind it.
func (d *Deps) resolveCredentials(ctx context.Context, collectiveID, adapterType string, partnerIntegrationID *string) (map[string]string, error) {
	_ = collectiveID
	if partnerIntegrationID == nil || *partnerIntegrationID == "" {
		return nil, fmt.Errorf("%s binding has no integration instance — rebind it", adapterType)
	}
	return d.Integrations.GetPartnerIntegrationCreds(ctx, *partnerIntegrationID)
}

// mirrorDiscussionToSlack posts one spine message honouring thread semantics:
// the first mirror of a discussion posts the topic + body flat (the channel
// anchor) and materialises a discussion-scoped binding whose external_ref is
// channel:ts — every later message threads under that anchor, and inbound
// Slack thread replies (same channel:ts ThreadRef) resolve back to this
// discussion. A binding ref without ":" is a bare channel awaiting its anchor.
func (d *Deps) mirrorDiscussionToSlack(ctx context.Context, collectiveID string, b DiscussionBinding, discussionID, spineMessageID, body, authorLabel, authorPartner string) {
	config, err := d.resolveCredentials(ctx, collectiveID, "slack", b.PartnerIntegrationID)
	if err != nil {
		d.Logger.Warn("slack mirror: no integration config", "err", err, "binding", b.ID)
		return
	}
	token := config["bot_token"]
	if token == "" {
		d.Logger.Warn("slack mirror: missing bot_token", "binding", b.ID)
		return
	}
	client := slackadapter.NewClient(config["api_base"], token, outbound.Client(10*time.Second))

	channel, threadTS := b.ExternalRef, ""
	if ch, ts, ok := strings.Cut(b.ExternalRef, ":"); ok && ts != "" {
		channel, threadTS = ch, ts
	}

	post := body
	if threadTS == "" && d.Forums != nil {
		// The anchor carries the topic, so the channel reads like a topic opening.
		if disc, derr := d.Forums.GetDiscussion(ctx, collectiveID, discussionID); derr == nil && disc.Topic != "" {
			post = "*" + disc.Topic + "*\n\n" + body
		}
	}

	// Post AS the member when they have a proven Slack identity in THIS workspace
	// — their real Slack name + avatar (Native) — else the "<name> (Collective)"
	// labelled fallback (ADR-0135). The identity is scoped to the binding's
	// integration so a multi-workspace member posts the right one.
	integrationID := ""
	if b.PartnerIntegrationID != nil {
		integrationID = *b.PartnerIntegrationID
	}
	username, iconURL := authorLabel, ""
	if d.SlackHandles != nil {
		if handle := d.SlackHandles.MemberSlackHandle(ctx, collectiveID, authorPartner, integrationID); handle != "" {
			// TODO(ADR-0135): cache users.info per (integration, user) — one GET per
			// mirrored message today (Tier-4 limits are generous; mirrors are async).
			if u, uerr := client.UserInfo(ctx, handle); uerr == nil && u.DisplayName != "" {
				username, iconURL = u.DisplayName, u.IconURL
			}
		}
	}
	ts, err := client.PostCustomized(ctx, channel, threadTS, post, username, iconURL)
	if err != nil && (username != "" || iconURL != "") {
		// The workspace app may lack chat:write.customize — never let the
		// per-author identity break the mirror; retry as the app default (ADR-0135).
		ts, err = client.Post(ctx, channel, threadTS, post)
	}
	if err != nil {
		d.Logger.Warn("slack mirror failed", "err", err, "binding", b.ID, "channel", channel)
		return
	}

	if threadTS == "" && ts != "" {
		// Materialise the thread so later posts (and inbound replies) target it.
		// Upsert semantics (UNIQUE scope+adapter) make a racing double-anchor
		// converge on one winner.
		ref := channel + ":" + ts
		ch := channel
		if _, err := d.Store.CreateDiscussionBinding(ctx, collectiveID, "discussion", discussionID, "slack", ref, b.IsPrimary, b.PartnerIntegrationID, &ch, false); err != nil {
			d.Logger.Warn("slack thread materialise failed", "err", err, "discussion", discussionID, "ref", ref)
		}
	}

	// Record for echo suppression: Slack will fire an Events API webhook for
	// this same message back to our /v1/inbound/slack/events endpoint. The
	// inbound dispatcher checks this log before writing a (duplicate) stub.
	if d.Echos != nil && spineMessageID != "" && ts != "" {
		externalRef := channel + ":" + ts
		if err := d.Echos.RecordOutbound(ctx, collectiveID, "slack", externalRef, spineMessageID); err != nil {
			d.Logger.Warn("echo record failed", "err", err, "ref", externalRef)
		}
	}
}

// mirrorDiscussionToGitHubDiscussions honours thread semantics like the Slack
// mirror: a CATEGORY ref (owner/repo#categoryId — the binding picker's shape)
// OPENS a new GitHub Discussion in that category carrying the topic, then
// materialises a discussion-scoped binding whose external_ref is the thread
// (owner/repo/number) — every later message and inbound reply targets it. A
// thread ref appends a comment.
func (d *Deps) mirrorDiscussionToGitHubDiscussions(ctx context.Context, collectiveID string, b DiscussionBinding, discussionID, spineMessageID, body string) {
	config, err := d.resolveCredentials(ctx, collectiveID, "github-discussions", b.PartnerIntegrationID)
	if err != nil {
		d.Logger.Warn("github-discussions mirror: no integration config", "err", err, "binding", b.ID)
		return
	}
	token := config["token"]
	if token == "" {
		d.Logger.Warn("github-discussions mirror: missing token", "binding", b.ID)
		return
	}
	client := githubdiscussions.NewClient(config["api_base"], token, outbound.Client(15*time.Second))

	if owner, repo, categoryID, cerr := githubdiscussions.ParseContainerRef(b.ExternalRef); cerr == nil {
		// The anchor carries the topic, so the category reads like a thread opening.
		title := "Discussion"
		if d.Forums != nil {
			if disc, derr := d.Forums.GetDiscussion(ctx, collectiveID, discussionID); derr == nil && disc.Topic != "" {
				title = disc.Topic
			}
		}
		repoID, rerr := client.RepositoryID(ctx, owner, repo)
		if rerr != nil {
			d.Logger.Warn("github-discussions mirror: repository lookup failed", "err", rerr, "binding", b.ID)
			return
		}
		created, oerr := client.CreateDiscussion(ctx, repoID, categoryID, title, body)
		if oerr != nil {
			d.Logger.Warn("github-discussions open failed", "err", oerr, "binding", b.ID)
			return
		}
		ref := githubdiscussions.ThreadRef(owner, repo, created.Number)
		// Materialise the thread so later posts (and inbound replies) target it.
		cat := b.ExternalRef
		if _, berr := d.Store.CreateDiscussionBinding(ctx, collectiveID, "discussion", discussionID, "github-discussions", ref, b.IsPrimary, b.PartnerIntegrationID, &cat, false); berr != nil {
			d.Logger.Warn("github-discussions thread materialise failed", "err", berr, "discussion", discussionID, "ref", ref)
		}
		// Record for echo suppression: GitHub fires a `discussion` created
		// webhook for this same thread back at our inbound endpoint.
		if d.Echos != nil && spineMessageID != "" {
			externalRef := ref + ":" + githubdiscussions.DiscussionMessageRef(created.ID)
			if err := d.Echos.RecordOutbound(ctx, collectiveID, "github-discussions", externalRef, spineMessageID); err != nil {
				d.Logger.Warn("echo record failed", "err", err, "ref", externalRef)
			}
		}
		return
	}

	owner, repo, number, err := githubdiscussions.ParseThreadRef(b.ExternalRef)
	if err != nil {
		d.Logger.Warn("github-discussions mirror: invalid thread ref", "err", err, "binding", b.ID)
		return
	}
	discID, err := client.DiscussionID(ctx, owner, repo, number)
	if err != nil {
		d.Logger.Warn("github-discussions mirror: discussion ID lookup failed", "err", err, "binding", b.ID)
		return
	}
	if identityproof.ReadsAsLine(body) {
		d.Logger.Info("github-discussions mirror: a proof line is not posted", "binding", b.ID)
		return
	}
	comment, err := client.AddComment(ctx, discID, body)
	if err != nil {
		d.Logger.Warn("github-discussions mirror failed", "err", err, "binding", b.ID)
		return
	}
	if d.Echos != nil && spineMessageID != "" {
		externalRef := b.ExternalRef + ":" + githubdiscussions.CommentMessageRef(comment.ID)
		if err := d.Echos.RecordOutbound(ctx, collectiveID, "github-discussions", externalRef, spineMessageID); err != nil {
			d.Logger.Warn("echo record failed", "err", err, "ref", externalRef)
		}
	}
}

// mirrorDiscussionToEmail sends a discussion message via the email adapter
// using credentials from the binding's integration instance (ADR-0102 §8).
//
// ExternalRef encoding:
//   - bare address "partner@example.com" — no thread established yet; calls
//     OpenThread which sets the Message-ID anchor, then materialises the binding
//     as "<msgId>:partner@example.com" for subsequent replies.
//   - thread form "<msgId>:partner@example.com" — reply; PostMessage with the
//     stored Message-ID as In-Reply-To / References.
//
// Email is fire-and-forget (best-effort per the fanout contract).
func (d *Deps) mirrorDiscussionToEmail(ctx context.Context, collectiveID string, b DiscussionBinding, discussionID, spineMessageID, body string) {
	config, err := d.resolveCredentials(ctx, collectiveID, "email", b.PartnerIntegrationID)
	if err != nil {
		d.Logger.Warn("email mirror: no integration config", "err", err, "binding", b.ID)
		return
	}
	cfg := emailadapter.ConfigFromCreds(config)
	cfg.Dial = outbound.DialContext
	adapter := emailadapter.NewAdapter(cfg, nil)

	if strings.HasPrefix(b.ExternalRef, "<") {
		// Thread established — extract "<msgId>:address" and reply.
		idx := strings.Index(b.ExternalRef, ">:")
		if idx < 0 {
			d.Logger.Warn("email mirror: malformed thread ref", "ref", b.ExternalRef, "binding", b.ID)
			return
		}
		threadRef := b.ExternalRef[:idx+1] // "<msgId>"
		toAddr := b.ExternalRef[idx+2:]    // "address"
		_, err := adapter.PostMessage(ctx, discussion.PostMessageRequest{
			SpineID:     spineMessageID,
			Body:        body,
			ExternalRef: contract.ExternalRef{Adapter: "email", ThreadRef: threadRef},
			Metadata:    &contract.Metadata{Attributes: map[string]string{"to": toAddr}},
		})
		if err != nil {
			d.Logger.Warn("email reply failed", "err", err, "binding", b.ID)
		}
		return
	}

	// No thread yet — open one. Fetch topic if available.
	toAddr := b.ExternalRef
	topic := "Collective discussion"
	if d.Forums != nil {
		if disc, derr := d.Forums.GetDiscussion(ctx, collectiveID, discussionID); derr == nil && disc.Topic != "" {
			topic = disc.Topic
		}
	}
	extRef, err := adapter.OpenThread(ctx, discussion.OpenThreadRequest{
		SpineID:      spineMessageID,
		Topic:        topic,
		Body:         body,
		ContainerRef: &contract.Container{Ref: toAddr},
	})
	if err != nil {
		d.Logger.Warn("email open thread failed", "err", err, "binding", b.ID)
		return
	}
	// Materialise the thread so future posts reply into the same email thread.
	ref := extRef.ThreadRef + ":" + toAddr
	if _, berr := d.Store.CreateDiscussionBinding(ctx, collectiveID, "discussion", discussionID, "email", ref, b.IsPrimary, b.PartnerIntegrationID, nil, false); berr != nil {
		d.Logger.Warn("email thread materialise failed", "err", berr, "discussion", discussionID, "ref", ref)
	}
}

// MirrorTaskCommentViaBindings posts a comment to every adapter bound to the
// ticket. spineCommentID is the ticket_comments.id row that originated this
// content — recorded in adapter_outbound_log for echo suppression.
//
// Exported: tickets (internal/tickets' ticketsBindingsAdapter, via package
// main's mirrorTaskCommentViaBindings thin forwarding wrapper) calls this
// directly.
func (d *Deps) MirrorTaskCommentViaBindings(ctx context.Context, collectiveID, ticketID, spineCommentID, body string) {
	if d.Store == nil || d.Integrations == nil {
		return
	}
	bindings, err := d.Store.ListTaskBindings(ctx, collectiveID, ticketID)
	if err != nil {
		d.Logger.Warn("task fanout: list bindings failed", "err", err, "ticket", ticketID)
		return
	}
	for _, b := range bindings {
		switch b.AdapterType {
		case "github-issues":
			d.mirrorTaskCommentToGitHub(ctx, collectiveID, b, ticketID, spineCommentID, body)
		case "jira":
			d.mirrorTaskCommentToJIRA(ctx, collectiveID, b, spineCommentID, body)
		}
	}
}

// spineStatusToNormalised maps the spine Tasks vocab (ADR-0072 §3:
// todo|in_progress|blocked|done) to the adapter-normalised vocab the TaskAdapter
// contract speaks (open|in_progress|closed — unchanged). Used when fanning a
// spine status change out to bound external adapters.
//
//	todo        → open
//	in_progress → in_progress
//	blocked     → in_progress   (no external "blocked" state; treat as active)
//	done        → closed
func spineStatusToNormalised(spineStatus string) string {
	switch spineStatus {
	case "done":
		return "closed"
	case "in_progress", "blocked":
		return "in_progress"
	default: // "todo"
		return "open"
	}
}

// normalisedStatusToSpine is the inverse of spineStatusToNormalised: it maps the
// adapter-normalised vocab (open|in_progress|closed) arriving from an inbound
// adapter event to the spine Tasks vocab (ADR-0072 §3). The spine status CHECK
// only accepts todo|in_progress|blocked|done, so inbound writes must translate.
//
//	open        → todo
//	in_progress → in_progress
//	closed      → done
func normalisedStatusToSpine(normalised string) string {
	switch normalised {
	case "closed":
		return "done"
	case "in_progress":
		return "in_progress"
	default: // "open"
		return "todo"
	}
}

// MirrorTaskStatusViaBindings syncs a spine status change to every bound external
// adapter (best-effort, like the comment/close fanout). spineStatus is the new
// vocab value; it is translated to the adapter-normalised vocab before dispatch.
//
// Exported: tickets calls this directly (see MirrorTaskCommentViaBindings).
func (d *Deps) MirrorTaskStatusViaBindings(ctx context.Context, collectiveID, ticketID, spineStatus string) {
	if d.Store == nil || d.Integrations == nil {
		return
	}
	bindings, err := d.Store.ListTaskBindings(ctx, collectiveID, ticketID)
	if err != nil {
		d.Logger.Warn("task fanout: list bindings failed", "err", err, "ticket", ticketID)
		return
	}
	if len(bindings) == 0 {
		return
	}
	normalised := spineStatusToNormalised(spineStatus)
	for _, b := range bindings {
		switch b.AdapterType {
		case "github-issues":
			d.mirrorTaskStatusToGitHub(ctx, collectiveID, b, normalised)
		case "jira":
			// JIRA status transitions: only the terminal close is modelled today
			// (ADR-0070). Re-use the close path for "closed"; non-terminal
			// statuses are left to inbound reconciliation.
			if normalised == "closed" {
				d.mirrorTaskCloseToJIRA(ctx, collectiveID, b)
			}
		}
	}
}

// mirrorTaskStatusToGitHub patches the bound GitHub issue's state to match the
// normalised status (open/closed; in_progress maps to open on GitHub).
func (d *Deps) mirrorTaskStatusToGitHub(ctx context.Context, collectiveID string, b TaskBinding, normalised string) {
	owner, repo, number, err := githubissues.ParseThreadRef(b.ExternalRef)
	if err != nil {
		d.Logger.Warn("github status: invalid external_ref", "err", err, "binding", b.ID, "ref", b.ExternalRef)
		return
	}
	config, err := d.resolveCredentials(ctx, collectiveID, "github-issues", b.PartnerIntegrationID)
	if err != nil {
		d.Logger.Warn("github status: no integration config", "err", err, "binding", b.ID)
		return
	}
	token := config["token"]
	if token == "" {
		d.Logger.Warn("github status: missing token", "binding", b.ID)
		return
	}
	client := githubissues.NewClient(config["api_base"], token, outbound.Client(15*time.Second))
	state := "open"
	if normalised == "closed" {
		state = "closed"
	}
	if _, err := client.UpdateIssue(ctx, owner, repo, number, nil, nil, &state, nil); err != nil {
		d.Logger.Warn("github status mirror failed", "err", err, "binding", b.ID, "ref", b.ExternalRef)
	}
}

// ensureTicketPromotedForBinding enforces ADR-0072: a ticket must be
// lifecycle='ticket' before it can be bound to an external adapter. A draft is
// AUTO-PROMOTED here (binding is the explicit commitment that makes it a ticket).
// Nil-safe on d.Tickets for handler unit tests that don't wire a ticket store.
func (d *Deps) ensureTicketPromotedForBinding(ctx context.Context, collectiveID, ticketID string) error {
	if d.Tickets == nil {
		return nil
	}
	lifecycle, err := d.Tickets.GetTicketLifecycle(ctx, collectiveID, ticketID)
	if err != nil {
		return err
	}
	if lifecycle == "ticket" {
		return nil
	}
	outboxID := uuid.New().String()
	return d.Tickets.PromoteTicket(ctx, collectiveID, ticketID, outboxID,
		tickets.BuildTicketEventPayload(outboxID, collectiveID, ticketID))
}

// MirrorTaskCloseViaBindings closes the bound external issue when a Collective
// ticket is closed.
//
// Exported: tickets calls this directly (see MirrorTaskCommentViaBindings).
func (d *Deps) MirrorTaskCloseViaBindings(ctx context.Context, collectiveID, ticketID string) {
	if d.Store == nil || d.Integrations == nil {
		return
	}
	bindings, err := d.Store.ListTaskBindings(ctx, collectiveID, ticketID)
	if err != nil {
		d.Logger.Warn("task fanout: list bindings failed", "err", err, "ticket", ticketID)
		return
	}
	for _, b := range bindings {
		switch b.AdapterType {
		case "github-issues":
			d.mirrorTaskCloseToGitHub(ctx, collectiveID, b)
		case "jira":
			d.mirrorTaskCloseToJIRA(ctx, collectiveID, b)
		}
	}
}

func (d *Deps) mirrorTaskCommentToJIRA(ctx context.Context, collectiveID string, b TaskBinding, spineCommentID, body string) {
	config, err := d.resolveCredentials(ctx, collectiveID, "jira", b.PartnerIntegrationID)
	if err != nil {
		d.Logger.Warn("jira mirror: no integration config", "err", err, "binding", b.ID)
		return
	}
	client := jiraadapter.NewClient(config, outbound.Client(15*time.Second))
	issueKey, err := jiraadapter.ParseThreadRef(b.ExternalRef)
	if err != nil {
		d.Logger.Warn("jira mirror: invalid thread ref", "err", err, "binding", b.ID)
		return
	}
	if identityproof.ReadsAsLine(body) {
		d.Logger.Info("jira mirror: a proof line is not posted", "binding", b.ID)
		return
	}
	comment, err := client.AddComment(ctx, issueKey, body)
	if err != nil {
		d.Logger.Warn("jira comment mirror failed", "err", err, "binding", b.ID)
		return
	}
	if d.Echos != nil && spineCommentID != "" {
		externalRef := b.ExternalRef + ":" + jiraadapter.CommentMessageRef(comment.ID)
		if err := d.Echos.RecordOutbound(ctx, collectiveID, "jira", externalRef, spineCommentID); err != nil {
			d.Logger.Warn("echo record failed", "err", err, "ref", externalRef)
		}
	}
}

func (d *Deps) mirrorTaskCloseToJIRA(ctx context.Context, collectiveID string, b TaskBinding) {
	config, err := d.resolveCredentials(ctx, collectiveID, "jira", b.PartnerIntegrationID)
	if err != nil {
		d.Logger.Warn("jira close: no integration config", "err", err, "binding", b.ID)
		return
	}
	client := jiraadapter.NewClient(config, outbound.Client(15*time.Second))
	issueKey, err := jiraadapter.ParseThreadRef(b.ExternalRef)
	if err != nil {
		d.Logger.Warn("jira close: invalid thread ref", "err", err, "binding", b.ID)
		return
	}
	if err := client.CloseIssue(ctx, issueKey); err != nil {
		d.Logger.Warn("jira close mirror failed", "err", err, "binding", b.ID)
	}
}

// mirrorTaskCommentToGitHub honours the anchor pattern (like the Slack and
// Discussions mirrors): a REPO ref (owner/repo — the picker's shape before an
// issue exists) OPENS the issue from the ticket's own title/body on first
// mirror and materialises the binding ref to owner/repo/N — later comments
// and inbound replies target it. A thread ref appends a comment.
func (d *Deps) mirrorTaskCommentToGitHub(ctx context.Context, collectiveID string, b TaskBinding, ticketID, spineCommentID, body string) {
	config, err := d.resolveCredentials(ctx, collectiveID, "github-issues", b.PartnerIntegrationID)
	if err != nil {
		d.Logger.Warn("github mirror: no integration config", "err", err, "binding", b.ID)
		return
	}
	token := config["token"]
	if token == "" {
		d.Logger.Warn("github mirror: missing token", "binding", b.ID)
		return
	}
	client := githubissues.NewClient(config["api_base"], token, outbound.Client(15*time.Second))

	owner, repo, number, err := githubissues.ParseThreadRef(b.ExternalRef)
	if err != nil {
		rOwner, rRepo, rerr := githubissues.ParseRepoRef(b.ExternalRef)
		if rerr != nil {
			d.Logger.Warn("github mirror: invalid external_ref", "err", err, "binding", b.ID, "ref", b.ExternalRef)
			return
		}
		title, issueBody := "Task", ""
		if d.Tickets != nil {
			if t, terr := d.Tickets.GetTicket(ctx, collectiveID, ticketID); terr == nil {
				if t.Title != "" {
					title = t.Title
				}
				issueBody = t.Body
			}
		}
		issue, oerr := client.CreateIssue(ctx, rOwner, rRepo, title, issueBody, nil)
		if oerr != nil {
			d.Logger.Warn("github issue open failed", "err", oerr, "binding", b.ID)
			return
		}
		ref := githubissues.ThreadRef(rOwner, rRepo, issue.Number)
		// Materialise the thread so later comments (and inbound replies) target it.
		if uerr := d.Store.UpdateTaskBindingExternalRef(ctx, collectiveID, b.ID, ref); uerr != nil {
			d.Logger.Warn("github issue materialise failed", "err", uerr, "binding", b.ID, "ref", ref)
		}
		owner, repo, number = rOwner, rRepo, issue.Number
		b.ExternalRef = ref
	}

	if identityproof.ReadsAsLine(body) {
		d.Logger.Info("github mirror: a proof line is not posted", "binding", b.ID)
		return
	}
	comment, err := client.CreateComment(ctx, owner, repo, number, body)
	if err != nil {
		d.Logger.Warn("github comment mirror failed", "err", err, "binding", b.ID, "ref", b.ExternalRef)
		return
	}
	// Record for echo suppression: GitHub will fire an issue_comment webhook
	// back to our endpoint for this same comment. The inbound spine writer
	// checks this log before writing a (duplicate) ticket_comments row.
	if d.Echos != nil && spineCommentID != "" {
		externalRef := b.ExternalRef + ":" + githubissues.CommentMessageRef(comment.ID)
		if err := d.Echos.RecordOutbound(ctx, collectiveID, "github-issues", externalRef, spineCommentID); err != nil {
			d.Logger.Warn("echo record failed", "err", err, "ref", externalRef)
		}
	}
}

func (d *Deps) mirrorTaskCloseToGitHub(ctx context.Context, collectiveID string, b TaskBinding) {
	owner, repo, number, err := githubissues.ParseThreadRef(b.ExternalRef)
	if err != nil {
		d.Logger.Warn("github close: invalid external_ref", "err", err, "binding", b.ID, "ref", b.ExternalRef)
		return
	}
	config, err := d.resolveCredentials(ctx, collectiveID, "github-issues", b.PartnerIntegrationID)
	if err != nil {
		d.Logger.Warn("github close: no integration config", "err", err, "binding", b.ID)
		return
	}
	token := config["token"]
	if token == "" {
		d.Logger.Warn("github close: missing token", "binding", b.ID)
		return
	}
	client := githubissues.NewClient(config["api_base"], token, outbound.Client(15*time.Second))
	state := "closed"
	if _, err := client.UpdateIssue(ctx, owner, repo, number, nil, nil, &state, nil); err != nil {
		d.Logger.Warn("github close mirror failed", "err", err, "binding", b.ID, "ref", b.ExternalRef)
	}
}
