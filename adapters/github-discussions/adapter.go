package githubdiscussions

import (
	"context"
	"strings"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/discussion"
)

// Adapter implements domain/discussion.DiscussionAdapter for GitHub Discussions.
//
// Container model: each GitHub Discussions category within a repository is one
// container. ContainerRef.Ref = "{owner}/{repo}#{categoryId}" where categoryId
// is the GraphQL node ID returned by ListCategories.
type Adapter struct {
	client *Client
}

// NewAdapter returns an Adapter backed by client.
func NewAdapter(client *Client) *Adapter {
	return &Adapter{client: client}
}

func (*Adapter) Type() string { return "github-discussions" }

// ListContainers returns containers for GitHub Discussions.
//
// Behaviour depends on NameFilter:
//   - If NameFilter matches "{owner}/{repo}" (contains a slash), lists
//     discussion categories for that repository as containers.
//   - Otherwise returns an empty response — callers must refine with a
//     "{owner}/{repo}" filter to enumerate categories.
func (a *Adapter) ListContainers(ctx context.Context, req contract.ListContainersRequest) (contract.ListContainersResponse, error) {
	if req.NameFilter != "" && strings.Contains(req.NameFilter, "/") {
		parts := strings.SplitN(req.NameFilter, "/", 2)
		return a.listCategories(ctx, parts[0], parts[1], req)
	}
	return contract.ListContainersResponse{}, nil
}

func (a *Adapter) listCategories(ctx context.Context, owner, repo string, req contract.ListContainersRequest) (contract.ListContainersResponse, error) {
	cats, err := a.client.ListCategories(ctx, owner, repo)
	if err != nil {
		return contract.ListContainersResponse{}, err
	}
	out := make([]contract.Container, 0, len(cats))
	for _, cat := range cats {
		out = append(out, contract.Container{
			Adapter: "github-discussions",
			Ref:     owner + "/" + repo + "#" + cat.ID,
			Name:    cat.Name,
		})
	}
	return contract.ListContainersResponse{Containers: out}, nil
}

// OpenThread creates a new GitHub Discussion in the specified category.
// ContainerRef.Ref must be "{owner}/{repo}#{categoryId}".
func (a *Adapter) OpenThread(ctx context.Context, req discussion.OpenThreadRequest) (contract.ExternalRef, error) {
	if req.ContainerRef == nil {
		return contract.ExternalRef{}, discussion.ErrUnsupported
	}
	owner, repo, categoryID, err := ParseContainerRef(req.ContainerRef.Ref)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	repoID, err := a.client.RepositoryID(ctx, owner, repo)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	disc, err := a.client.CreateDiscussion(ctx, repoID, categoryID, req.Topic, req.Body)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	return contract.ExternalRef{
		Adapter:    "github-discussions",
		ThreadRef:  ThreadRef(owner, repo, disc.Number),
		MessageRef: DiscussionMessageRef(disc.ID),
	}, nil
}

// PostMessage appends a comment to an existing Discussion.
// ExternalRef.ThreadRef must be "{owner}/{repo}/{number}".
func (a *Adapter) PostMessage(ctx context.Context, req discussion.PostMessageRequest) (contract.ExternalRef, error) {
	owner, repo, number, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	discID, err := a.client.DiscussionID(ctx, owner, repo, number)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	comment, err := a.client.AddComment(ctx, discID, req.Body)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	return contract.ExternalRef{
		Adapter:    "github-discussions",
		ThreadRef:  req.ExternalRef.ThreadRef,
		MessageRef: CommentMessageRef(comment.ID),
	}, nil
}

// EditMessage updates a comment body or the Discussion's own body.
func (a *Adapter) EditMessage(ctx context.Context, req discussion.EditMessageRequest) (contract.ExternalRef, error) {
	nodeID, isComment, err := ParseMessageRef(req.ExternalRef.MessageRef)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	if isComment {
		return req.ExternalRef, a.client.UpdateComment(ctx, nodeID, req.NewBody)
	}
	return req.ExternalRef, a.client.UpdateDiscussion(ctx, nodeID, req.NewBody)
}

// DeleteMessage removes a comment. Deleting the Discussion body is unsupported.
func (a *Adapter) DeleteMessage(ctx context.Context, req discussion.DeleteMessageRequest) error {
	nodeID, isComment, err := ParseMessageRef(req.ExternalRef.MessageRef)
	if err != nil {
		return err
	}
	if !isComment {
		return discussion.ErrUnsupported
	}
	return a.client.DeleteComment(ctx, nodeID)
}

// ArchiveThread closes the GitHub Discussion.
func (a *Adapter) ArchiveThread(ctx context.Context, req discussion.ArchiveThreadRequest) error {
	owner, repo, number, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return err
	}
	discID, err := a.client.DiscussionID(ctx, owner, repo, number)
	if err != nil {
		return err
	}
	return a.client.CloseDiscussion(ctx, discID)
}

// StartIngress is a no-op — inbound events arrive via the mounted Webhook
// handler (handleInboundWebhook in the gateway). The gateway mounts the
// handler independently; StartIngress only needs to exist to satisfy the
// interface contract.
func (*Adapter) StartIngress(_ context.Context, _ discussion.SpineWriter) error { return nil }
