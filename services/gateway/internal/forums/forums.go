// Package forums implements the discussion-forums domain (FR51; ADR-0050/
// ADR-0047), extracted from the gateway's package main (ADR-0179 Tier 2
// slice 8 — deliberately second-to-last in the extraction order, after every
// domain it has a light-direction dependency on had already moved).
//
// store.go owns the Store interface + its Postgres implementation. adapter.go
// wraps the domain as the basic discussion.DiscussionAdapter (ADR-0066 §2.1).
// events.go is the live-event substrate (ADR-0141). handlers.go/stream.go/
// announce.go are the HTTP surface.
//
// Cross-domain dependencies (ADR-0179 slice 8): Collectives is the ordinary
// narrow seam every domain uses. Bindings/Registry/LLM/Skills/ExternalAuthors
// are narrow interfaces onto not-yet-moved package main domains (bindings,
// the registry client, the llm/llm_core dispatch pipeline, the skill-
// definitions domain, and the already-moved externalauthors package's own
// package-main wrappers respectively) — see handlers.go for each interface's
// doc comment. Outbox is internal/outboxemit (ADR-0176 Tier 0), consumed
// directly (no adapter — *outboxemit.Emitter already satisfies OutboxEmitter).
// Slack/Discussion are already-exported leaf/domain types, imported directly.
package forums

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/outboxemit"
	"github.com/eyelock/collective/services/gateway/internal/safeguards"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	discussionTopicMaxLen = 200
	// forumMentionDepthCap bounds an agent→agent @mention chain (ADR-0051 §3).
	forumMentionDepthCap = 2
	// discussionPageSize bounds a discussion read (initial load or a "Load
	// older messages" page, #601) — the live-poll forward path (since != "")
	// is exempt, it's naturally small.
	discussionPageSize = 50
	// forumListCap is a defensive cap on the forums list (#601) — forums are
	// admin-created channels, a small domain-bounded list, not a firehose;
	// see ListForums for why this is a cap, not full pagination.
	forumListCap = 200
)

// ForumSummary is the read projection of a forum (≈ a channel).
type ForumSummary struct {
	ID                    string `json:"forum_id"`
	ScopeType             string `json:"scope_type"`
	ScopeID               string `json:"scope_id"`
	Slug                  string `json:"slug"`
	Name                  string `json:"name"`
	Description           string `json:"description"`
	IsPrivate             bool   `json:"is_private"`
	DiscussionsRestricted bool   `json:"discussions_restricted"`
	IsAnnouncement        bool   `json:"is_announcement"`
	SlackChannelID        string `json:"slack_channel_id,omitempty"`
	DiscussionCount       int    `json:"discussion_count"`
	// LatestDiscussionAt is the opened_at of the most-recent discussion thread,
	// or "" when the forum has no threads. Used for the announcements new-since check.
	LatestDiscussionAt string `json:"latest_discussion_at,omitempty"`
	CreatedBy          string `json:"created_by"`
}

// DiscussionSummary is the read projection of one thread.
type DiscussionSummary struct {
	ID                string `json:"discussion_id"`
	ForumID           string `json:"forum_id"`
	ForumName         string `json:"forum_name"`
	Topic             string `json:"topic"`
	StartedBy         string `json:"started_by"`
	StartedByUsername string `json:"started_by_username"`
	// StartedByExternal is the external handle for a thread opened by an inbound
	// message whose author maps to no member; resolved to a member at read time,
	// else rendered with StartedBySource (ADR-0135). StartedByExternalAdapter is
	// the resolution key, internal-only.
	StartedByExternal        string         `json:"started_by_external,omitempty"`
	StartedByExternalAdapter string         `json:"-"`
	ExternalOrigin           inbound.Origin `json:"-"`
	StartedBySource          string         `json:"started_by_source,omitempty"`
	Status                   string         `json:"status"`
	SlackThreadTS            string         `json:"slack_thread_ts,omitempty"`
	OpenedAt                 string         `json:"opened_at"`
	LastActivityAt           string         `json:"last_activity_at"`
	MessageCount             int            `json:"message_count"`
}

// MessageView is the read projection of one discussion message.
type MessageView struct {
	ID              string `json:"message_id"`
	AuthorPartner   string `json:"author_partner,omitempty"`
	AuthorUsername  string `json:"author_username,omitempty"`
	AuthorAgent     string `json:"author_agent,omitempty"`
	AuthorAgentName string `json:"author_agent_name,omitempty"`
	// AuthorExternal is the external handle for inbound stubs whose author
	// maps to no Partner (GitHub login, Slack user id) — ADR-0066 §stubs.
	// Cleared at read time when the handle resolves to a member (ADR-0135).
	AuthorExternal string         `json:"author_external,omitempty"`
	ExternalOrigin inbound.Origin `json:"-"`
	// AuthorSource labels where a still-unmapped external author came from, for
	// the badge ("Slack" | "GitHub"). Empty when the author is mapped/resolved.
	AuthorSource string `json:"author_source,omitempty"`
	Body         string `json:"body"`
	ChainDepth   int    `json:"chain_depth"`
	PostedAt     string `json:"posted_at"`
	// Safeguards is set on an agent's reply only: the same block the agent's
	// other answers carry (FR35/36/37), built from the agent record at read
	// time, so it covers every agent reply in the thread whenever it was posted.
	Safeguards *apitypes.Safeguards `json:"safeguards,omitempty"`
	// postedAt is the un-truncated timestamp, kept for the live-update cursor.
	// PostedAt above is second-precision for display; this carries full precision
	// so two messages in the same second don't collide on the `since` cursor.
	// Unexported → never serialized; the gateway derives next_cursor from it.
	postedAt time.Time
}

type discussionDetail struct {
	DiscussionSummary
	Messages []MessageView `json:"messages"`
	// NextCursor is the cursor a live-update poll passes back as ?since= to fetch
	// only messages newer than the newest one in this response (ADR-0141). Echoes
	// the request's since when no new messages, so the client cursor never rewinds.
	NextCursor string `json:"next_cursor"`
	// PrevCursor is the cursor a "Load older messages" click passes back as
	// ?before= to fetch the next page of history (#601). Meaningful only
	// alongside HasOlder; irrelevant on the forward live-poll path.
	PrevCursor string `json:"prev_cursor"`
	// HasOlder reports whether messages exist before the oldest one in this
	// response — the "Load older messages" control's visibility gate.
	HasOlder bool `json:"has_older"`
	// LivePollSeconds is the collective's live-update poll cadence (ADR-0141); the
	// web client renders the fallback poll trigger at this interval.
	LivePollSeconds int `json:"live_poll_seconds"`
}

type forumDetail struct {
	ForumSummary
	Discussions []DiscussionSummary `json:"discussions"`
	// CanManage/Owns are DISPLAY hints (web gates tabs/pickers on them); the
	// mutating endpoints enforce the same checks themselves. Owns = channel
	// scope (the forum's channel.owner); CanManage adds collective scope.
	CanManage bool `json:"can_manage"`
	Owns      bool `json:"owns"`
}

// mentionRE matches @agent-name handles (agent names are lowercase slugs).
var mentionRE = regexp.MustCompile(`@([a-zA-Z0-9][a-zA-Z0-9_-]*)`)

// parseMentions returns the distinct, lower-cased handles @mentioned in body.
func parseMentions(body string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range mentionRE.FindAllStringSubmatch(body, -1) {
		h := strings.ToLower(m[1])
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

// selectTriggeredAgents decides which forum-member agents a new message invokes (ADR-0051).
func selectTriggeredAgents(members []ForumAgentMember, mentions []string, authorIsPartner bool) []ForumAgentMember {
	mentioned := map[string]bool{}
	for _, h := range mentions {
		mentioned[h] = true
	}
	picked := map[string]bool{}
	out := []ForumAgentMember{}
	for _, m := range members {
		fire := mentioned[strings.ToLower(m.AgentName)]
		if !fire && authorIsPartner && (m.TriggerMode == "subscribe" || m.TriggerMode == "both") {
			fire = true
		}
		if fire && !picked[m.AgentID] {
			picked[m.AgentID] = true
			out = append(out, m)
		}
	}
	return out
}

// unhandledMentions returns the mentioned names no triggered member answers —
// the only names summon-by-mention may resolve. Pure; case-insensitive like
// parseMentions (which lower-cases its output).
func unhandledMentions(mentions []string, targets []ForumAgentMember) []string {
	handled := map[string]bool{}
	for _, t := range targets {
		handled[strings.ToLower(t.AgentName)] = true
	}
	out := []string{}
	for _, m := range mentions {
		if !handled[m] {
			out = append(out, m)
		}
	}
	return out
}

// extractResponseText pulls the agent's reply text out of an invokeAgent result.
func extractResponseText(raw json.RawMessage, field string) string {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, k := range []string{field, "answer", "text", "message"} {
		if k == "" {
			continue
		}
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// preview truncates body to a short lede for outbox event payloads. Unexported
// — internal/spinewriters (which moved earlier, in move-spine_writers) needed
// its own copy at the time and duplicated it rather than reaching into this
// not-yet-moved domain; nothing external calls this one.
func preview(body string) string {
	const max = 200
	body = strings.TrimSpace(body)
	if len(body) > max {
		return body[:max]
	}
	return body
}

// buildMessageEventPayload assembles the discussion.message outbox payload the
// logger projects into discussion_message_events (ADR-0051 §4).
func buildMessageEventPayload(outboxID, collectiveID, discussionID, messageID, body string, recipients, mentioned []string) []byte {
	typeByPartner := map[string]string{}
	order := make([]string, 0, len(recipients)+len(mentioned))
	add := func(pid, typ string) {
		if pid == "" {
			return
		}
		existing, seen := typeByPartner[pid]
		if !seen {
			order = append(order, pid)
		}
		if !seen || (typ == "mention" && existing != "mention") {
			typeByPartner[pid] = typ
		}
	}
	for _, p := range recipients {
		add(p, "message")
	}
	for _, p := range mentioned {
		add(p, "mention")
	}
	rs := make([]map[string]string, 0, len(order))
	for _, p := range order {
		rs = append(rs, map[string]string{"partner_id": p, "type": typeByPartner[p]})
	}
	payload, _ := json.Marshal(map[string]any{
		"outbox_id":     outboxID,
		"collective_id": collectiveID,
		"discussion_id": discussionID,
		"message_id":    messageID,
		"preview":       preview(body),
		"recipients":    rs,
		"occurred_at":   time.Now().UTC().Format(time.RFC3339Nano),
	})
	return payload
}

// PostDiscussionReplyWithProvenance is like postDiscussionReplyCore but also
// persists RFC 2822 threading headers on discussion_messages.attributes when
// attrs is non-empty (ADR-0099 §4 inbound provenance). Returns (httpCode,
// reason) with code 0 == success. Called from package main's internal-dispatch
// handler (the inbound email round-trip, ADR-0050 §3) via a thin wrapper that
// preserves the original *server-method signature (internal_dispatch.go).
func (d *Deps) PostDiscussionReplyWithProvenance(ctx context.Context, collectiveID, callerID, discussionID, text string, attrs map[string]string) (int, string) {
	if code, reason := d.postDiscussionReplyCore(ctx, collectiveID, callerID, discussionID, text); code != 0 {
		return code, reason
	}
	if len(attrs) == 0 {
		return 0, ""
	}
	if d.DB == nil {
		return 0, ""
	}
	attrsJSON, err := json.Marshal(attrs)
	if err != nil {
		return 0, "" // attrs failure is non-fatal; the message already landed
	}
	_, _ = d.DB.Exec(ctx, `
		UPDATE discussion_messages SET attributes = $1
		WHERE id = (
			SELECT id FROM discussion_messages
			WHERE discussion_id = $2::uuid AND author_partner = $3::uuid
			ORDER BY posted_at DESC LIMIT 1
		)
	`, attrsJSON, discussionID, callerID)
	return 0, ""
}

func (d *Deps) postDiscussionReplyCore(ctx context.Context, collectiveID, callerID, discussionID, text string) (int, string) {
	pc, err := d.Store.LoadDiscussionForPost(ctx, collectiveID, discussionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 404, "discussion not found"
		}
		return 500, "lookup failed"
	}
	if pc.IsPrivate {
		return 403, "private forums are not yet supported"
	}
	if pc.Status != "open" {
		return 409, "discussion is " + pc.Status
	}
	if _, err := d.postForumMessage(ctx, collectiveID, "", pc.ForumID, discussionID, callerID, callerID, "", text, 0, nil); err != nil {
		return 500, "post failed"
	}
	return 0, ""
}

// postForumMessage persists one message (Partner- or agent-authored), emits its
// discussion.message notification event, drives agent participants, and returns the message id.
//
// Partner-authored messages (authorAgent == "") are routed through the
// DiscussionAdapter; agent-authored replies bypass it because chain-depth
// tracking and agent identity are gateway-internal concerns not yet modelled
// in the contract.
func (d *Deps) postForumMessage(
	ctx context.Context,
	collectiveID, collectiveSlug, forumID, discussionID, aclSubject, authorPartner, authorAgent, body string,
	depth int,
	metering *meteringResult,
) (string, error) {
	var messageID string

	// An agent's reply has been paid for, so it is saved, metered and mirrored
	// even if the poster whose request ran it has left (ADR-0196). saveCtx is
	// ctx for a Partner's own message.
	saveCtx, mirrorCtx := ctx, ctx
	if authorAgent != "" {
		// The copies go to several services in turn, so the recording limit
		// would let one slow service lose the rest. Each client has its own.
		mirrorCtx = context.WithoutCancel(ctx)
		var done context.CancelFunc
		saveCtx, done = outboxemit.RecordContext(ctx)
		defer done()
	}

	if authorAgent == "" {
		// Partner-authored: route through the DiscussionAdapter (spine write + outbox).
		extRef, err := d.Discussion.PostMessage(ctx, domainPostMessageRequest(collectiveID, discussionID, authorPartner, body))
		if err != nil {
			return "", err
		}
		messageID = extRef.MessageRef
	} else {
		// Agent-authored: direct store write (chain-depth + agent identity are
		// gateway-internal; not yet in the adapter contract).
		messageID = uuid.New().String()
		outboxID := uuid.New().String()
		recipients, err := d.Store.NotifyTargets(saveCtx, forumID, discussionID, authorPartner)
		if err != nil {
			return "", err
		}
		mentioned, drawIns, _ := d.Store.MentionedPartnerIDs(saveCtx, collectiveID, parseMentions(body), authorPartner)
		payload := buildMessageEventPayload(outboxID, collectiveID, discussionID, messageID, body, recipients, mentioned)
		if err := d.Store.PostMessage(saveCtx, MessageInsert{
			MessageID:    messageID,
			CollectiveID: collectiveID,
			DiscussionID: discussionID,
			AuthorAgent:  authorAgent,
			Body:         body,
			ChainDepth:   depth,
			OutboxID:     outboxID,
		}, payload); err != nil {
			return "", err
		}
		_ = d.Store.AddDiscussionParticipants(saveCtx, collectiveID, discussionID, drawIns, authorPartner)
	}

	if metering != nil {
		if _, err := d.Outbox.EmitOutbox(saveCtx, collectiveID, "interaction.executed", metering.Agent, aclSubject, "discussion",
			json.RawMessage(`{}`), metering.Result, "ok", metering.Safeguards, metering.Usage); err != nil {
			d.Logger.Error("discussion metering emit failed", "err", err, "agent", metering.Agent.Name)
		}
	}

	authorLabel := d.authorMirrorLabel(saveCtx, authorPartner, authorAgent)
	d.mirrorToSlack(mirrorCtx, collectiveID, discussionID, body, authorLabel)
	d.Bindings.MirrorDiscussionViaBindings(mirrorCtx, collectiveID, discussionID, messageID, body, authorLabel, authorPartner)
	d.reactToMessage(ctx, collectiveID, collectiveSlug, forumID, discussionID, aclSubject, body, depth, authorPartner != "")
	return messageID, nil
}

// authorMirrorLabel renders the per-message display name for an outbound mirror —
// "<member-or-agent> (Collective)" — so a mirrored post shows WHO in the
// collective said it instead of the bare app name (ADR-0135, Labelled). Empty
// when the author can't be resolved; the mirror then posts as the app default.
func (d *Deps) authorMirrorLabel(ctx context.Context, authorPartner, authorAgent string) string {
	if d.DB == nil {
		return ""
	}
	var name string
	switch {
	case authorAgent != "":
		_ = d.DB.QueryRow(ctx, `SELECT name FROM agents WHERE id = $1`, authorAgent).Scan(&name)
	case authorPartner != "":
		_ = d.DB.QueryRow(ctx, `SELECT username FROM partners WHERE id = $1`, authorPartner).Scan(&name)
	default:
		return ""
	}
	if name == "" {
		return ""
	}
	return name + " (Collective)"
}

// MemberSlackHandle returns partnerID's linked Slack user id for posting AS them
// with their real Slack name + avatar (ADR-0135 Native). It returns the identity
// tied to integrationID (the workspace being mirrored to), preferring an exact
// match and falling back to a legacy NULL-integration link — never a DIFFERENT
// workspace's id (that would be the wrong person, and users.info would fail
// there anyway). "" when the member has no usable linked Slack identity.
// Exported — bindings (package main, not yet moved) calls this via a thin
// wrapper that preserves the original *server-method call site
// (binding_fanout.go).
func (d *Deps) MemberSlackHandle(ctx context.Context, collectiveID, partnerID, integrationID string) string {
	if partnerID == "" {
		return ""
	}
	if d.SlackHandleLookup != nil {
		return d.SlackHandleLookup(ctx, collectiveID, partnerID, integrationID)
	}
	if d.DB == nil {
		return ""
	}
	var integ any
	if integrationID != "" {
		integ = integrationID
	}
	var addr string
	_ = d.DB.QueryRow(ctx, `
		SELECT address FROM identity_links
		WHERE collective_id = $1 AND adapter = 'slack'
		  AND recipient_id = $2 AND recipient_kind = 'partner'
		  AND (integration_id = $3::uuid OR integration_id IS NULL)
		ORDER BY (integration_id = $3::uuid) DESC NULLS LAST
		LIMIT 1
	`, collectiveID, partnerID, integ).Scan(&addr)
	return addr
}

// mirrorToSlack best-effort posts a message via the legacy env-var Slack path
// (SLACK_BOT_TOKEN + forums.slack_channel_id). If a discussion_bindings row
// of adapter_type='slack' exists for this discussion, the new binding-driven
// fanout owns the Slack mirror and the legacy path skips — otherwise both
// paths post the same message twice (the ADR-0066 §1.4 deferred fix).
// authorLabel customizes the posting display name (ADR-0135); empty posts as
// the app default.
func (d *Deps) mirrorToSlack(ctx context.Context, collectiveID, discussionID, body, authorLabel string) {
	if d.Slack == nil {
		return
	}
	if d.Bindings != nil {
		binds, _ := d.Bindings.ListBindingsForDiscussion(ctx, collectiveID, discussionID)
		for _, b := range binds {
			if b.AdapterType == "slack" {
				return // binding-driven mirror will handle it
			}
		}
	}
	channelID, threadTS, err := d.Store.SlackTarget(ctx, discussionID)
	if err != nil || channelID == "" {
		return
	}
	ts, err := d.Slack.PostAs(ctx, channelID, threadTS, body, authorLabel)
	if err != nil && authorLabel != "" {
		// The workspace app may lack chat:write.customize — never let the
		// per-author name break the mirror; retry as the app default (ADR-0135).
		ts, err = d.Slack.Post(ctx, channelID, threadTS, body)
	}
	if err != nil {
		d.Logger.Warn("slack mirror failed", "err", err, "discussion", discussionID)
		return
	}
	if threadTS == "" && ts != "" {
		if err := d.Store.SetDiscussionSlackThreadTS(ctx, discussionID, ts); err != nil {
			d.Logger.Warn("slack thread anchor persist failed", "err", err, "discussion", discussionID)
		}
	}
}

// reactToMessage invokes the agent participants a just-posted message triggers,
// honouring the ADR-0051 §3 chain-depth cap.
func (d *Deps) reactToMessage(
	ctx context.Context,
	collectiveID, collectiveSlug, forumID, discussionID, aclSubject, body string,
	depth int,
	authorIsPartner bool,
) {
	newDepth := depth + 1
	if newDepth > forumMentionDepthCap || outboxemit.CallerLeft(ctx) {
		return
	}
	if collectiveSlug == "" {
		return
	}
	mentions := parseMentions(body)
	members, err := d.Store.ListForumAgents(ctx, forumID)
	if err != nil {
		d.Logger.Error("forum agent members query failed", "err", err)
		return
	}
	targets := selectTriggeredAgents(members, mentions, authorIsPartner)

	// Summon-by-mention covers names with NO member binding. A name a member
	// already handles is that member's to answer — ADR-0095 made agent names
	// non-unique (every partner holds a copy of the demo agents), so a blanket
	// name lookup would summon every same-named copy and reply N times.
	if unhandled := unhandledMentions(mentions, targets); len(unhandled) > 0 {
		triggered := map[string]bool{}
		for _, t := range targets {
			triggered[t.AgentID] = true
		}
		summoned, err := d.Store.LookupAgentsByName(ctx, collectiveID, unhandled)
		if err != nil {
			d.Logger.Error("forum agent name lookup failed", "err", err)
		}
		for _, ag := range summoned {
			if !triggered[ag.AgentID] {
				targets = append(targets, ag)
				triggered[ag.AgentID] = true
			}
		}
	}

	for _, t := range targets {
		// No new run is started once the poster has left.
		if outboxemit.CallerLeft(ctx) {
			break
		}
		agent, allowed, err := d.Registry.ResolveAccess(ctx, collectiveSlug, t.AgentID, aclSubject)
		if err != nil || !allowed {
			d.Logger.Info("forum agent invocation skipped", "agent", t.AgentName, "reason", "no access")
			continue
		}
		invPayload, _ := json.Marshal(map[string]string{"query": body, "message": body})
		skillsContext := d.Skills.ComposeSkillsContext(ctx, agent.ID, collectiveSlug)
		result, status, usage := d.LLM.Invoke(ctx, agent, collectiveID, aclSubject, invPayload, skillsContext)
		// Whoever mentioned the agent is told it was refused. A subscribed
		// agent stays quiet, or it would say so under every message.
		if status == StatusNotTakingRequests && slices.Contains(mentions, strings.ToLower(t.AgentName)) {
			var note string
			if err := json.Unmarshal(result, &note); err != nil || note == "" {
				continue
			}
			if _, err := d.postForumMessage(ctx, collectiveID, collectiveSlug, forumID, discussionID, aclSubject, "", t.AgentID, note, newDepth, nil); err != nil {
				d.Logger.Error("forum agent message post failed", "err", err, "agent", t.AgentName)
			}
			continue
		}
		// No run was made: it waits for the owner, or nobody can be asked.
		if status == statusPendingApproval || status == StatusNotQueued || status == StatusNotTakingRequests {
			d.Logger.Info("forum agent not run", "agent", t.AgentName, "status", status)
			continue
		}
		if status != "ok" {
			if status != outboxemit.StatusCancelled {
				d.Logger.Warn("forum agent invocation non-ok", "agent", t.AgentName, "status", status)
			}
			d.recordUnansweredRun(ctx, collectiveID, aclSubject, agent, result, status, usage)
			continue
		}
		text := extractResponseText(result, agent.ResponseField)
		if text == "" {
			d.recordUnansweredRun(ctx, collectiveID, aclSubject, agent, result, status, usage)
			continue
		}
		if _, err := d.postForumMessage(ctx, collectiveID, collectiveSlug, forumID, discussionID, aclSubject, "", t.AgentID, text, newDepth,
			&meteringResult{Agent: agentToOutboxAgent(agent), Result: result, Usage: usage,
				Safeguards: safeguards.ApplySafeguards(safeguards.Agent{
					ID: agent.ID, Name: agent.Name,
					OwnerPartner: agent.OwnerPartner, OwnerUsername: agent.OwnerUsername,
					OwnerScope: agent.OwnerScope,
				})}); err != nil {
			d.Logger.Error("forum agent message post failed", "err", err, "agent", t.AgentName)
		}
	}
}

// recordUnansweredRun records a forum agent run that leaves no reply, because it
// was cancelled, failed or answered with no text, and meters the model calls
// that finished (ADR-0196).
func (d *Deps) recordUnansweredRun(ctx context.Context, collectiveID, aclSubject string, agent Agent, result json.RawMessage, status string, usage *outboxemit.Usage) {
	recordCtx, done := outboxemit.RecordContext(ctx)
	defer done()
	if _, err := d.Outbox.EmitOutbox(recordCtx, collectiveID, "interaction.executed", agentToOutboxAgent(agent), aclSubject, "discussion",
		json.RawMessage(`{}`), result, status, nil, usage); err != nil {
		d.Logger.Error("unanswered forum run emit failed", "err", err, "agent", agent.Name, "status", status)
	}
}
