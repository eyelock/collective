// spine_writers_forums_adapter.go — composition-root glue between
// internal/spinewriters.ForumsWriter and internal/forums.Store (ADR-0179
// Tier 2 slice 8 retyped this from package main's own forumStore), whose
// interface carries every forum/discussion operation, not just the eight
// spine_writers needs. LoadDiscussionForPost and GetForum are narrowed to
// the single field spine_writers reads (ForumID / CreatedBy) so the adapter
// — not the interface — is the only place that touches
// forums.DiscussionPostContext / forums.ForumSummary.
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/inbound"

	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/spinewriters"
)

type spineWritersForumsAdapter struct {
	store forums.Store
}

var _ spinewriters.ForumsWriter = spineWritersForumsAdapter{}

func (a spineWritersForumsAdapter) LoadDiscussionForPost(ctx context.Context, collectiveID, discussionID string) (string, error) {
	pc, err := a.store.LoadDiscussionForPost(ctx, collectiveID, discussionID)
	if err != nil {
		return "", err
	}
	return pc.ForumID, nil
}

func (a spineWritersForumsAdapter) NotifyTargets(ctx context.Context, forumID, discussionID, excludePartner string) ([]string, error) {
	return a.store.NotifyTargets(ctx, forumID, discussionID, excludePartner)
}

func (a spineWritersForumsAdapter) MentionedPartnerIDs(ctx context.Context, collectiveID string, handles []string, author string) ([]string, []string, error) {
	return a.store.MentionedPartnerIDs(ctx, collectiveID, handles, author)
}

func (a spineWritersForumsAdapter) PostMessage(ctx context.Context, m spinewriters.MessageInsert, payloadJSON []byte) error {
	return a.store.PostMessage(ctx, forums.MessageInsert{
		MessageID:      m.MessageID,
		CollectiveID:   m.CollectiveID,
		DiscussionID:   m.DiscussionID,
		AuthorPartner:  m.AuthorPartner,
		AuthorExternal: m.AuthorExternal,
		Body:           m.Body,
		ChainDepth:     m.ChainDepth,
		OutboxID:       m.OutboxID,
		AttributesJSON: m.AttributesJSON,
		Origin:         m.Origin,
	}, payloadJSON)
}

func (a spineWritersForumsAdapter) AddDiscussionParticipants(ctx context.Context, collectiveID, discussionID string, partnerIDs []string, addedBy string) error {
	return a.store.AddDiscussionParticipants(ctx, collectiveID, discussionID, partnerIDs, addedBy)
}

func (a spineWritersForumsAdapter) GetForum(ctx context.Context, collectiveID, forumID string) (string, error) {
	f, err := a.store.GetForum(ctx, collectiveID, forumID)
	if err != nil {
		return "", err
	}
	return f.CreatedBy, nil
}

func (a spineWritersForumsAdapter) CreateDiscussionShell(ctx context.Context, collectiveID, forumID, discussionID, topic, startedBy, startedByExternal, startedByExternalAdapter string, origin inbound.Origin) error {
	return a.store.CreateDiscussionShell(ctx, collectiveID, forumID, discussionID, topic, startedBy, startedByExternal, startedByExternalAdapter, origin)
}

func (a spineWritersForumsAdapter) SetDiscussionStatus(ctx context.Context, discussionID, status string) error {
	return a.store.SetDiscussionStatus(ctx, discussionID, status)
}
