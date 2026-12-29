package forums

import (
	"context"
	"errors"
	"time"

	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/safeguards"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the data-access seam for discussion forums (ADR-0050/0047,
// Phase 3 #4). Handlers depend on this interface, not *pgxpool.Pool, so their
// access/mention/depth branches are unit-testable with a fake. PgxStore is
// the production implementation; its SQL is E2E-owned per ADR-0030/0036.
type Store interface {
	// ListForums returns the collective's forums (collective scope this slice).
	ListForums(ctx context.Context, collectiveID string) ([]ForumSummary, error)
	// GetForum loads one forum. pgx.ErrNoRows when absent.
	GetForum(ctx context.Context, collectiveID, forumID string) (ForumSummary, error)

	// ListDiscussions returns a forum's threads, most-recently-active first.
	ListDiscussions(ctx context.Context, collectiveID, forumID string) ([]DiscussionSummary, error)
	// ListParticipatingDiscussions returns the threads a partner started or
	// posted in, most-recently-active first, excluding ones they've muted —
	// the dashboard "your threads" feed (ADR-0059). Reused by inbox broadening.
	// limit bounds the row count (ADR-0139 list-pagination — the caller passes
	// offset+pageLimit+1 so it can detect "more" without a second query).
	ListParticipatingDiscussions(ctx context.Context, collectiveID, partnerID string, limit int) ([]DiscussionSummary, error)
	// MuteDiscussion / UnmuteDiscussion toggle a partner's mute on a thread.
	// Mute hides it from feeds and silences its notifications (ADR-0059).
	MuteDiscussion(ctx context.Context, collectiveID, partnerID, discussionID string) error
	UnmuteDiscussion(ctx context.Context, partnerID, discussionID string) error
	// StartDiscussion inserts a discussion + its first message + the
	// discussion.message outbox event, atomically.
	StartDiscussion(ctx context.Context, d DiscussionInsert, payloadJSON []byte) error
	// CreateDiscussionShell inserts ONLY the discussions row — no auto first
	// message. Inbound channel-ingest (ADR-0114) uses this so the external
	// message keeps its own author via the normal PostMessage append path,
	// rather than the synthetic owner-authored first message StartDiscussion
	// writes. Exactly one of startedBy / startedByExternal (with its adapter) is
	// set — the one_starter CHECK (ADR-0135).
	CreateDiscussionShell(ctx context.Context, collectiveID, forumID, discussionID, topic, startedBy, startedByExternal, startedByExternalAdapter string, origin inbound.Origin) error
	// GetDiscussion loads one thread summary (joins forum). pgx.ErrNoRows absent.
	GetDiscussion(ctx context.Context, collectiveID, discussionID string) (DiscussionSummary, error)
	// LoadDiscussionForPost returns the fields a post needs to authorize +
	// route. pgx.ErrNoRows when the discussion is absent.
	LoadDiscussionForPost(ctx context.Context, collectiveID, discussionID string) (d DiscussionPostContext, err error)
	// ListMessages returns a discussion's messages in posted order (ascending),
	// either direction (#601, ADR-0141):
	//   - since non-empty (RFC3339): forward/live-poll mode — every message
	//     strictly newer than the cursor, uncapped (naturally small: just
	//     what's new since the last poll).
	//   - since empty: backward mode — the most recent `limit` messages
	//     strictly older than `before` (before="" = no upper bound, i.e. the
	//     initial page load). hasOlder reports whether more exist beyond the
	//     page, so the caller can offer "Load older messages".
	// since and before are mutually exclusive; since wins if both are set.
	ListMessages(ctx context.Context, discussionID, since, before string, limit int) (messages []MessageView, hasOlder bool, err error)
	// LivePollSeconds returns the collective's live-update poll cadence (ADR-0141),
	// a per-collective freshness-vs-load knob. Defaults to 5 if the collective is
	// missing, so a read never fails over a cosmetic setting.
	//
	// Also satisfies internal/notifications.PollCadenceSource (ADR-0179 slice 8):
	// this exact signature is what lets srv.forums, once typed forums.Store,
	// keep structurally satisfying that seam with zero changes there.
	LivePollSeconds(ctx context.Context, collectiveID string) (int, error)
	// PostMessage appends a message, bumps last_activity_at, and emits the
	// discussion.message outbox event, atomically.
	PostMessage(ctx context.Context, m MessageInsert, payloadJSON []byte) error

	// ListForumAgents returns the forum's agent members + their trigger_mode
	// (for subscribe fan-in and mention validation).
	ListForumAgents(ctx context.Context, forumID string) ([]ForumAgentMember, error)
	// LookupAgentsByName resolves @mentioned agent names to agent records so
	// non-member agents can be summoned by mention (ADR-0051 "bring it in").
	// Returns only non-withdrawn agents. Empty names slice returns nil, nil.
	LookupAgentsByName(ctx context.Context, collectiveID string, names []string) ([]ForumAgentMember, error)
	// NotifyTargets returns the partner_ids to notify for a new message:
	// the forum's opt-in subscribers UNION the discussion's prior participants,
	// excluding the author. The @mentioned set is added by the handler.
	NotifyTargets(ctx context.Context, forumID, discussionID, excludePartner string) ([]string, error)
	// MentionedPartnerIDs resolves @handles to (notify, drawIns) — a PURE read.
	// notify = partner_ids to notify (partners + the author's own associates).
	// drawIns = the subset that are the author's OWN associates (ADR-0099 quick
	// intro). Mentions of anyone else's associates (or former members) resolve to
	// nothing. Callers record drawIns via AddDiscussionParticipants AFTER the
	// discussion exists (the row FKs the discussion).
	MentionedPartnerIDs(ctx context.Context, collectiveID string, handles []string, author string) (notify, drawIns []string, err error)
	// AddDiscussionParticipants grants each id read/reply on one discussion (the
	// ADR-0099 draw-in). Idempotent; empty ids is a no-op.
	AddDiscussionParticipants(ctx context.Context, collectiveID, discussionID string, partnerIDs []string, addedBy string) error
	// IsDiscussionParticipant reports whether a member may read/reply on a
	// discussion as a participant: they started it, posted in it, or were
	// drawn in by their introducer's mention (ADR-0099).
	IsDiscussionParticipant(ctx context.Context, collectiveID, discussionID, partnerID string) (bool, error)
	// SlackTarget returns the bound Slack channel + the discussion's thread
	// anchor for the outbound mirror (ADR-0050 §3). channelID "" = not bound.
	SlackTarget(ctx context.Context, discussionID string) (channelID, threadTS string, err error)
	// SetDiscussionSlackThreadTS records the Slack thread anchor created by the
	// first mirrored message, so later messages reply in-thread.
	SetDiscussionSlackThreadTS(ctx context.Context, discussionID, threadTS string) error
	// SetDiscussionStatus updates a discussion's status (e.g. "archived").
	// Used by the ForumAdapter to honour ArchiveThread.
	SetDiscussionStatus(ctx context.Context, discussionID, status string) error
	// MOTDTargets returns every collective that has a motd_forum_id set,
	// together with that forum's id and the id of a collective.admin partner
	// to use as the system post author. Used by the release-announce endpoint.
	// channel, when non-empty, restricts targets to collectives whose own
	// channel column matches — excluding cross-channel stale rows (ADR-0169).
	MOTDTargets(ctx context.Context, channel string) ([]MotdTarget, error)
}

// MotdTarget is one row returned by MOTDTargets.
type MotdTarget struct {
	CollectiveID string
	ForumID      string
	AdminID      string
}

// DiscussionInsert opens a thread: the discussion row + its first message
// share the message's outbox id.
type DiscussionInsert struct {
	DiscussionID string
	CollectiveID string
	ForumID      string
	Topic        string
	StartedBy    string
	MessageID    string
	OutboxID     string
	Body         string
}

// MessageInsert appends one message. Exactly one of AuthorPartner /
// AuthorAgent is set (the store does not enforce — the CHECK constraint does).
type MessageInsert struct {
	MessageID     string
	CollectiveID  string
	DiscussionID  string
	AuthorPartner string // "" when an agent authored
	AuthorAgent   string // "" when a partner authored
	// AuthorExternal carries the external system's author handle (GitHub
	// login, Slack user id) for inbound stubs whose author maps to no Partner
	// — the one_author CHECK accepts external-only authorship (author_status
	// 'unmapped', ADR-0066 §stubs).
	AuthorExternal string
	// Origin records what an inbound message arrived through.
	Origin     inbound.Origin
	Body       string
	ChainDepth int
	OutboxID   string
	// AttributesJSON is the stub's opaque adapter metadata (contract.Metadata
	// .Attributes — e.g. GitHub comment id + parent id for thread topology),
	// stored as the row's attributes jsonb. Nil leaves the column NULL.
	AttributesJSON []byte
}

// DiscussionPostContext is the minimal thread state a post handler authorizes on.
type DiscussionPostContext struct {
	ForumID               string
	ScopeType             string
	IsPrivate             bool
	DiscussionsRestricted bool
	Status                string
}

// ForumAgentMember is an agent participant + how it is invoked. Name + owner
// are carried so the handler can resolve @mentions and attribute invocations.
type ForumAgentMember struct {
	AgentID      string
	AgentName    string
	OwnerPartner string
	TriggerMode  string // mention | subscribe | both
}

// rowScanner is satisfied by both pgx.Row and pgx.Rows. Deliberately
// duplicated from package main's review_store.go — trivial, avoids an import
// across an unrelated domain boundary.
type rowScanner interface {
	Scan(dest ...any) error
}

// nullableStr returns nil for "" (-> SQL NULL) and the string otherwise.
// Deliberately duplicated from package main's ticket_store.go.
func nullableStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

const forumSummarySelect = `
	SELECT f.id::text, f.scope_type, f.scope_id::text, f.slug, f.name,
	       f.description, f.is_private, f.discussions_restricted, f.is_announcement,
	       COALESCE(f.slack_channel_id, ''),
	       (SELECT COUNT(*) FROM discussions d WHERE d.forum_id = f.id),
	       COALESCE((SELECT d.opened_at::text FROM discussions d WHERE d.forum_id = f.id ORDER BY d.opened_at DESC LIMIT 1), ''),
	       f.created_by::text
	FROM forums f`

func scanForumSummary(sc rowScanner) (ForumSummary, error) {
	var v ForumSummary
	if err := sc.Scan(&v.ID, &v.ScopeType, &v.ScopeID, &v.Slug, &v.Name,
		&v.Description, &v.IsPrivate, &v.DiscussionsRestricted, &v.IsAnnouncement,
		&v.SlackChannelID, &v.DiscussionCount, &v.LatestDiscussionAt, &v.CreatedBy); err != nil {
		return ForumSummary{}, err
	}
	return v, nil
}

func (s PgxStore) ListForums(ctx context.Context, collectiveID string) ([]ForumSummary, error) {
	// forumListCap (#601): forums are admin-created channels — a small,
	// domain-bounded list (CONTRIBUTING.md), not a firehose. A defensive cap
	// is the pragmatic fix here, unlike the live-poll message stream this
	// issue was mainly about; full pagination isn't warranted absent evidence
	// any collective is anywhere near this many channels.
	rows, err := s.Pool.Query(ctx, forumSummarySelect+`
		WHERE f.collective_id = $1 AND f.archived_at IS NULL
		ORDER BY f.name
		LIMIT $2`, collectiveID, forumListCap)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ForumSummary{}
	for rows.Next() {
		v, err := scanForumSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgxStore) GetForum(ctx context.Context, collectiveID, forumID string) (ForumSummary, error) {
	row := s.Pool.QueryRow(ctx, forumSummarySelect+` WHERE f.collective_id = $1 AND f.id = $2 AND f.archived_at IS NULL`, collectiveID, forumID)
	return scanForumSummary(row)
}

// started_by is nullable (ADR-0135): a thread opened by an inbound message
// whose author maps to no member records started_by_external instead. LEFT JOIN
// so such threads aren't dropped; the external starter resolves to a member at
// read time in the handler.
const discussionSummarySelect = `
	SELECT d.id::text, d.forum_id::text, f.name, d.topic, COALESCE(d.started_by::text, ''),
	       COALESCE(ps.username, ''), d.status, COALESCE(d.slack_thread_ts, ''),
	       d.opened_at, d.last_activity_at,
	       COALESCE(d.started_by_external, ''), COALESCE(d.started_by_external_adapter, ''),
	       (SELECT COUNT(*) FROM discussion_messages m WHERE m.discussion_id = d.id),
	       d.inbound_personal, COALESCE(d.inbound_owner_id::text, ''),
	       COALESCE(d.inbound_integration_id::text, '')
	FROM discussions d
	JOIN forums   f  ON f.id  = d.forum_id
	LEFT JOIN partners ps ON ps.id = d.started_by`

func scanDiscussionSummary(sc rowScanner) (DiscussionSummary, error) {
	var v DiscussionSummary
	var openedAt, lastActivity time.Time
	if err := sc.Scan(&v.ID, &v.ForumID, &v.ForumName, &v.Topic, &v.StartedBy,
		&v.StartedByUsername, &v.Status, &v.SlackThreadTS, &openedAt, &lastActivity,
		&v.StartedByExternal, &v.StartedByExternalAdapter, &v.MessageCount,
		&v.ExternalOrigin.Personal, &v.ExternalOrigin.OwnerPartnerID, &v.ExternalOrigin.IntegrationID); err != nil {
		return DiscussionSummary{}, err
	}
	v.ExternalOrigin.At = openedAt
	v.OpenedAt = openedAt.UTC().Format(time.RFC3339)
	v.LastActivityAt = lastActivity.UTC().Format(time.RFC3339)
	return v, nil
}

func (s PgxStore) ListDiscussions(ctx context.Context, collectiveID, forumID string) ([]DiscussionSummary, error) {
	rows, err := s.Pool.Query(ctx, discussionSummarySelect+`
		WHERE d.collective_id = $1 AND d.forum_id = $2 AND f.archived_at IS NULL
		ORDER BY d.last_activity_at DESC LIMIT 200`, collectiveID, forumID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DiscussionSummary{}
	for rows.Next() {
		v, err := scanDiscussionSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgxStore) ListParticipatingDiscussions(ctx context.Context, collectiveID, partnerID string, limit int) ([]DiscussionSummary, error) {
	rows, err := s.Pool.Query(ctx, discussionSummarySelect+`
		WHERE d.collective_id = $1
		  AND f.archived_at IS NULL
		  AND (d.started_by = $2
		       OR EXISTS (SELECT 1 FROM discussion_messages m2
		                  WHERE m2.discussion_id = d.id AND m2.author_partner = $2)
		       OR EXISTS (SELECT 1 FROM discussion_participants dp
		                  WHERE dp.discussion_id = d.id AND dp.partner_id = $2))
		  AND NOT EXISTS (SELECT 1 FROM muted_discussions mu
		                  WHERE mu.discussion_id = d.id AND mu.partner_id = $2)
		ORDER BY d.last_activity_at DESC LIMIT $3`, collectiveID, partnerID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DiscussionSummary{}
	for rows.Next() {
		v, err := scanDiscussionSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgxStore) MuteDiscussion(ctx context.Context, collectiveID, partnerID, discussionID string) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO muted_discussions (collective_id, partner_id, discussion_id)
		VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, collectiveID, partnerID, discussionID)
	return err
}

func (s PgxStore) UnmuteDiscussion(ctx context.Context, partnerID, discussionID string) error {
	_, err := s.Pool.Exec(ctx, `
		DELETE FROM muted_discussions WHERE partner_id = $1 AND discussion_id = $2`, partnerID, discussionID)
	return err
}

func (s PgxStore) GetDiscussion(ctx context.Context, collectiveID, discussionID string) (DiscussionSummary, error) {
	row := s.Pool.QueryRow(ctx, discussionSummarySelect+` WHERE d.collective_id = $1 AND d.id = $2 AND f.archived_at IS NULL`, collectiveID, discussionID)
	return scanDiscussionSummary(row)
}

func (s PgxStore) LoadDiscussionForPost(ctx context.Context, collectiveID, discussionID string) (DiscussionPostContext, error) {
	var d DiscussionPostContext
	err := s.Pool.QueryRow(ctx, `
		SELECT d.forum_id::text, f.scope_type, f.is_private, f.discussions_restricted, d.status
		FROM discussions d JOIN forums f ON f.id = d.forum_id
		WHERE d.collective_id = $1 AND d.id = $2 AND f.archived_at IS NULL
	`, collectiveID, discussionID).Scan(&d.ForumID, &d.ScopeType, &d.IsPrivate, &d.DiscussionsRestricted, &d.Status)
	return d, err
}

func (s PgxStore) StartDiscussion(ctx context.Context, d DiscussionInsert, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO discussions (id, collective_id, forum_id, topic, started_by)
		VALUES ($1, $2, $3, $4, $5)
	`, d.DiscussionID, d.CollectiveID, d.ForumID, d.Topic, d.StartedBy); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO discussion_messages (id, collective_id, discussion_id, author_partner, body, chain_depth, outbox_id)
		VALUES ($1, $2, $3, $4, $5, 0, $6)
	`, d.MessageID, d.CollectiveID, d.DiscussionID, d.StartedBy, d.Body, d.OutboxID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, d.OutboxID, d.CollectiveID, "discussion.message", payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// CreateDiscussionShell inserts only the discussions row (ADR-0114). Unlike
// StartDiscussion it writes no first message and no outbox event — the inbound
// message that triggered the open is appended separately via PostMessage so it
// keeps its external author.
func (s PgxStore) CreateDiscussionShell(ctx context.Context, collectiveID, forumID, discussionID, topic, startedBy, startedByExternal, startedByExternalAdapter string, origin inbound.Origin) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO discussions (id, collective_id, forum_id, topic, started_by, started_by_external, started_by_external_adapter,
		  inbound_integration_id, inbound_personal, inbound_owner_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, discussionID, collectiveID, forumID, topic,
		nullableStr(startedBy), nullableStr(startedByExternal), nullableStr(startedByExternalAdapter),
		nullableStr(origin.IntegrationID), origin.Personal, nullableStr(origin.OwnerPartnerID))
	return err
}

func (s PgxStore) PostMessage(ctx context.Context, m MessageInsert, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := appendMessage(ctx, tx, m, payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// execer is the part of pgx.Tx that appendMessage needs, so the order of its
// statements is testable without a database.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// appendMessage writes one message inside the caller's transaction.
//
// The live update asks for messages posted after the newest one it shows, so
// within a discussion posted_at must follow commit order. Updating the
// discussion first locks its row until commit, which makes posts to it take
// turns, and posted_at is then the clock time under that lock. The column
// default, now(), is when the transaction began, possibly before a message
// that has already committed.
func appendMessage(ctx context.Context, tx execer, m MessageInsert, payloadJSON []byte) error {
	if _, err := tx.Exec(ctx,
		`UPDATE discussions SET last_activity_at = now() WHERE id = $1`, m.DiscussionID); err != nil {
		return err
	}

	var authorPartner, authorAgent, authorExternal *string
	if m.AuthorPartner != "" {
		authorPartner = &m.AuthorPartner
	}
	if m.AuthorAgent != "" {
		authorAgent = &m.AuthorAgent
	}
	if m.AuthorExternal != "" {
		authorExternal = &m.AuthorExternal
	}
	authorStatus := "mapped"
	if authorPartner == nil && authorAgent == nil {
		authorStatus = "unmapped"
	}
	var attrs any
	if len(m.AttributesJSON) > 0 {
		attrs = m.AttributesJSON
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO discussion_messages
		  (id, collective_id, discussion_id, author_partner, author_agent, author_external, author_status, body, chain_depth, outbox_id, attributes,
		   inbound_integration_id, inbound_personal, inbound_owner_id, posted_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, clock_timestamp())
	`, m.MessageID, m.CollectiveID, m.DiscussionID, authorPartner, authorAgent, authorExternal, authorStatus, m.Body, m.ChainDepth, m.OutboxID, attrs,
		nullableStr(m.Origin.IntegrationID), m.Origin.Personal, nullableStr(m.Origin.OwnerPartnerID)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, m.OutboxID, m.CollectiveID, "discussion.message", payloadJSON); err != nil {
		return err
	}
	return nil
}

const messageScanSelect = `
	SELECT m.id::text, COALESCE(m.author_partner::text, ''), COALESCE(pp.username, ''),
	       COALESCE(m.author_agent::text, ''), COALESCE(a.name, ''),
	       COALESCE(m.author_external, ''),
	       m.body, m.chain_depth, m.posted_at,
	       m.inbound_personal, COALESCE(m.inbound_owner_id::text, ''),
	       COALESCE(a.owner_partner::text, ''), COALESCE(ap.username, ''),
	       COALESCE(a.owner_scope, ''),
	       COALESCE(m.inbound_integration_id::text, '')
	FROM discussion_messages m
	LEFT JOIN partners pp ON pp.id = m.author_partner
	LEFT JOIN agents   a  ON a.id  = m.author_agent
	LEFT JOIN partners ap ON ap.id = a.owner_partner
`

func scanMessages(rows pgx.Rows) ([]MessageView, error) {
	defer rows.Close()
	out := []MessageView{}
	for rows.Next() {
		var v MessageView
		var postedAt time.Time
		var ownerPartner, ownerUsername, ownerScope string
		if err := rows.Scan(&v.ID, &v.AuthorPartner, &v.AuthorUsername,
			&v.AuthorAgent, &v.AuthorAgentName, &v.AuthorExternal, &v.Body, &v.ChainDepth, &postedAt,
			&v.ExternalOrigin.Personal, &v.ExternalOrigin.OwnerPartnerID,
			&ownerPartner, &ownerUsername, &ownerScope, &v.ExternalOrigin.IntegrationID); err != nil {
			return nil, err
		}
		v.ExternalOrigin.At = postedAt
		v.postedAt = postedAt.UTC()
		v.PostedAt = v.postedAt.Format(time.RFC3339)
		if v.AuthorAgent != "" {
			sg := safeguards.ApplySafeguards(safeguards.Agent{
				ID: v.AuthorAgent, Name: v.AuthorAgentName,
				OwnerPartner: ownerPartner, OwnerUsername: ownerUsername, OwnerScope: ownerScope,
			})
			v.Safeguards = &sg
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgxStore) ListMessages(ctx context.Context, discussionID, since, before string, limit int) ([]MessageView, bool, error) {
	if since != "" {
		// Forward/live-poll mode: everything strictly newer than the cursor,
		// ascending, uncapped (naturally small — just what's new). Tie-break
		// by id so equal timestamps order deterministically (ADR-0141).
		rows, err := s.Pool.Query(ctx, messageScanSelect+`
			WHERE m.discussion_id = $1 AND m.posted_at > $2::timestamptz
			ORDER BY m.posted_at, m.id
		`, discussionID, since)
		if err != nil {
			return nil, false, err
		}
		out, err := scanMessages(rows)
		return out, false, err
	}
	// Backward/initial mode (#601): the most recent `limit` messages strictly
	// older than `before` (""  = no upper bound, i.e. the initial page load).
	// Fetch limit+1 DESC to detect more without a second COUNT query — the
	// same trick admin_http.go/contractor_cards.go use — then trim the tail
	// (DESC order puts the oldest, extra row last) and reverse to ascending.
	rows, err := s.Pool.Query(ctx, messageScanSelect+`
		WHERE m.discussion_id = $1 AND ($2 = '' OR m.posted_at < $2::timestamptz)
		ORDER BY m.posted_at DESC, m.id DESC
		LIMIT $3
	`, discussionID, before, limit+1)
	if err != nil {
		return nil, false, err
	}
	out, err := scanMessages(rows)
	if err != nil {
		return nil, false, err
	}
	hasOlder := len(out) > limit
	if hasOlder {
		out = out[:limit]
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, hasOlder, nil
}

func (s PgxStore) LivePollSeconds(ctx context.Context, collectiveID string) (int, error) {
	var secs int
	err := s.Pool.QueryRow(ctx,
		`SELECT live_poll_seconds FROM collectives WHERE id = $1`, collectiveID).Scan(&secs)
	if errors.Is(err, pgx.ErrNoRows) {
		return 5, nil // cosmetic setting — never fail a read over it
	}
	if err != nil {
		return 0, err
	}
	return secs, nil
}

func (s PgxStore) ListForumAgents(ctx context.Context, forumID string) ([]ForumAgentMember, error) {
	// COALESCE owner_partner (ADR-0094/0095): a collective-owned member (the
	// seeded joke TEMPLATE binding) has a NULL owner — an un-COALESCE'd scan
	// errors and silently kills every agent reaction on the forum.
	rows, err := s.Pool.Query(ctx, `
		SELECT dm.agent_id::text, a.name, COALESCE(a.owner_partner::text, ''), COALESCE(dm.trigger_mode, 'mention')
		FROM discussion_members dm
		JOIN agents a ON a.id = dm.agent_id
		WHERE dm.forum_id = $1 AND dm.agent_id IS NOT NULL
	`, forumID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ForumAgentMember{}
	for rows.Next() {
		var m ForumAgentMember
		if err := rows.Scan(&m.AgentID, &m.AgentName, &m.OwnerPartner, &m.TriggerMode); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s PgxStore) LookupAgentsByName(ctx context.Context, collectiveID string, names []string) ([]ForumAgentMember, error) {
	if len(names) == 0 {
		return nil, nil
	}
	// Templates are never summonable (ADR-0095 — the mould, not a cast); a
	// template only speaks in a forum through an explicit member binding.
	rows, err := s.Pool.Query(ctx, `
		SELECT a.id::text, a.name, COALESCE(a.owner_partner::text, ''), 'mention'
		FROM agents a
		WHERE a.collective_id = $1 AND a.name = ANY($2) AND a.withdrawn_at IS NULL
		  AND NOT a.is_template
	`, collectiveID, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ForumAgentMember{}
	for rows.Next() {
		var m ForumAgentMember
		if err := rows.Scan(&m.AgentID, &m.AgentName, &m.OwnerPartner, &m.TriggerMode); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s PgxStore) SlackTarget(ctx context.Context, discussionID string) (channelID, threadTS string, err error) {
	var ch, ts *string
	err = s.Pool.QueryRow(ctx, `
		SELECT f.slack_channel_id, d.slack_thread_ts
		FROM discussions d JOIN forums f ON f.id = d.forum_id
		WHERE d.id = $1 AND f.archived_at IS NULL
	`, discussionID).Scan(&ch, &ts)
	if err != nil {
		return "", "", err
	}
	if ch != nil {
		channelID = *ch
	}
	if ts != nil {
		threadTS = *ts
	}
	return channelID, threadTS, nil
}

func (s PgxStore) SetDiscussionStatus(ctx context.Context, discussionID, status string) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE discussions SET status = $1 WHERE id = $2`, status, discussionID)
	return err
}

// MOTDTargets returns one row per collective that has motd_forum_id set, pairing
// the forum id with the first collective.admin partner id (used as the system
// post author). Collectives with no admin (should not occur in a properly
// provisioned state) are silently excluded. When channel is non-empty, rows
// whose channel column doesn't match are excluded too (ADR-0169) — a
// collective's channel is reconciled on every deploy, so a mismatch here
// means the row is stale for this box (e.g. left behind by a pre-split
// restore) rather than genuinely owned by it.
func (s PgxStore) MOTDTargets(ctx context.Context, channel string) ([]MotdTarget, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT c.id::text, c.motd_forum_id::text,
		       (SELECT ra.partner_id::text
		        FROM role_assignments ra
		        JOIN roles r ON r.id = ra.role_id
		        WHERE r.slug = 'collective.admin' AND r.collective_id IS NULL
		          AND ra.scope_type = 'collective' AND ra.scope_id = c.id
		        LIMIT 1) AS admin_id
		FROM collectives c
		WHERE c.motd_forum_id IS NOT NULL
		  AND ($1 = '' OR c.channel = $1)
	`, channel)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MotdTarget
	for rows.Next() {
		var t MotdTarget
		var adminID *string
		if err := rows.Scan(&t.CollectiveID, &t.ForumID, &adminID); err != nil {
			return nil, err
		}
		if adminID == nil {
			continue // no admin yet — skip this collective
		}
		t.AdminID = *adminID
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s PgxStore) SetDiscussionSlackThreadTS(ctx context.Context, discussionID, threadTS string) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE discussions SET slack_thread_ts = $1 WHERE id = $2 AND slack_thread_ts IS NULL`,
		threadTS, discussionID)
	return err
}

func (s PgxStore) NotifyTargets(ctx context.Context, forumID, discussionID, excludePartner string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT partner_id::text FROM (
		  SELECT partner_id FROM discussion_members
		   WHERE forum_id = $1 AND partner_id IS NOT NULL AND subscribed = true
		  UNION
		  SELECT author_partner AS partner_id FROM discussion_messages
		   WHERE discussion_id = $2 AND author_partner IS NOT NULL
		  UNION
		  SELECT partner_id FROM discussion_participants
		   WHERE discussion_id = $2
		) targets
		WHERE partner_id::text <> $3
	`, forumID, discussionID, excludePartner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// MentionedPartnerIDs is a PURE read: it resolves @handles to (notify, drawIns).
// notify = everyone to notify (partners + the author's own associates). drawIns
// = the subset that are the author's OWN associates (ADR-0099 quick intro) — the
// callers record these as discussion_participants via AddDiscussionParticipants
// AFTER the discussion exists (the draw-in row FKs the discussion, so it cannot
// be written before StartDiscussion commits).
func (s PgxStore) MentionedPartnerIDs(ctx context.Context, collectiveID string, handles []string, author string) (notify, drawIns []string, err error) {
	if len(handles) == 0 {
		return nil, nil, nil
	}
	// The introducer comparison needs a UUID; agent-authored messages carry no
	// partner author, so they can never draw an associate in (nil never matches).
	authorUUID := author
	if _, perr := uuid.Parse(author); perr != nil {
		authorUUID = "00000000-0000-0000-0000-000000000000"
	}
	// handles arrive lower-cased from parseMentions; match case-insensitively.
	// Standing per ADR-0099: live associate edge → associate; removed edge with
	// no approved nomination → former; else partner.
	rows, err := s.Pool.Query(ctx, `
		SELECT p.id::text,
		       EXISTS (SELECT 1 FROM network_membership nm
		               WHERE nm.collective_id = $1 AND nm.member_partner_id = p.id
		                 AND nm.tier = 'associate' AND nm.status = 'active') AS is_associate,
		       EXISTS (SELECT 1 FROM network_membership nm
		               WHERE nm.collective_id = $1 AND nm.member_partner_id = p.id
		                 AND nm.introducer_partner_id = $4::uuid
		                 AND nm.tier = 'associate' AND nm.status = 'active') AS mine,
		       (EXISTS (SELECT 1 FROM network_membership nm
		                WHERE nm.collective_id = $1 AND nm.member_partner_id = p.id AND nm.tier = 'associate')
		        AND NOT EXISTS (SELECT 1 FROM nominations n
		                WHERE n.collective_id = $1 AND n.associate_partner_id = p.id AND n.status = 'approved')) AS ever_associate
		FROM partners p
		WHERE p.collective_id = $1 AND lower(p.username) = ANY($2) AND p.id::text <> $3
	`, collectiveID, handles, author, authorUUID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	notify = []string{}
	for rows.Next() {
		var id string
		var isAssociate, mine, everAssociate bool
		if err := rows.Scan(&id, &isAssociate, &mine, &everAssociate); err != nil {
			return nil, nil, err
		}
		switch {
		case isAssociate && mine:
			notify = append(notify, id)
			drawIns = append(drawIns, id)
		case isAssociate, everAssociate && !isAssociate:
			// someone else's associate, or a former member — silent no-op
		default:
			notify = append(notify, id)
		}
	}
	return notify, drawIns, rows.Err()
}

// AddDiscussionParticipants records the ADR-0099 quick-intro draw-in: each id
// gains read/reply on this one discussion. Idempotent; called AFTER the
// discussion exists. Empty ids is a no-op (e.g. agent-authored messages).
func (s PgxStore) AddDiscussionParticipants(ctx context.Context, collectiveID, discussionID string, partnerIDs []string, addedBy string) error {
	for _, id := range partnerIDs {
		if _, err := s.Pool.Exec(ctx, `
			INSERT INTO discussion_participants (collective_id, partner_id, discussion_id, added_by)
			VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING
		`, collectiveID, id, discussionID, addedBy); err != nil {
			return err
		}
	}
	return nil
}

func (s PgxStore) IsDiscussionParticipant(ctx context.Context, collectiveID, discussionID, partnerID string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM discussions d
		               WHERE d.id = $2 AND d.collective_id = $1 AND d.started_by = $3::uuid)
		    OR EXISTS (SELECT 1 FROM discussion_messages m
		               WHERE m.discussion_id = $2 AND m.author_partner = $3::uuid)
		    OR EXISTS (SELECT 1 FROM discussion_participants dp
		               WHERE dp.discussion_id = $2 AND dp.partner_id = $3::uuid)
	`, collectiveID, discussionID, partnerID).Scan(&ok)
	return ok, err
}
