package jira

import (
	"context"
	"strconv"
	"strings"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/task"
)

// Adapter implements domain/task.TaskAdapter for JIRA Cloud.
//
// Credentials are loaded from partner_integrations via the gateway's
// resolveCredentials helper. See client.go for the credential map schema.
type Adapter struct {
	client *Client
}

// NewAdapter returns an Adapter backed by client.
func NewAdapter(client *Client) *Adapter {
	return &Adapter{client: client}
}

func (*Adapter) Type() string { return "jira" }

// ListContainers returns JIRA projects as Containers.
func (a *Adapter) ListContainers(ctx context.Context, req contract.ListContainersRequest) (contract.ListContainersResponse, error) {
	pageSize := req.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	startAt := 0
	if req.Cursor != "" {
		if n, err := strconv.Atoi(req.Cursor); err == nil {
			startAt = n
		}
	}
	projects, isLast, err := a.client.ListProjects(ctx, startAt, pageSize)
	if err != nil {
		return contract.ListContainersResponse{}, err
	}
	out := make([]contract.Container, 0, len(projects))
	for _, p := range projects {
		if req.NameFilter != "" && !strings.Contains(strings.ToLower(p.Name), strings.ToLower(req.NameFilter)) &&
			!strings.Contains(strings.ToLower(p.Key), strings.ToLower(req.NameFilter)) {
			continue
		}
		out = append(out, contract.Container{
			Adapter: "jira",
			Ref:     p.Key,
			Name:    p.Name,
		})
	}
	nextCursor := ""
	if !isLast {
		nextCursor = strconv.Itoa(startAt + pageSize)
	}
	return contract.ListContainersResponse{Containers: out, NextCursor: nextCursor}, nil
}

// OpenTask creates a JIRA issue.
// ContainerRef.Ref must be "{projectKey}" (e.g. "PROJ").
func (a *Adapter) OpenTask(ctx context.Context, req task.OpenTaskRequest) (contract.ExternalRef, error) {
	projectKey := req.ContainerRef.Ref
	if projectKey == "" {
		return contract.ExternalRef{}, task.ErrUnsupported
	}
	var labels []string
	if req.Metadata != nil {
		labels = req.Metadata.Labels
	}
	issue, err := a.client.CreateIssue(ctx, projectKey, req.Title, req.Body, labels)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	return contract.ExternalRef{
		Adapter:    "jira",
		ThreadRef:  issue.Key,
		MessageRef: issue.Key,
	}, nil
}

// UpdateTask patches a JIRA issue. Nil fields are not sent.
func (a *Adapter) UpdateTask(ctx context.Context, req task.UpdateTaskRequest) (contract.ExternalRef, error) {
	issueKey, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	if err := a.client.UpdateIssue(ctx, issueKey, req.Title, req.Body); err != nil {
		return contract.ExternalRef{}, err
	}
	return req.ExternalRef, nil
}

// CommentOnTask adds a comment to a JIRA issue.
func (a *Adapter) CommentOnTask(ctx context.Context, req task.CommentRequest) (contract.ExternalRef, error) {
	issueKey, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	comment, err := a.client.AddComment(ctx, issueKey, req.Body)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	return contract.ExternalRef{
		Adapter:    "jira",
		ThreadRef:  req.ExternalRef.ThreadRef,
		MessageRef: CommentMessageRef(comment.ID),
	}, nil
}

// EditComment patches an existing JIRA comment.
func (a *Adapter) EditComment(ctx context.Context, req task.EditCommentRequest) (contract.ExternalRef, error) {
	issueKey, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	if err := a.client.UpdateComment(ctx, issueKey, req.ExternalRef.MessageRef, req.NewBody); err != nil {
		return contract.ExternalRef{}, err
	}
	return req.ExternalRef, nil
}

// DeleteComment removes a JIRA comment.
func (a *Adapter) DeleteComment(ctx context.Context, req task.DeleteCommentRequest) error {
	issueKey, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return err
	}
	return a.client.DeleteComment(ctx, issueKey, req.ExternalRef.MessageRef)
}

// CloseTask transitions a JIRA issue to Done/Closed.
func (a *Adapter) CloseTask(ctx context.Context, req task.CloseTaskRequest) (contract.ExternalRef, error) {
	issueKey, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	if err := a.client.CloseIssue(ctx, issueKey); err != nil {
		return contract.ExternalRef{}, err
	}
	return req.ExternalRef, nil
}

// StartIngress is a no-op — inbound events arrive via the mounted Webhook
// handler (handleInboundWebhook in the gateway).
func (*Adapter) StartIngress(_ context.Context, _ task.SpineWriter) error { return nil }
