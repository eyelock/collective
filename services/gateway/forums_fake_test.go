// forums_fake_test.go — a package-main-side fake implementing forums.Store,
// for the handful of OTHER domains' tests (bindings, spine_writers, the
// internal-dispatch inbound-reply path, the partnerOrParticipant guard) that
// construct a raw &server{...} and need a forums store double. The full
// fakeForumStore used to live in forum_store_test.go alongside the forums
// domain itself; now that the domain lives in internal/forums (with its own,
// separate fakeStore — internal/forums/store_test.go), this is a deliberate
// duplication of test doubles across the package boundary (ADR-0179 Tier 2
// slice 8), same shape as the Stage-0 rowScanner/nullableStr production-code
// duplication.
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/inbound"

	"github.com/eyelock/collective/services/gateway/internal/forums"
)

type fakeForumStore struct {
	participant                   bool
	participantErr                error
	forums                        []forums.ForumSummary
	forumsErr                     error
	forum                         forums.ForumSummary
	forumErr                      error
	discussions                   []forums.DiscussionSummary
	discErr                       error
	participating                 []forums.DiscussionSummary
	participateErr                error
	muteErr                       error
	unmuteErr                     error
	getDisc                       forums.DiscussionSummary
	getDiscErr                    error
	postCtx                       forums.DiscussionPostContext
	postCtxErr                    error
	messages                      []forums.MessageView
	messagesErr                   error
	messagesHasOlder              bool
	agents                        []forums.ForumAgentMember
	agentsErr                     error
	summoned                      []forums.ForumAgentMember
	summonedErr                   error
	notify                        []string
	notifyErr                     error
	mentioned                     []string
	drawIns                       []string
	mentionedErr                  error
	addParticipantsErr            error
	startErr                      error
	postErr                       error
	started                       *forums.DiscussionInsert
	posted                        []forums.MessageInsert
	postedPayloads                [][]byte
	livePollSeconds               int
	livePollErr                   error
	shells                        int
	shellDiscussionID             string
	shellTopic                    string
	shellStartedBy                string
	shellStartedByExternal        string
	shellStartedByExternalAdapter string
	shellErr                      error
	slackChannel                  string
	slackThread                   string
	slackErr                      error
	setThreadTS                   string
	archivedStatus                string
	motdTargets                   []forums.MotdTarget
	motdTargetsErr                error
	motdTargetsChannel            string
}

var _ forums.Store = (*fakeForumStore)(nil)

func (f *fakeForumStore) ListForums(context.Context, string) ([]forums.ForumSummary, error) {
	return f.forums, f.forumsErr
}
func (f *fakeForumStore) GetForum(context.Context, string, string) (forums.ForumSummary, error) {
	return f.forum, f.forumErr
}
func (f *fakeForumStore) ListDiscussions(context.Context, string, string) ([]forums.DiscussionSummary, error) {
	return f.discussions, f.discErr
}
func (f *fakeForumStore) GetDiscussion(context.Context, string, string) (forums.DiscussionSummary, error) {
	return f.getDisc, f.getDiscErr
}
func (f *fakeForumStore) ListParticipatingDiscussions(context.Context, string, string, int) ([]forums.DiscussionSummary, error) {
	return f.participating, f.participateErr
}
func (f *fakeForumStore) MuteDiscussion(_ context.Context, _, _, _ string) error { return f.muteErr }
func (f *fakeForumStore) UnmuteDiscussion(_ context.Context, _, _ string) error  { return f.unmuteErr }
func (f *fakeForumStore) LoadDiscussionForPost(context.Context, string, string) (forums.DiscussionPostContext, error) {
	return f.postCtx, f.postCtxErr
}
func (f *fakeForumStore) ListMessages(_ context.Context, _, _, _ string, _ int) ([]forums.MessageView, bool, error) {
	return f.messages, f.messagesHasOlder, f.messagesErr
}
func (f *fakeForumStore) LivePollSeconds(context.Context, string) (int, error) {
	if f.livePollSeconds == 0 {
		return 5, nil
	}
	return f.livePollSeconds, f.livePollErr
}
func (f *fakeForumStore) ListForumAgents(context.Context, string) ([]forums.ForumAgentMember, error) {
	return f.agents, f.agentsErr
}
func (f *fakeForumStore) LookupAgentsByName(context.Context, string, []string) ([]forums.ForumAgentMember, error) {
	return f.summoned, f.summonedErr
}
func (f *fakeForumStore) NotifyTargets(context.Context, string, string, string) ([]string, error) {
	return f.notify, f.notifyErr
}
func (f *fakeForumStore) MentionedPartnerIDs(context.Context, string, []string, string) ([]string, []string, error) {
	return f.mentioned, f.drawIns, f.mentionedErr
}
func (f *fakeForumStore) AddDiscussionParticipants(context.Context, string, string, []string, string) error {
	return f.addParticipantsErr
}
func (f *fakeForumStore) IsDiscussionParticipant(context.Context, string, string, string) (bool, error) {
	return f.participant, f.participantErr
}
func (f *fakeForumStore) SlackTarget(context.Context, string) (string, string, error) {
	return f.slackChannel, f.slackThread, f.slackErr
}
func (f *fakeForumStore) SetDiscussionSlackThreadTS(_ context.Context, _, ts string) error {
	f.setThreadTS = ts
	return nil
}
func (f *fakeForumStore) SetDiscussionStatus(_ context.Context, _ string, status string) error {
	f.archivedStatus = status
	return nil
}
func (f *fakeForumStore) MOTDTargets(_ context.Context, channel string) ([]forums.MotdTarget, error) {
	f.motdTargetsChannel = channel
	return f.motdTargets, f.motdTargetsErr
}
func (f *fakeForumStore) StartDiscussion(_ context.Context, d forums.DiscussionInsert, _ []byte) error {
	f.started = &d
	return f.startErr
}
func (f *fakeForumStore) CreateDiscussionShell(_ context.Context, _, _, discussionID, topic, startedBy, startedByExternal, startedByExternalAdapter string, _ inbound.Origin) error {
	f.shells++
	f.shellDiscussionID = discussionID
	f.shellTopic = topic
	f.shellStartedBy = startedBy
	f.shellStartedByExternal = startedByExternal
	f.shellStartedByExternalAdapter = startedByExternalAdapter
	return f.shellErr
}
func (f *fakeForumStore) PostMessage(_ context.Context, m forums.MessageInsert, payload []byte) error {
	f.posted = append(f.posted, m)
	f.postedPayloads = append(f.postedPayloads, payload)
	return f.postErr
}
