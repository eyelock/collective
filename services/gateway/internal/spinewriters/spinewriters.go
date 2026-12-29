// Package spinewriters implements the gateway's adapter SpineWriter
// interfaces (ADR-0066 Slice E inbound path) — moved out of package main's
// spine_writers.go (ADR-0179 Tier 2 slice 1).
//
// When an external adapter receives an event (Slack message, GitHub issue
// edit), it calls into a SpineWriter to record the event into the spine.
// These implementations resolve the spine record from the binding tables
// and write minimal stub rows.
//
// Identity reconciliation: AuthorExternal is matched against the channels
// table (Slice D) so an inbound event from a Partner-linked GitHub login
// or Slack user id is attributed to that Partner. Unmatched authors are
// written with author_status='unmapped'.
//
// Bindings/Forums/Tickets/InboundResolver are narrow, locally-defined
// mirrors of package main's bindingStore/forumStore/ticketStore/
// inboundResolver (which carry much more than this domain needs) —
// package main adapters (spine_writers_*_adapter.go) adapt between them,
// same shape as internal/safeguards's AccessResolver. Echos is imported
// directly since internal/echo.Store is already an exported leaf interface
// (no adapter needed).
package spinewriters

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/domain/contract"
	disc "github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/services/gateway/internal/echo"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

// InboundResolver looks up Partner mappings and binding targets for
// inbound webhook events. Implemented by internal/inbound.PgxResolver
// (structurally, no adapter needed); testable seam. Moved as-is from
// package main's spine_writers.go — this is spine_writers' own interface,
// not borrowed from another domain.
type InboundResolver interface {
	// ResolvePartnerByChannel returns the Partner ID for a given external
	// identity. Returns ("", nil) when no mapping exists (author_status='unmapped').
	ResolvePartnerByChannel(ctx context.Context, collectiveID, channelType, address string, via inbound.Via) (partnerID string, err error)
	// ResolveExternalAuthors batch-resolves unmapped external handles to members
	// for read-time attribution — the chokepoint for late-linked identities
	// (ADR-0135).
	ResolveExternalAuthors(ctx context.Context, collectiveID string, refs []inbound.ExternalAuthorRef) (map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor, error)
	// ResolveDiscussionBindingByExternalRef returns the spine discussion id
	// for a binding's external_ref. Returns ("", nil) when no binding matches.
	ResolveDiscussionBindingByExternalRef(ctx context.Context, collectiveID, adapterType, externalRef string, via inbound.Via) (discussionID string, err error)
	// ResolveForumBindingByExternalRef returns the forum id (and its integration
	// instance) a channel is bound to via a scope_type='forum' binding — the
	// channel-ingest target when no discussion binding matches (ADR-0114).
	// Returns ("", nil, nil) when the channel is bound to no forum.
	ResolveForumBindingByExternalRef(ctx context.Context, collectiveID, adapterType, externalRef string, via inbound.Via) (forumID string, partnerIntegrationID *string, err error)
	// ResolveTaskBindingByExternalRef returns the ticket id for a binding.
	ResolveTaskBindingByExternalRef(ctx context.Context, collectiveID, adapterType, externalRef string, via inbound.Via) (ticketID string, err error)
}

// CommentProofs checks whether a new comment is the line that proves a handle.
// Implemented by internal/identityproof.PgxStore.
type CommentProofs interface {
	ProveByComment(ctx context.Context, collectiveID, adapter, sender, body string, via inbound.Via) (matched bool, err error)
}

// BindingsWriter is the narrow subset of package main's bindingStore
// spine_writers needs: materialising the channel-ingest anchor binding
// (ADR-0114) so replies thread to a discussion opened from an inbound
// top-level message.
type BindingsWriter interface {
	CreateDiscussionBinding(ctx context.Context, collectiveID, scopeType, scopeID, adapterType, externalRef string, isPrimary bool, partnerIntegrationID, containerID *string, containerProvisioned bool) (string, error)
}

// MessageInsert mirrors package main's forum_store.go messageInsert — only
// the fields spine_writers populates (AuthorAgent is always "" on the
// inbound path, so it's omitted here; the package main adapter fills it in
// as the zero value when converting back).
type MessageInsert struct {
	MessageID      string
	CollectiveID   string
	DiscussionID   string
	AuthorPartner  string
	AuthorExternal string
	Body           string
	ChainDepth     int
	OutboxID       string
	AttributesJSON []byte
	Origin         inbound.Origin
}

// ForumsWriter is the narrow subset of package main's forumStore
// spine_writers needs. LoadDiscussionForPost and GetForum are narrowed to
// return only the single field spine_writers reads (ForumID / CreatedBy)
// rather than crossing the package-main boundary with the full unexported
// discussionPostContext / ForumSummary structs.
type ForumsWriter interface {
	// LoadDiscussionForPost resolves the forum a discussion belongs to.
	LoadDiscussionForPost(ctx context.Context, collectiveID, discussionID string) (forumID string, err error)
	NotifyTargets(ctx context.Context, forumID, discussionID, excludePartner string) ([]string, error)
	MentionedPartnerIDs(ctx context.Context, collectiveID string, handles []string, author string) (notify, drawIns []string, err error)
	PostMessage(ctx context.Context, m MessageInsert, payloadJSON []byte) error
	AddDiscussionParticipants(ctx context.Context, collectiveID, discussionID string, partnerIDs []string, addedBy string) error
	// GetForum resolves a forum's owner — the started_by fallback when an
	// inbound channel-ingest message has no mappable author.
	GetForum(ctx context.Context, collectiveID, forumID string) (createdBy string, err error)
	CreateDiscussionShell(ctx context.Context, collectiveID, forumID, discussionID, topic, startedBy, startedByExternal, startedByExternalAdapter string, origin inbound.Origin) error
	SetDiscussionStatus(ctx context.Context, discussionID, status string) error
}

// CommentInsert mirrors package main's ticket_store.go commentInsert — only
// the fields spine_writers populates (AuthorAgent is always "" on the
// inbound path).
type CommentInsert struct {
	CommentID      string
	TicketID       string
	CollectiveID   string
	AuthorPartner  string
	AuthorExternal string
	Body           string
	OutboxID       string
	ExternalRef    string
	InboundAdapter string
	Origin         inbound.Origin
}

// CommentSelector names the stored comment an inbound edit or delete may
// change: one on the ticket the delivery resolves to.
type CommentSelector struct {
	CollectiveID string
	TicketID     string
	ExternalRef  string
	Adapter      string
	// Personal restricts the change to comments that arrived through
	// IntegrationID.
	Personal      bool
	IntegrationID string
}

// TicketsWriter is the narrow subset of package main's ticketStore
// spine_writers needs. UpdateTicket is narrowed to take just the Status
// pointer spine_writers ever sets, rather than the full unexported
// ticketUpdate struct.
type TicketsWriter interface {
	AddComment(ctx context.Context, c CommentInsert, payloadJSON []byte) error
	UpdateCommentByExternalRef(ctx context.Context, sel CommentSelector, newBody string) error
	TombstoneCommentByExternalRef(ctx context.Context, sel CommentSelector) error
	UpdateTicket(ctx context.Context, collectiveID, ticketID string, status *string, outboxID string, payloadJSON []byte) error
}

// Deps holds exactly the dependencies spine_writers needs. Echos is the
// already-exported internal/echo.Store leaf interface, imported directly —
// no adapter needed.
type Deps struct {
	Logger          *slog.Logger
	Echos           echo.Store
	Bindings        BindingsWriter
	Forums          ForumsWriter
	Tickets         TicketsWriter
	InboundResolver InboundResolver
	Proofs          CommentProofs // nil checks no comment
}

// isProofLine reports whether a new comment is a line proving a handle, proving
// it if so. Such a comment is not posted into Collective.
func (d Deps) isProofLine(ctx context.Context, collectiveID, adapter, sender, body string, via inbound.Via) (bool, error) {
	if d.Proofs == nil {
		return false, nil
	}
	return d.Proofs.ProveByComment(ctx, collectiveID, inbound.IdentityAdapter(adapter), sender, body, via)
}

// mapSender returns the member an inbound sender is attributed to, or "" when
// nobody has proven the handle on the delivery's integration, or that
// integration may not map it.
func (d Deps) mapSender(ctx context.Context, collectiveID, adapter, address string, via inbound.Via) string {
	partnerID, _ := d.InboundResolver.ResolvePartnerByChannel(ctx, collectiveID, inbound.IdentityAdapter(adapter), address, via)
	if !via.Origin().MayMap(partnerID) {
		return ""
	}
	return partnerID
}

// DiscussionWriter implements domain/discussion.SpineWriter against the
// gateway's existing forum tables.
type DiscussionWriter struct {
	Deps
	CollectiveID string
	ChannelType  string // "slack" | "email" | "github-discussions" — for identity lookup
	Via          inbound.Via
}

func (w *DiscussionWriter) AppendStub(ctx context.Context, stub disc.SpineStub) error {
	// Echo suppression: our own outbound mirror fires the external system's
	// webhook right back at us (GitHub `discussion`/`discussion_comment`
	// created). The fanout recorded thread_ref:message_ref on send — a match
	// here is our own content, not a new inbound stub. (Slack's dispatcher
	// pre-filters with its channel:ts shape before reaching this writer.)
	if w.Echos != nil && stub.ExternalRef.MessageRef != "" {
		echoRef := stub.ExternalRef.ThreadRef + ":" + stub.ExternalRef.MessageRef
		if dup, _ := w.Echos.IsOutboundEcho(ctx, w.CollectiveID, w.ChannelType, echoRef); dup {
			return nil
		}
	}
	// A proof line is checked before the binding lookup, so any discussion the
	// webhook covers will do. Only a comment counts, never a discussion's body.
	if w.ChannelType == "github-discussions" && isCommentRef(stub.ExternalRef.MessageRef) {
		matched, err := w.isProofLine(ctx, w.CollectiveID, w.ChannelType, stub.AuthorExternal, stub.Body, w.Via)
		if err != nil || matched {
			return err
		}
	}
	// Resolve which discussion this event targets via the binding's external_ref.
	// stub.ExternalRef.ThreadRef holds the adapter's thread id (Slack channel+ts, etc).
	discussionID, _ := w.InboundResolver.ResolveDiscussionBindingByExternalRef(
		ctx, w.CollectiveID, w.ChannelType, stub.ExternalRef.ThreadRef, w.Via)
	if discussionID == "" {
		// No discussion binding. A TOP-LEVEL message in a forum-bound channel
		// opens a new discussion (channel-ingest, ADR-0114); anything else still
		// drops. The new discussion id falls through to the append below so the
		// message is written with its external author preserved.
		opened, err := w.openDiscussionFromInbound(ctx, stub)
		if err != nil {
			return err
		}
		if opened == "" {
			w.Logger.Warn("inbound: no binding for external thread",
				"adapter", w.ChannelType, "thread_ref", stub.ExternalRef.ThreadRef)
			return nil
		}
		discussionID = opened
	}

	// Identity reconciliation: try to map AuthorExternal → Partner.
	authorPartner := w.mapSender(ctx, w.CollectiveID, w.ChannelType, stub.AuthorExternal, w.Via)

	// Use the existing forums.PostMessage path so the spine stays consistent.
	// Stub bodies are stored as-is; full content lives in the external system.
	forumID, err := w.Forums.LoadDiscussionForPost(ctx, w.CollectiveID, discussionID)
	if err != nil {
		return err
	}
	// Adapter metadata (thread topology — e.g. GitHub comment id + parent id)
	// persists as the row's attributes jsonb: captured now, rendered later.
	var attrsJSON []byte
	if stub.Metadata != nil && len(stub.Metadata.Attributes) > 0 {
		attrsJSON, _ = json.Marshal(stub.Metadata.Attributes)
	}
	// Build the discussion.message event so inbound messages (incl. Slack sync)
	// project into discussion_message_events and notify subscribers — same payload
	// shape as agent-authored posts (postForumMessage). An empty `{}` here dead-
	// letters in the logger ("missing required discussion fields"), silently
	// dropping every inbound notification. authorPartner is "" for an unmapped
	// external author, which excludes no one from notification.
	messageID := newUUID()
	outboxID := newUUID()
	recipients, err := w.Forums.NotifyTargets(ctx, forumID, discussionID, authorPartner)
	if err != nil {
		return err
	}
	mentioned, drawIns, _ := w.Forums.MentionedPartnerIDs(ctx, w.CollectiveID, parseMentions(stub.Body), authorPartner)
	payload := buildMessageEventPayload(outboxID, w.CollectiveID, discussionID, messageID, stub.Body, recipients, mentioned)
	if err := w.Forums.PostMessage(ctx, MessageInsert{
		MessageID:     messageID,
		CollectiveID:  w.CollectiveID,
		DiscussionID:  discussionID,
		AuthorPartner: authorPartner,
		// Unmapped externals keep their handle: the one_author CHECK accepts
		// external-only authorship, and the thread renders the handle with an
		// "external" pill instead of 500ing on an authorless insert.
		AuthorExternal: stub.AuthorExternal,
		Body:           stub.Body,
		ChainDepth:     0,
		OutboxID:       outboxID,
		AttributesJSON: attrsJSON,
		Origin:         w.Via.Origin(),
	}, payload); err != nil {
		return err
	}
	// Draw @-mentioned members into the thread so they follow it, mirroring the
	// canonical post path. Best-effort: a failure here only costs follow state.
	_ = w.Forums.AddDiscussionParticipants(ctx, w.CollectiveID, discussionID, drawIns, authorPartner)
	return nil
}

// openDiscussionFromInbound handles channel-ingest (ADR-0114): a TOP-LEVEL
// inbound message in a channel bound to a forum (scope_type='forum') opens a
// NEW discussion in that forum, materialises its anchor binding so replies
// thread to it, and returns the new discussion id. The caller then falls
// through to its normal append path, so the message keeps its external author.
//
// Returns ("", nil) — caller drops, preserving pre-feature behaviour — when the
// message is NOT top-level (a reply to an untracked thread must not spawn a
// discussion) or the container is bound to no forum.
//
// All writes are store-level (CreateDiscussionShell + the caller's
// forums.PostMessage), NEVER the outbound fanout, so the message is not echoed
// straight back into the source channel.
func (w *DiscussionWriter) openDiscussionFromInbound(ctx context.Context, stub disc.SpineStub) (string, error) {
	forumRef, containerRef, ok := w.channelIngestRef(stub)
	if !ok {
		return "", nil
	}

	// The container (Slack channel / GitHub Discussions category) must be
	// bound to a forum.
	forumID, integ, err := w.InboundResolver.ResolveForumBindingByExternalRef(
		ctx, w.CollectiveID, w.ChannelType, forumRef, w.Via)
	if err != nil {
		return "", err
	}
	if forumID == "" {
		return "", nil
	}

	// started_by: the external author when it maps to a member; otherwise
	// PRESERVE the external starter (ADR-0135) so the thread reads as whoever
	// actually opened it — resolved to a member at read time if they link their
	// identity later. (This used to fall back to the forum owner, misattributing
	// every unmapped inbound thread as "started by" the forum's creator.) The
	// truly-authorless case still degrades to the forum owner, so the
	// one_starter CHECK always has exactly one starter.
	startedBy := w.mapSender(ctx, w.CollectiveID, w.ChannelType, stub.AuthorExternal, w.Via)
	startedByExternal, startedByExternalAdapter := "", ""
	if startedBy == "" {
		if stub.AuthorExternal != "" {
			startedByExternal = stub.AuthorExternal
			startedByExternalAdapter = w.ChannelType
		} else {
			createdBy, ferr := w.Forums.GetForum(ctx, w.CollectiveID, forumID)
			if ferr != nil {
				return "", ferr
			}
			startedBy = createdBy
		}
	}

	discussionID := newUUID()
	if err := w.Forums.CreateDiscussionShell(
		ctx, w.CollectiveID, forumID, discussionID, firstLine(stub.Body),
		startedBy, startedByExternal, startedByExternalAdapter, w.Via.Origin()); err != nil {
		return "", err
	}

	// Materialise the anchor so replies (same thread ref: Slack channel:ts,
	// GitHub owner/repo/number) resolve to THIS discussion. isPrimary MUST be
	// false — the forum's primary binding is untouched. containerID is the
	// forum-binding key (Slack bare channel / GitHub category ref), mirroring
	// the outbound fanout's materialise call shape (binding_fanout.go).
	// Best-effort like the fanout: a failure here only costs reply-threading,
	// so warn rather than fail the message write.
	if w.Bindings != nil {
		container := containerRef
		if _, berr := w.Bindings.CreateDiscussionBinding(
			ctx, w.CollectiveID, "discussion", discussionID, w.ChannelType,
			stub.ExternalRef.ThreadRef, false, integ, &container, false); berr != nil {
			w.Logger.Warn("inbound: anchor materialise failed",
				"err", berr, "adapter", w.ChannelType, "discussion", discussionID)
		}
	}
	return discussionID, nil
}

// channelIngestRef reports whether stub is a TOP-LEVEL inbound message
// eligible to open a new discussion (ADR-0114). When it is, it also returns
// the forum-binding lookup key (forumRef, passed to
// ResolveForumBindingByExternalRef) and the container id to persist on the
// materialised anchor binding (containerRef).
//
//   - Slack: ThreadRef is "channel:ts", where ts also equals MessageRef for a
//     top-level post (so ThreadRef == channel:MessageRef) but equals the
//     parent's ts for a reply. forumRef is the full ThreadRef (matching the
//     pre-existing lookup shape); containerRef is the bare channel.
//   - GitHub Discussions: ThreadRef is "owner/repo/number" (no colon) and
//     never carries the category, so top-level is identified instead by
//     MessageRef's "discussion:" prefix (the discussion body itself, set only
//     on the `discussion created` webhook — a reply is "comment:..."). Both
//     forumRef and containerRef are the category ref ("owner/repo#categoryId"
//     — the binding picker's shape), which rides in via stub.Metadata since
//     no ExternalRef field carries it (see adapters/github-discussions/webhook.go).
//
// Other shapes (email, a github-discussions comment) fail both checks and
// degrade to today's drop.
func (w *DiscussionWriter) channelIngestRef(stub disc.SpineStub) (forumRef, containerRef string, ok bool) {
	if w.ChannelType == "github-discussions" {
		if !strings.HasPrefix(stub.ExternalRef.MessageRef, "discussion:") {
			return "", "", false
		}
		if stub.Metadata == nil {
			return "", "", false
		}
		ref := stub.Metadata.Attributes["category_ref"]
		return ref, ref, ref != ""
	}

	channel := stub.ExternalRef.ThreadRef
	if i := strings.Index(channel, ":"); i > 0 {
		channel = channel[:i]
	}
	if channel == "" || stub.ExternalRef.MessageRef == "" ||
		stub.ExternalRef.ThreadRef != channel+":"+stub.ExternalRef.MessageRef {
		return "", "", false
	}
	return stub.ExternalRef.ThreadRef, channel, true
}

func (w *DiscussionWriter) AmendStub(_ context.Context, _ contract.ExternalRef, _ string, _ time.Time, _ *contract.Metadata) error {
	// Edit semantics for inbound: requires the revision-chain columns
	// (prev_message_id) on discussion_messages. Logged but not yet
	// implemented — out of scope for this slice.
	w.Logger.Info("inbound: AmendStub not yet implemented")
	return nil
}

func (w *DiscussionWriter) MarkStubDeleted(_ context.Context, _ contract.ExternalRef, _ time.Time, _ contract.PartnerRef) error {
	w.Logger.Info("inbound: MarkStubDeleted not yet implemented")
	return nil
}

// ArchiveSpineThread archives the discussion bound to the external thread
// threadRef through the delivery's own integration. An unbound thread is ignored.
func (w *DiscussionWriter) ArchiveSpineThread(ctx context.Context, threadRef string, _ time.Time, _ contract.PartnerRef) error {
	discussionID, err := w.InboundResolver.ResolveDiscussionBindingByExternalRef(ctx, w.CollectiveID, w.ChannelType, threadRef, w.Via)
	if err != nil || discussionID == "" {
		return err
	}
	return w.Forums.SetDiscussionStatus(ctx, discussionID, "archived")
}

// TaskWriter implements domain/task.SpineWriter against the gateway's
// tickets tables.
type TaskWriter struct {
	Deps
	CollectiveID string
	Adapter      string // the delivery's adapter: "github-issues" | "jira"
	Via          inbound.Via
}

// resolveTicket finds the ticket bound to threadRef through the delivery's own
// adapter, so one adapter's delivery never reaches another's bindings.
func (w *TaskWriter) resolveTicket(ctx context.Context, threadRef string) string {
	ticketID, _ := w.InboundResolver.ResolveTaskBindingByExternalRef(ctx, w.CollectiveID, w.Adapter, threadRef, w.Via)
	return ticketID
}

// isComment reports whether ref names a comment rather than the issue itself.
// JIRA comment ids are raw (the shape the outbound mirror records), so any
// message ref other than the issue key is a comment; GitHub prefixes "comment:".
func (w *TaskWriter) isComment(ref contract.ExternalRef) bool {
	if w.Adapter == "jira" {
		return ref.MessageRef != "" && ref.MessageRef != ref.ThreadRef
	}
	return isCommentRef(ref.MessageRef)
}

func (w *TaskWriter) AppendTaskStub(ctx context.Context, stub task.TaskStub) error {
	comment := w.isComment(stub.ExternalRef)
	if comment {
		// Echo suppression: if we just posted this exact comment outbound, drop
		// the inbound webhook event silently.
		if w.Echos != nil {
			echoRef := stub.ExternalRef.ThreadRef + ":" + stub.ExternalRef.MessageRef
			if dup, _ := w.Echos.IsOutboundEcho(ctx, w.CollectiveID, w.Adapter, echoRef); dup {
				return nil
			}
		}
		// A proof line is checked before the binding lookup, so any issue the
		// webhook covers will do.
		matched, err := w.isProofLine(ctx, w.CollectiveID, w.Adapter, stub.AuthorExternal, stub.Body, w.Via)
		if err != nil || matched {
			return err
		}
	}
	ticketID := w.resolveTicket(ctx, stub.ExternalRef.ThreadRef)
	if ticketID == "" {
		// Issue-creation event for an issue not bound to any ticket. We
		// don't auto-create tickets from inbound here — that would require
		// project-routing rules. Log and skip.
		w.Logger.Info("inbound: no task binding for external issue",
			"adapter", w.Adapter, "thread_ref", stub.ExternalRef.ThreadRef)
		return nil
	}

	if !comment {
		// The issue itself — already bound, nothing to write for the create
		// event (the ticket exists in our DB; the binding does the work).
		return nil
	}
	authorPartner := w.mapSender(ctx, w.CollectiveID, w.Adapter, stub.AuthorExternal, w.Via)
	return w.Tickets.AddComment(ctx, CommentInsert{
		CommentID:     newUUID(),
		TicketID:      ticketID,
		CollectiveID:  w.CollectiveID,
		AuthorPartner: authorPartner,
		// Unmapped externals keep their handle (the one_author CHECK
		// accepts external-only authorship) instead of failing the insert.
		AuthorExternal: stub.AuthorExternal,
		Body:           stub.Body,
		OutboxID:       newUUID(),
		ExternalRef:    stub.ExternalRef.MessageRef,
		InboundAdapter: w.Adapter,
		Origin:         w.Via.Origin(),
	}, []byte(`{}`))
}

// commentSelector scopes an edit or delete to the ticket ref resolves to.
func (w *TaskWriter) commentSelector(ticketID string, ref contract.ExternalRef) CommentSelector {
	return CommentSelector{
		CollectiveID:  w.CollectiveID,
		TicketID:      ticketID,
		ExternalRef:   ref.MessageRef,
		Adapter:       w.Adapter,
		Personal:      !w.Via.CollectiveOwned,
		IntegrationID: w.Via.IntegrationID,
	}
}

func (w *TaskWriter) AmendTaskStub(ctx context.Context, ref contract.ExternalRef, req task.UpdateTaskRequest) error {
	ticketID := w.resolveTicket(ctx, ref.ThreadRef)
	if ticketID == "" {
		return nil
	}
	// A comment body edit.
	if w.isComment(ref) {
		if req.Body == nil {
			return nil
		}
		return w.Tickets.UpdateCommentByExternalRef(ctx, w.commentSelector(ticketID, ref), *req.Body)
	}
	// Issue-level edit: reflect status changes. Inbound carries the
	// adapter-normalised vocab (open|in_progress|closed); the spine stores the
	// new vocab (todo|in_progress|blocked|done — ADR-0072 §3), so map before
	// writing or the status CHECK rejects it. Body edits on the issue itself are
	// deferred — they'd need a revision history on tickets.
	if req.Status == nil {
		return nil
	}
	spineStatus := normalisedStatusToSpine(*req.Status)
	return w.Tickets.UpdateTicket(ctx, w.CollectiveID, ticketID, &spineStatus, newUUID(), []byte(`{}`))
}

// CloseTaskStub here means "inbound comment delete" — the contract verb is
// shared with task-close events, but for inbound the adapters route deletes
// through CloseTaskStub on the comment's ExternalRef.
func (w *TaskWriter) CloseTaskStub(ctx context.Context, ref contract.ExternalRef, _ contract.PartnerRef) error {
	if !w.isComment(ref) {
		return nil
	}
	ticketID := w.resolveTicket(ctx, ref.ThreadRef)
	if ticketID == "" {
		return nil
	}
	return w.Tickets.TombstoneCommentByExternalRef(ctx, w.commentSelector(ticketID, ref))
}

// --- helpers ---

func isCommentRef(s string) bool {
	const prefix = "comment:"
	return len(s) > len(prefix) && s[:len(prefix)] == prefix
}

// inboundTopicMaxLen caps an inbound-derived discussion topic (ADR-0114).
const inboundTopicMaxLen = 80

// firstLine returns the first non-empty line of body, trimmed and capped at
// inboundTopicMaxLen runes — the topic for an inbound-opened discussion. Falls
// back to a generic label when the body has no text (e.g. an attachment-only
// message). Rune-safe so a multi-byte glyph is never split mid-encoding.
func firstLine(body string) string {
	for _, ln := range strings.Split(body, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		if r := []rune(ln); len(r) > inboundTopicMaxLen {
			return strings.TrimSpace(string(r[:inboundTopicMaxLen]))
		}
		return ln
	}
	return "Thread from channel"
}

func newUUID() string {
	return uuid.New().String()
}

// mentionRE matches @agent-name handles (agent names are lowercase slugs).
var mentionRE = regexp.MustCompile(`@([a-zA-Z0-9][a-zA-Z0-9_-]*)`)

// parseMentions returns the distinct, lower-cased handles @mentioned in body.
//
// Own copy of package main's forums.go parseMentions — a generic,
// zero-domain-logic helper (regexp over a string), duplicated rather than
// imported so this package doesn't reach back into the not-yet-moved
// forums domain, same discipline as ADR-0179 Stage 0's rowScanner/newUUID
// duplications. Kept in sync by hand; forums.go's copy is the one other
// package main call sites (forum_adapter.go, forums.go) still use.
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

// preview truncates body for the outbox payload's summary field. Own copy
// of package main's forums.go preview — see parseMentions' doc comment.
func preview(body string) string {
	const max = 200
	body = strings.TrimSpace(body)
	if len(body) > max {
		return body[:max]
	}
	return body
}

// buildMessageEventPayload assembles the discussion.message outbox payload the
// logger projects into discussion_message_events (ADR-0051 §4). Own copy of
// package main's forums.go buildMessageEventPayload — see parseMentions' doc
// comment.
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

// normalisedStatusToSpine maps an inbound github-issues webhook's
// adapter-normalised vocab (open|in_progress|closed) to the spine Tasks
// vocab (ADR-0072 §3). Own copy of package main's binding_fanout.go
// normalisedStatusToSpine — see parseMentions' doc comment.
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
