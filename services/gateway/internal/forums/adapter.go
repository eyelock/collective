// Adapter wraps the Forum domain as the basic discussion.DiscussionAdapter
// implementation (ADR-0066 §2.1, slice 2). It lives in this package so it can
// reuse internal types (MessageInsert, DiscussionInsert, Store) without an
// extra indirection layer.
//
// Forum IS the spine when it is the adapter — every write goes to the Forum
// tables; StartIngress is a no-op because writes arrive through the gateway
// HTTP layer, not via an external inbound channel.
package forums

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/discussion"
)

// AdapterStore is the minimal subset of Store the adapter needs. PgxStore
// satisfies it; tests use a stub.
type AdapterStore interface {
	ListForums(ctx context.Context, collectiveID string) ([]ForumSummary, error)
	LoadDiscussionForPost(ctx context.Context, collectiveID, discussionID string) (DiscussionPostContext, error)
	NotifyTargets(ctx context.Context, forumID, discussionID, excludePartner string) ([]string, error)
	MentionedPartnerIDs(ctx context.Context, collectiveID string, handles []string, author string) (notify, drawIns []string, err error)
	AddDiscussionParticipants(ctx context.Context, collectiveID, discussionID string, partnerIDs []string, addedBy string) error
	StartDiscussion(ctx context.Context, d DiscussionInsert, payloadJSON []byte) error
	PostMessage(ctx context.Context, m MessageInsert, payloadJSON []byte) error
	SetDiscussionStatus(ctx context.Context, discussionID, status string) error
}

// Adapter implements discussion.DiscussionAdapter for the forum domain.
type Adapter struct {
	Store AdapterStore
}

func (a *Adapter) Type() string { return "forum" }

// domainOpenThreadRequest builds the adapter request for starting a new discussion.
func domainOpenThreadRequest(collectiveID, authorPartnerID, forumID, forumName, topic, body string) discussion.OpenThreadRequest {
	return discussion.OpenThreadRequest{
		CollectiveID: collectiveID,
		Author:       contract.PartnerRef{PartnerID: authorPartnerID},
		Topic:        topic,
		Body:         body,
		ContainerRef: &contract.Container{Adapter: "forum", Ref: forumID, Name: forumName},
	}
}

// domainPostMessageRequest builds the adapter request for a Partner-authored
// forum post. Kept here alongside the adapter rather than scattered in callers.
func domainPostMessageRequest(collectiveID, discussionID, authorPartnerID, body string) discussion.PostMessageRequest {
	return discussion.PostMessageRequest{
		SpineID:      discussionID,
		CollectiveID: collectiveID,
		Author:       contract.PartnerRef{PartnerID: authorPartnerID},
		Body:         body,
		ExternalRef:  contract.ExternalRef{Adapter: "forum", ThreadRef: discussionID},
	}
}

// ListContainers returns the collective's forums as Containers.
// Applies NameFilter and Visibility client-side (Forum has no server-side search).
func (a *Adapter) ListContainers(ctx context.Context, req contract.ListContainersRequest) (contract.ListContainersResponse, error) {
	forums, err := a.Store.ListForums(ctx, req.CollectiveID)
	if err != nil {
		return contract.ListContainersResponse{}, err
	}
	out := make([]contract.Container, 0, len(forums))
	for _, f := range forums {
		vis := "public"
		if f.IsPrivate {
			vis = "private"
		}
		if req.Visibility != "" && req.Visibility != vis {
			continue
		}
		if req.NameFilter != "" && !strings.Contains(strings.ToLower(f.Name), strings.ToLower(req.NameFilter)) {
			continue
		}
		out = append(out, contract.Container{
			Adapter:    "forum",
			Ref:        f.ID,
			Name:       f.Name,
			Visibility: vis,
			Topic:      f.Description,
		})
	}
	return contract.ListContainersResponse{Containers: out}, nil
}

// OpenThread creates a new discussion (spine) with its first message.
// ContainerRef.Ref must be the forumID. The adapter generates the discussion
// and message IDs; they are returned in ExternalRef.ThreadRef / MessageRef.
func (a *Adapter) OpenThread(ctx context.Context, req discussion.OpenThreadRequest) (contract.ExternalRef, error) {
	if req.ContainerRef == nil {
		return contract.ExternalRef{}, fmt.Errorf("forum adapter: ContainerRef required")
	}
	forumID := req.ContainerRef.Ref
	discussionID := uuid.New().String()
	messageID := uuid.New().String()
	outboxID := uuid.New().String()

	recipients, _ := a.Store.NotifyTargets(ctx, forumID, discussionID, req.Author.PartnerID)
	mentioned, drawIns, _ := a.Store.MentionedPartnerIDs(ctx, req.CollectiveID, parseMentions(req.Body), req.Author.PartnerID)
	payload := buildMessageEventPayload(outboxID, req.CollectiveID, discussionID, messageID, req.Body, recipients, mentioned)

	if err := a.Store.StartDiscussion(ctx, DiscussionInsert{
		DiscussionID: discussionID,
		CollectiveID: req.CollectiveID,
		ForumID:      forumID,
		Topic:        req.Topic,
		StartedBy:    req.Author.PartnerID,
		MessageID:    messageID,
		OutboxID:     outboxID,
		Body:         req.Body,
	}, payload); err != nil {
		return contract.ExternalRef{}, err
	}
	// Draw-ins recorded AFTER the discussion exists (the row FKs it).
	_ = a.Store.AddDiscussionParticipants(ctx, req.CollectiveID, discussionID, drawIns, req.Author.PartnerID)
	return contract.ExternalRef{Adapter: "forum", ThreadRef: discussionID, MessageRef: messageID}, nil
}

// PostMessage appends a Partner-authored message to an existing discussion.
// ExternalRef.ThreadRef must be the discussionID.
// Agent-authored replies are not routed through this method; they use the
// Store directly (chain-depth tracking is a gateway-internal concern).
func (a *Adapter) PostMessage(ctx context.Context, req discussion.PostMessageRequest) (contract.ExternalRef, error) {
	discussionID := req.ExternalRef.ThreadRef
	pc, err := a.Store.LoadDiscussionForPost(ctx, req.CollectiveID, discussionID)
	if err != nil {
		return contract.ExternalRef{}, err
	}

	messageID := uuid.New().String()
	outboxID := uuid.New().String()

	recipients, _ := a.Store.NotifyTargets(ctx, pc.ForumID, discussionID, req.Author.PartnerID)
	mentioned, drawIns, _ := a.Store.MentionedPartnerIDs(ctx, req.CollectiveID, parseMentions(req.Body), req.Author.PartnerID)
	payload := buildMessageEventPayload(outboxID, req.CollectiveID, discussionID, messageID, req.Body, recipients, mentioned)

	var attrsJSON []byte
	if req.Metadata != nil && len(req.Metadata.Attributes) > 0 {
		attrsJSON, _ = json.Marshal(req.Metadata.Attributes)
	}
	if err := a.Store.PostMessage(ctx, MessageInsert{
		MessageID:      messageID,
		CollectiveID:   req.CollectiveID,
		DiscussionID:   discussionID,
		AuthorPartner:  req.Author.PartnerID,
		Body:           req.Body,
		ChainDepth:     0,
		OutboxID:       outboxID,
		AttributesJSON: attrsJSON,
	}, payload); err != nil {
		return contract.ExternalRef{}, err
	}
	_ = a.Store.AddDiscussionParticipants(ctx, req.CollectiveID, discussionID, drawIns, req.Author.PartnerID)
	return contract.ExternalRef{Adapter: "forum", ThreadRef: discussionID, MessageRef: messageID}, nil
}

// EditMessage is not supported by Forum — messages are immutable once posted.
func (a *Adapter) EditMessage(_ context.Context, _ discussion.EditMessageRequest) (contract.ExternalRef, error) {
	return contract.ExternalRef{}, discussion.ErrUnsupported
}

// DeleteMessage is not supported by Forum.
func (a *Adapter) DeleteMessage(_ context.Context, _ discussion.DeleteMessageRequest) error {
	return discussion.ErrUnsupported
}

// ArchiveThread marks a discussion as archived (no new posts).
func (a *Adapter) ArchiveThread(ctx context.Context, req discussion.ArchiveThreadRequest) error {
	return a.Store.SetDiscussionStatus(ctx, req.ExternalRef.ThreadRef, "archived")
}

// StartIngress is a no-op for Forum — all writes arrive through the gateway
// HTTP layer, not via an external inbound channel.
func (a *Adapter) StartIngress(_ context.Context, _ discussion.SpineWriter) error {
	return nil
}
