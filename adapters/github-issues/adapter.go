package githubissues

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/task"
)

// Adapter implements domain/task.TaskAdapter for GitHub Issues.
//
// Status mapping (normalised ↔ GitHub):
//
//	open       ↔ "open"
//	in_progress → no direct GitHub state (label-based in real use); mapped to "open"
//	closed     ↔ "closed"
//
// ExternalRef conventions (see client.go).
type Adapter struct {
	client *Client
	// org scopes ListContainers to one GitHub organisation; "" returns user repos.
	org string
}

// NewAdapter returns an Adapter backed by the given Client. An empty org returns
// all repos accessible to the token in ListContainers.
func NewAdapter(client *Client, org string) *Adapter {
	return &Adapter{client: client, org: org}
}

func (*Adapter) Type() string { return "github-issues" }

// ListContainers returns GitHub repos as Containers (one page per call).
// Cursor is the next page number as a string ("" = first page). The adapter
// returns the URL from GitHub's Link header (rel="next") via NextCursor in
// raw form; callers pass it back unchanged. When the caller supplies a URL
// we parse the page query out of it; bare integers also work.
func (a *Adapter) ListContainers(ctx context.Context, req contract.ListContainersRequest) (contract.ListContainersResponse, error) {
	pageSize := req.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	if pageSize > 100 {
		pageSize = 100
	}
	page := pageFromCursor(req.Cursor)

	repos, nextURL, err := a.client.ListRepos(ctx, a.org, page, pageSize)
	if err != nil {
		return contract.ListContainersResponse{}, err
	}

	out := make([]contract.Container, 0, len(repos))
	for _, r := range repos {
		// Archived repos accept no new issues or discussions — never offer them.
		if r.Archived {
			continue
		}
		vis := "public"
		if r.Private {
			vis = "private"
		}
		if req.Visibility != "" && req.Visibility != vis {
			continue
		}
		if req.NameFilter != "" && !strings.Contains(strings.ToLower(r.Name), strings.ToLower(req.NameFilter)) {
			continue
		}
		out = append(out, contract.Container{
			Adapter:    "github-issues",
			Ref:        r.FullName,
			Name:       r.Name,
			Visibility: vis,
			Topic:      r.Description,
		})
	}
	return contract.ListContainersResponse{Containers: out, NextCursor: nextURL}, nil
}

// OpenTask creates a GitHub issue.
// ContainerRef.Ref must be "{owner}/{repo}".
func (a *Adapter) OpenTask(ctx context.Context, req task.OpenTaskRequest) (contract.ExternalRef, error) {
	owner, repo, err := parseContainerRef(req.ContainerRef.Ref)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	var labels []string
	if req.Metadata != nil {
		labels = req.Metadata.Labels
	}
	issue, err := a.client.CreateIssue(ctx, owner, repo, req.Title, req.Body, labels)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	ref := ThreadRef(owner, repo, issue.Number)
	return contract.ExternalRef{
		Adapter:    "github-issues",
		ThreadRef:  ref,
		MessageRef: fmt.Sprintf("%d", issue.Number),
	}, nil
}

// UpdateTask patches a GitHub issue with optional-field semantics.
func (a *Adapter) UpdateTask(ctx context.Context, req task.UpdateTaskRequest) (contract.ExternalRef, error) {
	owner, repo, number, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	ghState := mapStatusToGitHub(req.Status)
	var labels []string
	if req.Metadata != nil {
		labels = req.Metadata.Labels
	}
	if _, err := a.client.UpdateIssue(ctx, owner, repo, number, req.Title, req.Body, ghState, labels); err != nil {
		return contract.ExternalRef{}, err
	}
	return req.ExternalRef, nil
}

// CommentOnTask adds a comment to a GitHub issue.
func (a *Adapter) CommentOnTask(ctx context.Context, req task.CommentRequest) (contract.ExternalRef, error) {
	owner, repo, number, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	comment, err := a.client.CreateComment(ctx, owner, repo, number, req.Body)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	return contract.ExternalRef{
		Adapter:    "github-issues",
		ThreadRef:  req.ExternalRef.ThreadRef,
		MessageRef: CommentMessageRef(comment.ID),
	}, nil
}

// EditComment patches an existing issue comment.
func (a *Adapter) EditComment(ctx context.Context, req task.EditCommentRequest) (contract.ExternalRef, error) {
	owner, repo, _, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	commentID, err := ParseCommentMessageRef(req.ExternalRef.MessageRef)
	if err != nil {
		return contract.ExternalRef{}, fmt.Errorf("EditComment: %w", err)
	}
	if _, err := a.client.UpdateComment(ctx, owner, repo, commentID, req.NewBody); err != nil {
		return contract.ExternalRef{}, err
	}
	return req.ExternalRef, nil
}

// DeleteComment removes an issue comment.
func (a *Adapter) DeleteComment(ctx context.Context, req task.DeleteCommentRequest) error {
	owner, repo, _, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return err
	}
	commentID, err := ParseCommentMessageRef(req.ExternalRef.MessageRef)
	if err != nil {
		return fmt.Errorf("DeleteComment: %w", err)
	}
	return a.client.DeleteComment(ctx, owner, repo, commentID)
}

// CloseTask closes a GitHub issue with optional resolution stored in external_status.
func (a *Adapter) CloseTask(ctx context.Context, req task.CloseTaskRequest) (contract.ExternalRef, error) {
	owner, repo, number, err := ParseThreadRef(req.ExternalRef.ThreadRef)
	if err != nil {
		return contract.ExternalRef{}, err
	}
	state := "closed"
	if _, err := a.client.UpdateIssue(ctx, owner, repo, number, nil, nil, &state, nil); err != nil {
		return contract.ExternalRef{}, err
	}
	return req.ExternalRef, nil
}

// StartIngress starts the GitHub webhook listener.
// The Webhook handler must be mounted separately; StartIngress returns nil
// immediately (the caller mounts the handler via Webhook.ServeHTTP).
func (*Adapter) StartIngress(_ context.Context, _ task.SpineWriter) error {
	return nil
}

// --- helpers ---

// pageFromCursor converts the cursor a caller passes back into a 1-based GitHub
// page number. Accepts:
//   - ""                   → page 1 (first call)
//   - bare integer "2"     → page 2
//   - GitHub Link-header URL "https://api.github.com/orgs/acme/repos?page=3&per_page=50" → 3
//
// Anything unparseable falls back to 1 to keep callers from getting stuck.
func pageFromCursor(cursor string) int {
	if cursor == "" {
		return 1
	}
	if n, err := strconv.Atoi(cursor); err == nil && n > 0 {
		return n
	}
	if u, err := url.Parse(cursor); err == nil {
		if p := u.Query().Get("page"); p != "" {
			if n, err := strconv.Atoi(p); err == nil && n > 0 {
				return n
			}
		}
	}
	return 1
}

func parseContainerRef(ref string) (owner, repo string, err error) {
	parts := strings.SplitN(ref, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid github container ref %q (want owner/repo)", ref)
	}
	return parts[0], parts[1], nil
}

// mapStatusToGitHub converts our normalised status to GitHub's state field.
// nil input → nil output (no state change).
func mapStatusToGitHub(status *string) *string {
	if status == nil {
		return nil
	}
	switch *status {
	case "closed":
		s := "closed"
		return &s
	default: // "open", "in_progress" (GitHub has no in_progress state)
		s := "open"
		return &s
	}
}
