// spine_writers_wrapper_test.go — discussionSpineWriter's own behavior
// (echo suppression, unmapped-author handling, notification payload shape,
// thread topology capture, channel-ingest discussion-opening) exercised
// through the package-main wrapper type. These tests originated in
// handlers_webhooks_test.go; moved here (ADR-0179 Tier 2 slice 2, webhooks
// move) because they test spine_writers' AppendStub logic, not webhooks'
// dispatch logic — discussionSpineWriter is a thin forwarder onto
// internal/spinewriters.DiscussionWriter (see spine_writers_wrapper.go), and
// the prior slice's own test port (internal/spinewriters/spinewriters_test.go)
// only covers TaskWriter, not DiscussionWriter — so these stay here as the
// only coverage of DiscussionWriter's behavior via its real package-main
// construction path, rather than being dropped.
package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eyelock/collective/domain/contract"
	disc "github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

// fakeInboundResolver tracks what was queried; returns "" (no mapping).
// Shared across this file and external_authors_test.go.
type fakeInboundResolver struct {
	lastDiscussionExternalRef string
	lastForumExternalRef      string
	lastTaskExternalRef       string
	lastPartnerChannelAddress string
	partnerID                 string
	discussionID              string
	forumID                   string
	forumIntegrationID        *string
	ticketID                  string
	externalAuthors           map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor
	externalAuthorsErr        error
}

func (f *fakeInboundResolver) ResolvePartnerByChannel(_ context.Context, _, _, address string, _ inbound.Via) (string, error) {
	f.lastPartnerChannelAddress = address
	return f.partnerID, nil
}
func (f *fakeInboundResolver) ResolveDiscussionBindingByExternalRef(_ context.Context, _, _, externalRef string, _ inbound.Via) (string, error) {
	f.lastDiscussionExternalRef = externalRef
	return f.discussionID, nil
}
func (f *fakeInboundResolver) ResolveForumBindingByExternalRef(_ context.Context, _, _, externalRef string, _ inbound.Via) (string, *string, error) {
	f.lastForumExternalRef = externalRef
	return f.forumID, f.forumIntegrationID, nil
}
func (f *fakeInboundResolver) ResolveTaskBindingByExternalRef(_ context.Context, _, _, externalRef string, _ inbound.Via) (string, error) {
	f.lastTaskExternalRef = externalRef
	return f.ticketID, nil
}
func (f *fakeInboundResolver) ResolveExternalAuthors(_ context.Context, _ string, refs []inbound.ExternalAuthorRef) (map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor, error) {
	if f.externalAuthorsErr != nil {
		return nil, f.externalAuthorsErr
	}
	out := map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{}
	for _, ref := range refs {
		if ra, ok := f.externalAuthors[ref]; ok {
			out[ref] = ra
		}
	}
	return out, nil
}

func TestDiscussionAppendStub_EchoSuppressed(t *testing.T) {
	// The fanout's own mirror fires GitHub's webhook straight back at us
	// (`discussion`/`discussion_comment` created). A recorded
	// thread_ref:message_ref must short-circuit BEFORE binding resolution —
	// never a duplicate stub.
	res := &fakeInboundResolver{discussionID: "d1"}
	w := &discussionSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), echos: &fakeEchoStore{isEcho: true}, inboundResolver: res},
		collectiveID: "c1",
		channelType:  "github-discussions",
	}
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef: contract.ExternalRef{Adapter: "github-discussions", ThreadRef: "eyelock/repo/7", MessageRef: "discussion:D_1"},
		Body:        "our own mirrored content",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if res.lastDiscussionExternalRef != "" {
		t.Error("echoed stub must short-circuit before binding resolution")
	}
}

func TestDiscussionAppendStub_UnmappedAuthorKeepsExternalHandle(t *testing.T) {
	// An inbound author with no Partner mapping must still write: the
	// one_author CHECK accepts external-only authorship, so the stub carries
	// the external handle instead of 500ing on an authorless insert.
	fs := &fakeForumStore{}
	w := &discussionSpineWriter{
		via: inbound.Via{CollectiveOwned: true},
		srv: &server{
			logger:          discardLogger(),
			forums:          fs,
			inboundResolver: &fakeInboundResolver{discussionID: "d1"}, // partnerID stays ""
		},
		collectiveID: "c1",
		channelType:  "github-discussions",
	}
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "github-discussions", ThreadRef: "eyelock/repo/1", MessageRef: "comment:DC_x"},
		AuthorExternal: "eyelock",
		AuthorStatus:   "unmapped",
		Body:           "from github",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if len(fs.posted) != 1 {
		t.Fatalf("posted = %d messages, want 1", len(fs.posted))
	}
	if fs.posted[0].AuthorPartner != "" || fs.posted[0].AuthorExternal != "eyelock" {
		t.Errorf("author = (partner=%q, external=%q), want unmapped external 'eyelock'",
			fs.posted[0].AuthorPartner, fs.posted[0].AuthorExternal)
	}
}

func TestDiscussionAppendStub_EmitsNonEmptyNotificationPayload(t *testing.T) {
	// Inbound messages (incl. Slack sync) must carry a real discussion.message
	// payload — the four IDs + recipients — or the logger dead-letters them
	// ("missing required discussion fields") and no notification ever fires.
	// Regression for the empty `{}` payload bug.
	fs := &fakeForumStore{
		postCtx: forums.DiscussionPostContext{ForumID: "f1"},
		notify:  []string{"subscriber-1"}, // NotifyTargets → one subscriber
	}
	w := &discussionSpineWriter{
		via: inbound.Via{CollectiveOwned: true},
		srv: &server{
			logger:          discardLogger(),
			forums:          fs,
			inboundResolver: &fakeInboundResolver{discussionID: "d1"}, // unmapped author (partner "")
		},
		collectiveID: "c1",
		channelType:  "slack",
	}
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C123:1700.1", MessageRef: "1700.2"},
		AuthorExternal: "U999",
		AuthorStatus:   "unmapped",
		Body:           "anyone around?",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if len(fs.postedPayloads) != 1 {
		t.Fatalf("postedPayloads = %d, want 1", len(fs.postedPayloads))
	}
	if p := string(fs.postedPayloads[0]); p == "" || p == "{}" {
		t.Fatalf("inbound payload = %q — must not be the empty `{}` that dead-letters", p)
	}
	var got struct {
		OutboxID     string `json:"outbox_id"`
		CollectiveID string `json:"collective_id"`
		DiscussionID string `json:"discussion_id"`
		MessageID    string `json:"message_id"`
		Recipients   []struct {
			PartnerID string `json:"partner_id"`
			Type      string `json:"type"`
		} `json:"recipients"`
	}
	if err := json.Unmarshal(fs.postedPayloads[0], &got); err != nil {
		t.Fatalf("payload not JSON: %v", err)
	}
	if got.CollectiveID != "c1" || got.DiscussionID != "d1" {
		t.Errorf("payload ids = (collective=%q, discussion=%q), want (c1, d1)", got.CollectiveID, got.DiscussionID)
	}
	// The payload ids MUST match the row actually written, or the logger projects
	// an event that points at no message.
	if got.MessageID == "" || got.MessageID != fs.posted[0].MessageID ||
		got.OutboxID == "" || got.OutboxID != fs.posted[0].OutboxID {
		t.Errorf("payload ids must match the written row: payload(msg=%q,outbox=%q) row(msg=%q,outbox=%q)",
			got.MessageID, got.OutboxID, fs.posted[0].MessageID, fs.posted[0].OutboxID)
	}
	if len(got.Recipients) != 1 || got.Recipients[0].PartnerID != "subscriber-1" || got.Recipients[0].Type != "message" {
		t.Errorf("recipients = %+v, want [{subscriber-1 message}]", got.Recipients)
	}
}

func TestDiscussionAppendStub_CapturesThreadTopology(t *testing.T) {
	// GitHub expresses threaded replies via the comment's numeric parent_id.
	// The spine renders flat today, but the stub's metadata must PERSIST the
	// topology (attributes jsonb) — capturing now, rendering later.
	fs := &fakeForumStore{}
	w := &discussionSpineWriter{
		via: inbound.Via{CollectiveOwned: true},
		srv: &server{
			logger:          discardLogger(),
			forums:          fs,
			inboundResolver: &fakeInboundResolver{discussionID: "d1"},
		},
		collectiveID: "c1",
		channelType:  "github-discussions",
	}
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "github-discussions", ThreadRef: "eyelock/repo/1", MessageRef: "comment:DC_child"},
		AuthorExternal: "eyelock",
		Body:           "a threaded reply",
		Metadata: &contract.Metadata{Attributes: map[string]string{
			"external_message_ref": "comment:DC_child",
			"external_message_id":  "222",
			"external_parent_id":   "111",
		}},
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if len(fs.posted) != 1 {
		t.Fatalf("posted = %d messages, want 1", len(fs.posted))
	}
	attrs := string(fs.posted[0].AttributesJSON)
	if !strings.Contains(attrs, `"external_parent_id":"111"`) || !strings.Contains(attrs, `"external_message_id":"222"`) {
		t.Errorf("attributes = %s — thread topology must persist under adapter-neutral keys", attrs)
	}
}

// --- inbound channel-ingest (ADR-0114: top-level message opens a discussion) ---

func TestDiscussionAppendStub_TopLevelInboundOpensDiscussion(t *testing.T) {
	// A top-level inbound message in a channel bound ONLY to a forum (no
	// discussion binding) opens a new discussion. When the author is unmapped the
	// EXTERNAL starter is PRESERVED (ADR-0135) — started_by stays NULL and
	// started_by_external/_adapter record the handle, resolved to a member at read
	// time if they link later — rather than collapsing to the forum owner. The
	// message is appended as external-authored, NEVER mirrored back out
	// (channel-ingest writes store-level only).
	fs := &fakeForumStore{forum: forums.ForumSummary{ID: "f1", CreatedBy: "owner-uuid"}}
	bs := &fakeBindingStore{discCreateID: "anchor-1"}
	echos := &fakeEchoStore{}
	res := &fakeInboundResolver{forumID: "f1"} // discussionID "" → no thread binding; forumID set → channel bound to a forum
	w := &discussionSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), forums: fs, bindings: bs, echos: echos, inboundResolver: res},
		collectiveID: "c1",
		channelType:  "slack",
	}
	// Top-level: anchorTS == own ts, so ThreadRef == channel:MessageRef.
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000000.000100"},
		AuthorExternal: "U1",
		AuthorStatus:   "unmapped",
		Body:           "First line topic\nsecond line ignored",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	// Exactly one discussion shell; the unmapped external author is preserved as
	// the starter (not collapsed to the forum owner), topic = first line.
	if fs.shells != 1 {
		t.Fatalf("CreateDiscussionShell called %d times, want 1", fs.shells)
	}
	if fs.shellStartedBy != "" {
		t.Errorf("started_by = %q, want empty — external starter preserved, not the forum owner (ADR-0135)", fs.shellStartedBy)
	}
	if fs.shellStartedByExternal != "U1" || fs.shellStartedByExternalAdapter != "slack" {
		t.Errorf("started_by_external = %q / adapter %q, want 'U1' / 'slack'", fs.shellStartedByExternal, fs.shellStartedByExternalAdapter)
	}
	if fs.shellTopic != "First line topic" {
		t.Errorf("topic = %q, want first non-empty line 'First line topic'", fs.shellTopic)
	}
	// One external-authored message, appended to the new discussion.
	if len(fs.posted) != 1 {
		t.Fatalf("posted = %d messages, want 1", len(fs.posted))
	}
	if fs.posted[0].AuthorPartner != "" || fs.posted[0].AuthorExternal != "U1" {
		t.Errorf("author = (partner=%q, external=%q), want unmapped external 'U1'",
			fs.posted[0].AuthorPartner, fs.posted[0].AuthorExternal)
	}
	if fs.posted[0].DiscussionID != fs.shellDiscussionID {
		t.Errorf("message discussion = %q, want the new shell %q", fs.posted[0].DiscussionID, fs.shellDiscussionID)
	}
	// A discussion-scoped anchor (channel:ts) was materialised, non-primary.
	if bs.createdDiscScopeType != "discussion" || bs.createdDiscExternalRef != "C1:1700000000.000100" {
		t.Errorf("anchor = (scope=%q ref=%q), want discussion C1:1700000000.000100",
			bs.createdDiscScopeType, bs.createdDiscExternalRef)
	}
	if bs.createdDiscIsPrimary {
		t.Error("anchor binding must NOT be primary — the forum's primary binding stays untouched")
	}
	// No outbound mirror fired: channel-ingest must not echo back into the channel.
	if len(echos.recorded) != 0 {
		t.Errorf("outbound echo recorded %d times, want 0 — no mirror back to the source channel", len(echos.recorded))
	}
}

func TestDiscussionAppendStub_SecondTopLevelOpensSecond_ReplyAppends(t *testing.T) {
	fs := &fakeForumStore{forum: forums.ForumSummary{ID: "f1", CreatedBy: "owner-uuid"}}
	bs := &fakeBindingStore{}
	res := &fakeInboundResolver{forumID: "f1"} // top-levels see no thread binding → each opens
	w := &discussionSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), forums: fs, bindings: bs, inboundResolver: res},
		collectiveID: "c1",
		channelType:  "slack",
	}
	topLevel := func(ts string) disc.SpineStub {
		return disc.SpineStub{
			ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:" + ts, MessageRef: ts},
			AuthorExternal: "U1",
			Body:           "msg " + ts,
		}
	}
	if err := w.AppendStub(context.Background(), topLevel("1700000000.000100")); err != nil {
		t.Fatalf("first top-level: %v", err)
	}
	if err := w.AppendStub(context.Background(), topLevel("1700000050.000200")); err != nil {
		t.Fatalf("second top-level: %v", err)
	}
	if fs.shells != 2 {
		t.Fatalf("CreateDiscussionShell called %d times, want 2 (one per top-level post)", fs.shells)
	}
	// A reply now resolves to discussion #1 via its materialised anchor — the
	// resolver returns the bound discussion, so AppendStub appends, not opens.
	res.discussionID = "disc-1"
	reply := disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000099.000900"},
		AuthorExternal: "U1",
		Body:           "a threaded reply",
	}
	if err := w.AppendStub(context.Background(), reply); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if fs.shells != 2 {
		t.Errorf("CreateDiscussionShell called %d times after a reply, want still 2 — a reply must not open a discussion", fs.shells)
	}
	if len(fs.posted) != 3 {
		t.Fatalf("posted = %d, want 3 (2 opens + 1 reply)", len(fs.posted))
	}
	if fs.posted[2].DiscussionID != "disc-1" {
		t.Errorf("reply appended to %q, want the existing discussion 'disc-1'", fs.posted[2].DiscussionID)
	}
}

func TestDiscussionAppendStub_ReplyToUntrackedThreadDoesNotOpen(t *testing.T) {
	// A reply (thread_ts set → ThreadRef anchor ts != own ts) in a forum-bound
	// channel with no matching discussion binding must DROP, not open: only
	// top-level posts ingest. The forum lookup must not even run.
	fs := &fakeForumStore{forum: forums.ForumSummary{ID: "f1", CreatedBy: "owner"}}
	res := &fakeInboundResolver{forumID: "f1"}
	w := &discussionSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), forums: fs, inboundResolver: res},
		collectiveID: "c1",
		channelType:  "slack",
	}
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000099.000500"},
		AuthorExternal: "U1",
		Body:           "reply into the void",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fs.shells != 0 || len(fs.posted) != 0 {
		t.Errorf("shells=%d posted=%d, want 0/0 — a reply to an untracked thread must drop", fs.shells, len(fs.posted))
	}
	if res.lastForumExternalRef != "" {
		t.Error("forum binding must not be consulted for a reply — the top-level gate precedes it")
	}
}

func TestDiscussionAppendStub_TopLevelNoForumBindingDrops(t *testing.T) {
	// A top-level message in a channel bound to NO forum still drops, exactly
	// as before the feature.
	fs := &fakeForumStore{}
	res := &fakeInboundResolver{} // discussionID "" AND forumID "" → bound to nothing
	w := &discussionSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), forums: fs, inboundResolver: res},
		collectiveID: "c1",
		channelType:  "slack",
	}
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C9:1700000000.000100", MessageRef: "1700000000.000100"},
		AuthorExternal: "U1",
		Body:           "orphan message",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fs.shells != 0 || len(fs.posted) != 0 {
		t.Errorf("shells=%d posted=%d, want 0/0 — unknown channel must drop", fs.shells, len(fs.posted))
	}
	// The forum binding WAS consulted (top-level), but resolved to nothing.
	if res.lastForumExternalRef != "C9:1700000000.000100" {
		t.Errorf("forum lookup ref = %q, want C9:1700000000.000100", res.lastForumExternalRef)
	}
}

func TestDiscussionAppendStub_GitHubDiscussions_TopLevelInboundOpensDiscussion(t *testing.T) {
	// Mirrors TestDiscussionAppendStub_TopLevelInboundOpensDiscussion for the
	// GitHub Discussions shape (#488): a `discussion created` webhook for a
	// category bound to a forum opens a new Collective discussion, even though
	// GitHub's ThreadRef ("owner/repo/number") never takes Slack's
	// channel:ts shape — the forum-binding key rides in via stub.Metadata.
	fs := &fakeForumStore{forum: forums.ForumSummary{ID: "f1", CreatedBy: "owner-uuid"}}
	bs := &fakeBindingStore{discCreateID: "anchor-1"}
	echos := &fakeEchoStore{}
	res := &fakeInboundResolver{forumID: "f1"}
	w := &discussionSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), forums: fs, bindings: bs, echos: echos, inboundResolver: res},
		collectiveID: "c1",
		channelType:  "github-discussions",
	}
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "github-discussions", ThreadRef: "acme/platform/5", MessageRef: "discussion:D_kwABC"},
		AuthorExternal: "octocat",
		AuthorStatus:   "unmapped",
		Body:           "New idea from the community\nmore detail",
		Metadata:       &contract.Metadata{Attributes: map[string]string{"category_ref": "acme/platform#DIC_kwDOABC"}},
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fs.shells != 1 {
		t.Fatalf("CreateDiscussionShell called %d times, want 1", fs.shells)
	}
	if fs.shellStartedByExternal != "octocat" || fs.shellStartedByExternalAdapter != "github-discussions" {
		t.Errorf("started_by_external = %q / adapter %q, want 'octocat' / 'github-discussions'",
			fs.shellStartedByExternal, fs.shellStartedByExternalAdapter)
	}
	if fs.shellTopic != "New idea from the community" {
		t.Errorf("topic = %q, want first non-empty line", fs.shellTopic)
	}
	if len(fs.posted) != 1 || fs.posted[0].AuthorExternal != "octocat" {
		t.Fatalf("posted = %+v, want one message authored by octocat", fs.posted)
	}
	// The forum lookup used the CATEGORY ref, not the thread ref.
	if res.lastForumExternalRef != "acme/platform#DIC_kwDOABC" {
		t.Errorf("forum lookup ref = %q, want the category ref", res.lastForumExternalRef)
	}
	// The anchor binding materialises on the THREAD ref (owner/repo/number) so
	// the discussion's later comments resolve back to it.
	if bs.createdDiscScopeType != "discussion" || bs.createdDiscExternalRef != "acme/platform/5" {
		t.Errorf("anchor = (scope=%q ref=%q), want discussion acme/platform/5",
			bs.createdDiscScopeType, bs.createdDiscExternalRef)
	}
	if bs.createdDiscIsPrimary {
		t.Error("anchor binding must NOT be primary")
	}
	if len(echos.recorded) != 0 {
		t.Errorf("outbound echo recorded %d times, want 0 — no mirror back to GitHub", len(echos.recorded))
	}
}

func TestDiscussionAppendStub_GitHubDiscussions_CommentDoesNotOpen(t *testing.T) {
	// An inbound comment (MessageRef "comment:...") on a discussion with no
	// existing discussion binding must NOT open a new Collective discussion —
	// only the `discussion created` event (MessageRef "discussion:...") is
	// top-level for GitHub. The forum lookup must not even run.
	fs := &fakeForumStore{forum: forums.ForumSummary{ID: "f1", CreatedBy: "owner"}}
	res := &fakeInboundResolver{forumID: "f1"}
	w := &discussionSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), forums: fs, inboundResolver: res},
		collectiveID: "c1",
		channelType:  "github-discussions",
	}
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "github-discussions", ThreadRef: "acme/platform/5", MessageRef: "comment:DC_kwABC"},
		AuthorExternal: "octocat",
		Body:           "a reply into the void",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fs.shells != 0 || len(fs.posted) != 0 {
		t.Errorf("shells=%d posted=%d, want 0/0 — an untracked comment must drop", fs.shells, len(fs.posted))
	}
	if res.lastForumExternalRef != "" {
		t.Error("forum binding must not be consulted for a comment — the top-level gate precedes it")
	}
}

func TestDiscussionAppendStub_GitHubDiscussions_MissingCategoryRefDrops(t *testing.T) {
	// Belt-and-braces: a `discussion created` stub with no category_ref
	// metadata (should never happen once the webhook always sets it, but the
	// writer must degrade to a drop rather than panic or mis-key the lookup).
	fs := &fakeForumStore{}
	res := &fakeInboundResolver{forumID: "f1"}
	w := &discussionSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), forums: fs, inboundResolver: res},
		collectiveID: "c1",
		channelType:  "github-discussions",
	}
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "github-discussions", ThreadRef: "acme/platform/5", MessageRef: "discussion:D_kwABC"},
		AuthorExternal: "octocat",
		Body:           "no category ref attached",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fs.shells != 0 {
		t.Errorf("shells = %d, want 0 — missing category_ref must drop, not open", fs.shells)
	}
	if res.lastForumExternalRef != "" {
		t.Error("forum binding must not be consulted when category_ref is absent")
	}
}

// --- discussionSpineWriter: the remaining SpineWriter methods ---
//
// These are thin forwarders onto internal/spinewriters.DiscussionWriter
// (AmendStub/MarkStubDeleted are log-only stubs; ArchiveSpineThread delegates
// to forums.SetDiscussionStatus) — exercised here through the real
// package-main construction path, same shape as the AppendStub tests above.

func TestDiscussionSpineWriter_AmendStub_NotYetImplemented(t *testing.T) {
	w := &discussionSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger()},
		collectiveID: "c1",
		channelType:  "slack",
	}
	err := w.AmendStub(context.Background(), contract.ExternalRef{ThreadRef: "C1:1"}, "edited", time.Now(), nil)
	if err != nil {
		t.Fatalf("AmendStub() err = %v, want nil (logged, not implemented)", err)
	}
}

func TestDiscussionSpineWriter_MarkStubDeleted_NotYetImplemented(t *testing.T) {
	w := &discussionSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger()},
		collectiveID: "c1",
		channelType:  "slack",
	}
	err := w.MarkStubDeleted(context.Background(), contract.ExternalRef{ThreadRef: "C1:1"}, time.Now(), contract.PartnerRef{})
	if err != nil {
		t.Fatalf("MarkStubDeleted() err = %v, want nil (logged, not implemented)", err)
	}
}

func TestDiscussionSpineWriter_ArchiveSpineThread(t *testing.T) {
	fs := &fakeForumStore{}
	w := &discussionSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), forums: fs, inboundResolver: &fakeInboundResolver{discussionID: "d1"}},
		collectiveID: "c1",
		channelType:  "slack",
	}
	err := w.ArchiveSpineThread(context.Background(), "C1:1", time.Now(), contract.PartnerRef{})
	if err != nil {
		t.Fatalf("ArchiveSpineThread() err = %v", err)
	}
	if fs.archivedStatus != "archived" {
		t.Errorf("archivedStatus = %q, want archived", fs.archivedStatus)
	}
}

// --- taskSpineWriter: forwards onto internal/spinewriters.TaskWriter ---

func TestTaskSpineWriter_AppendTaskStub(t *testing.T) {
	ts := &fakeTicketStore{}
	res := &fakeInboundResolver{ticketID: "t1"}
	w := &taskSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), tickets: ts, inboundResolver: res},
		collectiveID: "c1",
		adapter:      "github-issues",
	}
	err := w.AppendTaskStub(context.Background(), task.TaskStub{
		ExternalRef:    contract.ExternalRef{Adapter: "github-issues", ThreadRef: "acme/platform/7", MessageRef: "comment:99"},
		AuthorExternal: "alice",
		Body:           "lgtm",
	})
	if err != nil {
		t.Fatalf("AppendTaskStub() err = %v", err)
	}
	if ts.addedComment == nil || ts.addedComment.TicketID != "t1" {
		t.Errorf("addedComment = %+v, want a comment on ticket t1", ts.addedComment)
	}
}

func TestTaskSpineWriter_AmendTaskStub(t *testing.T) {
	ts := &fakeTicketStore{}
	res := &fakeInboundResolver{ticketID: "t1"}
	w := &taskSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), tickets: ts, inboundResolver: res},
		collectiveID: "c1",
		adapter:      "github-issues",
	}
	status := "closed"
	ref := contract.ExternalRef{ThreadRef: "acme/platform/7", MessageRef: "7"}
	err := w.AmendTaskStub(context.Background(), ref, task.UpdateTaskRequest{ExternalRef: ref, Status: &status})
	if err != nil {
		t.Fatalf("AmendTaskStub() err = %v", err)
	}
	if ts.updatedFields == nil || ts.updatedFields.Status == nil || *ts.updatedFields.Status != "done" {
		t.Errorf("updatedFields = %+v, want Status=done", ts.updatedFields)
	}
}

func TestTaskSpineWriter_CloseTaskStub(t *testing.T) {
	ts := &fakeTicketStore{}
	w := &taskSpineWriter{
		via:          inbound.Via{CollectiveOwned: true},
		srv:          &server{logger: discardLogger(), tickets: ts, inboundResolver: &fakeInboundResolver{ticketID: "t1"}},
		collectiveID: "c1",
		adapter:      "github-issues",
	}
	ref := contract.ExternalRef{ThreadRef: "acme/platform/7", MessageRef: "comment:99"}
	err := w.CloseTaskStub(context.Background(), ref, contract.PartnerRef{})
	if err != nil {
		t.Fatalf("CloseTaskStub() err = %v", err)
	}
	if ts.tombstonedRef != "comment:99" {
		t.Errorf("tombstonedRef = %q, want comment:99", ts.tombstonedRef)
	}
}
